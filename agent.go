package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	"github.com/openai/openai-go/v4"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/llm"
	"github.com/ymkhimself/baby-agent/tool"
	"github.com/ymkhimself/baby-agent/types"
)

/**
 * agent loop的实现
 */
type Agent struct {
	model         string
	client        openai.Client
	nativeTools   map[string]tool.Tool
	mcpClients    map[string]*McpClient
	contextEngine *ctxengine.Engine
}

func NewAgent(modelConfig config.ModelConfig, systemPrompt string, tools []tool.Tool, mcpClients []*McpClient, contextEngine *ctxengine.Engine) *Agent {
	a := Agent{
		model:         modelConfig.Model,
		client:        llm.NewLLMClient(modelConfig),
		contextEngine: contextEngine,
		nativeTools:   make(map[string]tool.Tool),
		mcpClients:    make(map[string]*McpClient),
	}

	a.contextEngine.Init(systemPrompt, ctxengine.TokenBudget{ContextWindow: modelConfig.ContextWindow})

	for _, t := range tools {
		a.nativeTools[t.ToolName()] = t
	}
	for _, mcpClient := range mcpClients {
		a.mcpClients[mcpClient.Name()] = mcpClient
	}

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
	// 再注册mcpClients
	for _, mcpClient := range agent.mcpClients {
		for _, t := range mcpClient.GetTools() {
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
	for _, mcpClient := range agent.mcpClients {
		for _, t := range mcpClient.GetTools() {
			if string(t.ToolName()) == toolName {
				return t, true
			}
		}
	}
	return nil, false
}

// RunStreaming 执行 agent loop，通过 eventCh 流式输出与传输层无关的 StreamEvent。
// history 是本会话之前所有 ChatMessage.Rounds 反序列化后的消息列表，由 Web 层从数据库重建。
func (agent *Agent) RunStreaming(ctx context.Context, history []types.OpenAIMessage, query string, eventCh chan<- types.StreamEvent) (types.RunResult, error) {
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

	for {
		params := openai.ChatCompletionNewParams{
			Model:         agent.model,
			Messages:      messages,
			Tools:         agent.buildTools(),
			StreamOptions: openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)},
		}

		log.Printf("calling llm model %s...", agent.model)

		stream := agent.client.Chat.Completions.NewStreaming(ctx, params)
		acc := openai.ChatCompletionAccumulator{}
		for stream.Next() {
			chunk := stream.Current()
			acc.AddChunk(chunk)
			if len(chunk.Choices) > 0 {
				delta := chunk.Choices[0].Delta

				if reasoningContent := reasoningText(delta); reasoningContent != "" {
					if !emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventReasoning, ReasoningContent: reasoningContent}) {
						return types.RunResult{}, ctx.Err()
					}
				}
				if delta.Content != "" {
					if !emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventContent, Content: delta.Content}) {
						return types.RunResult{}, ctx.Err()
					}
				}
			}
		}
		// 显式关闭流以释放底层HTTP连接，不用defer：stream在agent主循环里面每轮重建stream,defer会等到函数返回再执行
		// 累积反而容易泄漏。
		stream.Close()
		if err := stream.Err(); err != nil {
			if !emitEvent(ctx, eventCh, types.StreamEvent{Event: types.EventError, Content: err.Error()}) {
				return types.RunResult{}, ctx.Err()
			}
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

			toolResult := ""
			t, ok := agent.findTool(toolCall.Function.Name)
			if !ok {
				toolResult = fmt.Sprintf("tool not found: %s", toolCall.Function.Name)
				log.Printf("tool not found: %s", toolCall.Function.Name)
			} else {
				result, execErr := t.Execute(ctx, toolCall.Function.Arguments)
				if execErr != nil {
					// tool 执行失败也作为 tool result 回给模型，由模型决定下一步。
					toolResult = execErr.Error()
				} else {
					toolResult = result
				}
				log.Printf("tool call %s, arguments %s, error: %v", toolCall.Function.Name, toolCall.Function.Arguments, execErr)
			}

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
