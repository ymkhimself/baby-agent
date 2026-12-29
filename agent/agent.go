package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/openai/openai-go/v4"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/llm"
	"github.com/ymkhimself/baby-agent/observe"
	"github.com/ymkhimself/baby-agent/tool"
	"github.com/ymkhimself/baby-agent/types"
)

// ToolProvider 提供运行时发现的工具，例如 MCP 客户端。
type ToolProvider interface {
	Name() string
	GetTools() []tool.Tool
}

// Agent 负责协调模型、上下文和工具调用。
type Agent struct {
	maxLoops      int
	metrics       *observe.Metrics
	model         string
	client        openai.Client
	nativeTools   map[string]tool.Tool
	providers     map[string]ToolProvider
	contextEngine *ctxengine.Engine
}

func New(modelConfig config.ModelConfig, systemPrompt string, tools []tool.Tool, providers []ToolProvider, contextEngine *ctxengine.Engine, metrics *observe.Metrics) *Agent {
	return NewWithClient(llm.NewLLMClient(modelConfig), modelConfig, systemPrompt, tools, providers, contextEngine, metrics)
}

// NewWithClient 允许调用方提供已配置好传输层的模型客户端。
func NewWithClient(client openai.Client, modelConfig config.ModelConfig, systemPrompt string, tools []tool.Tool, providers []ToolProvider, contextEngine *ctxengine.Engine, metrics *observe.Metrics) *Agent {
	a := Agent{
		metrics:       metrics,
		model:         modelConfig.Model,
		client:        client,
		contextEngine: contextEngine,
		nativeTools:   make(map[string]tool.Tool),
		providers:     make(map[string]ToolProvider),
	}

	a.contextEngine.Init(systemPrompt, ctxengine.TokenBudget{ContextWindow: modelConfig.ContextWindow})

	for _, t := range tools {
		a.nativeTools[t.ToolName()] = t
	}
	for _, provider := range providers {
		a.providers[provider.Name()] = provider
	}

	return &a
}

// WithMaxLoops 返回限制模型调用轮数的副本。默认的零值不限制轮数。
func (a Agent) WithMaxLoops(n int) *Agent {
	a.maxLoops = n
	return &a
}

func (agent *Agent) Model() string {
	return agent.model
}

func (agent *Agent) buildTools() []openai.ChatCompletionToolUnionParam {

	// 先注册原生 tools
	tools := make([]openai.ChatCompletionToolUnionParam, 0, len(agent.nativeTools))
	for _, tool := range agent.nativeTools {
		tools = append(tools, tool.Info())
	}
	// 再注册外部工具
	for _, provider := range agent.providers {
		for _, t := range provider.GetTools() {
			tools = append(tools, t.Info())
		}
	}

	return tools
}

func (agent *Agent) findTool(toolName string) (tool.Tool, bool) {
	t, ok := agent.nativeTools[toolName]
	if ok {
		return t, true
	}
	for _, provider := range agent.providers {
		for _, t := range provider.GetTools() {
			if string(t.ToolName()) == toolName {
				return t, true
			}
		}
	}
	return nil, false
}

// RunStreaming 执行 agent loop，通过 eventCh 流式输出与传输层无关的 StreamEvent。
// history 是本会话之前所有 ChatMessage.Rounds 反序列化后的消息列表，由 Web 层从数据库重建。
func (agent *Agent) RunStreaming(ctx context.Context, history []types.OpenAIMessage, query string, eventCh chan<- types.StreamEvent, tr *observe.AgentTrace) (types.RunResult, error) {
	// 每次请求使用独立的会话引擎：共享 system prompt / memory / skills / policies，
	// 但消息从数据库重建的 history 开始，避免多个会话互相污染。
	session := agent.contextEngine.Fork()
	if err := session.SeedHistory(ctx, history); err != nil {
		errMsg := fmt.Sprintf("prepare context: %v", err)
		emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventError, Content: errMsg})
		return types.RunResult{}, err
	}

	draft := session.StartTurn(openai.UserMessage(query))
	messages := session.BuildRequestMessages()
	messages = append(messages, draft.NewMessages...)

	// roundMessages 记录本轮新增消息（user + assistant + tool），用于持久化到 ChatMessage.Rounds。
	roundMessages := make([]types.OpenAIMessage, 0, len(draft.NewMessages))
	roundMessages = append(roundMessages, draft.NewMessages...)

	var usage openai.CompletionUsage
	var finalResponse string

	for loop := 1; ; loop++ {
		if agent.maxLoops > 0 && loop > agent.maxLoops {
			return types.RunResult{}, fmt.Errorf("exceeded %d model calls", agent.maxLoops)
		}
		params := openai.ChatCompletionNewParams{
			Model:         agent.model,
			Messages:      messages,
			Tools:         agent.buildTools(),
			StreamOptions: openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)},
		}

		log.Printf("calling llm model %s...", agent.model)

		acc, err := agent.streamLLM(ctx, params, loop, eventCh, tr)
		if err != nil {
			return types.RunResult{}, err
		}
		if len(acc.Choices) == 0 {
			break
		}

		usage = acc.Usage
		message := acc.Choices[0].Message
		// 拼接assistant message 到整体消息链中
		assistantMsg := message.ToParam()
		messages = append(messages, assistantMsg)
		draft.NewMessages = append(draft.NewMessages, assistantMsg)
		roundMessages = append(roundMessages, assistantMsg)

		if len(message.ToolCalls) == 0 {
			finalResponse = message.Content
			break
		}

		for _, toolCall := range message.ToolCalls {
			if !emitEvent(ctx, eventCh, types.StreamEvent{
				Event:         types.EventToolCall,
				ToolCall:      toolCall.Function.Name,
				ToolArguments: toolCall.Function.Arguments,
			}) {
				return types.RunResult{}, ctx.Err()
			}

			toolResult := agent.executeTool(ctx, toolCall.Function.Name, toolCall.Function.Arguments, tr)
			if !emitEvent(ctx, eventCh, types.StreamEvent{
				Event:      types.EventToolResult,
				ToolCall:   toolCall.Function.Name,
				ToolResult: toolResult,
			}) {
				return types.RunResult{}, ctx.Err()
			}

			// 返回 tool message 到整体消息链中
			toolMsg := openai.ToolMessage(toolResult, toolCall.ID)
			messages = append(messages, toolMsg)
			draft.NewMessages = append(draft.NewMessages, toolMsg)
			roundMessages = append(roundMessages, toolMsg)
		}

		// 每次循环后检查 context 是否被取消（例如浏览器断开了 SSE 连接）
		select {
		case <-ctx.Done():
			return types.RunResult{}, ctx.Err()
		default:
		}
	}

	// 提交本轮消息：应用上下文策略并更新记忆。失败只记日志，不影响已经流式输出的回答持久化。
	if err := session.CommitTurn(ctx, draft, false); err != nil {
		log.Printf("commit turn: %v", err)
	}

	return types.RunResult{
		Response: finalResponse,
		Rounds:   roundMessages,
		Usage:    usage,
	}, nil
}

// emitEvent 在发送事件时同时监听 ctx；客户端断开后不会让 agent 协程阻塞在满 channel 上。
func emitEvent(ctx context.Context, ch chan<- types.StreamEvent, e types.StreamEvent) bool {
	select {
	case ch <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// reasoningText 从流式 delta 中提取思考内容。
// 思考内容不是 OpenAI 标准字段，SDK 的标准结构体里没有对应成员，
// 只能从 JSON 扩展字段里取。不同服务商字段名不一样，这里按常见顺序兼容。
func reasoningText(delta openai.ChatCompletionChunkChoiceDelta) string {
	for _, key := range []string{"reasoning_content", "reasoning", "reasoningContent"} {
		field := delta.JSON.ExtraFields[key]
		// 扩展字段的 Valid() 对未识别字段返回 false，用 Raw() 判空才可靠
		raw := field.Raw()
		if raw == "" || raw == "null" {
			continue
		}
		var text string
		if err := json.Unmarshal([]byte(raw), &text); err == nil && text != "" {
			return text
		}
	}
	return ""
}

func (agent *Agent) streamLLM(ctx context.Context, params openai.ChatCompletionNewParams, loop int, eventCh chan<- types.StreamEvent, tr *observe.AgentTrace) (acc openai.ChatCompletionAccumulator, err error) {
	ctx, span := observe.StartLLMSpan(ctx, agent.model, loop)
	started := time.Now()
	var first time.Duration
	defer func() {
		duration := time.Since(started)
		usage := acc.Usage
		calls := 0
		if len(acc.Choices) > 0 {
			calls = len(acc.Choices[0].Message.ToolCalls)
		}
		span.SetAttributes(attribute.Int64("gen_ai.usage.input_tokens", usage.PromptTokens), attribute.Int64("gen_ai.usage.output_tokens", usage.CompletionTokens), attribute.Int64("agent.first_token_ms", first.Milliseconds()))
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "LLM call failed")
		}
		span.End()
		tr.LLM(duration, usage.PromptTokens, usage.CompletionTokens, first, calls)
		if agent.metrics != nil {
			agent.metrics.ObserveLLM(agent.model, first, duration-first, usage.PromptTokens, usage.CompletionTokens)
		}
	}()
	stream := agent.client.Chat.Completions.NewStreaming(ctx, params)
	defer stream.Close()
	for stream.Next() {
		chunk := stream.Current()
		acc.AddChunk(chunk)
		if len(chunk.Choices) > 0 {
			delta := chunk.Choices[0].Delta
			reasoningContent := reasoningText(delta)
			if first == 0 && (delta.Content != "" || reasoningContent != "" || len(delta.ToolCalls) > 0) {
				first = time.Since(started)
			}

			if reasoningContent != "" {
				if !emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventReasoning, ReasoningContent: reasoningContent}) {
					return acc, ctx.Err()
				}
			}
			if delta.Content != "" {
				if !emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventContent, Content: delta.Content}) {
					return acc, ctx.Err()
				}
			}
		}
	}

	if err := stream.Err(); err != nil {
		if !emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventError, Content: err.Error()}) {
			return acc, ctx.Err()
		}
		return acc, err
	}
	return acc, nil
}

func (agent *Agent) executeTool(ctx context.Context, name, args string, tr *observe.AgentTrace) string {
	ctx, span := observe.StartToolSpan(ctx, name)
	started := time.Now()
	var result string
	var err error
	label := name
	if t, ok := agent.findTool(name); ok {
		result, err = t.Execute(ctx, args)
	} else {
		label = "unknown"
		err = fmt.Errorf("tool not found: %s", name)
	}
	duration := time.Since(started)
	status := "ok"
	if err != nil {
		status = "error"
		span.RecordError(err)
		span.SetStatus(codes.Error, "tool execution failed")
		result = err.Error()
	}
	span.End()
	tr.Tool(name, duration, err)
	if agent.metrics != nil {
		agent.metrics.ToolCalls.WithLabelValues(label, status).Inc()
		agent.metrics.ToolDuration.WithLabelValues(label, status).Observe(duration.Seconds())
	}
	return result
}
