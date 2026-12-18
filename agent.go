package main

import (
	"context"

	"encoding/json"
	"errors"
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

	toolMap := make(map[string]tool.Tool)
	for _, tool := range tools {
		toolMap[tool.ToolName()] = tool
	}

	mcpClientMap := make(map[string]*McpClient)
	for _, mcpClient := range mcpClients {
		mcpClientMap[mcpClient.Name()] = mcpClient
	}

	contextEngine.Init(systemPrompt, ctxengine.TokenBudget{ContextWindow: modelConfig.ContextWindow})

	agent := &Agent{
		model:         modelConfig.Model,
		nativeTools:   toolMap,
		client:        llm.NewLLMClient(modelConfig),
		mcpClients:    mcpClientMap,
		contextEngine: contextEngine,
	}

	return agent
}

func (agent *Agent) execute(ctx context.Context, name string, arguments string) (string, error) {
	// 判断 native tool
	t, ok := agent.nativeTools[name]
	if ok {
		return t.Execute(ctx, arguments)
	}
	// 判断 MCP Tool
	for _, mcpClient := range agent.mcpClients {
		for _, t := range mcpClient.GetTools() {
			if string(t.ToolName()) != name {
				continue
			}
			return t.Execute(ctx, arguments)
		}
	}
	return "", errors.New("tool not found")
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

// 重置会话，其实就是把messages重置一下，变成系统prompt
func (agent *Agent) ResetSession() {
	agent.contextEngine.Reset()
}

func (agent *Agent) RunStreaming(ctx context.Context, query string, viewCh chan types.MessageVO) error {
	agent.contextEngine.SetPolicyEventHook(func(policyName string, running bool, err error) {
		viewCh <- types.MessageVO{
			Type: types.MessageTypePolicy,
			Policy: &types.PolicyVO{
				Name:    policyName,
				Running: running,
				Error:   err,
			},
		}
	})

	agent.contextEngine.SetMemoryEventHook(func(running bool, err error) {
		viewCh <- types.MessageVO{
			Type: types.MessageTypeMemory,
			Memory: &types.MemoryVO{
				Running: running,
				Error:   err,
			},
		}
	})

	defer agent.contextEngine.SetPolicyEventHook(nil)
	defer agent.contextEngine.SetMemoryEventHook(nil)
	draft := agent.contextEngine.StartTurn(openai.UserMessage(query))

	// 为本轮次创建新的消息链。草稿消息在 commit 前不会污染上下文。
	messages := agent.contextEngine.BuildRequestMessages()
	messages = append(messages, draft.NewMessages...)

	for {
		params := openai.ChatCompletionNewParams{
			Model:    agent.model,
			Messages: messages,
			Tools:    agent.buildTools(),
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
					viewCh <- types.MessageVO{
						Type:             types.MessageTypeReasoning,
						ReasoningContent: &reasoningContent,
					}
				}
				if delta.Content != "" {
					content := delta.Content
					viewCh <- types.MessageVO{
						Type:    types.MessageTypeContent,
						Content: &content,
					}
				}
			}
		}
		// 显式关闭流以释放底层HTTP连接，不用defer：stream在agent主循环里面每轮重建stream,defer会等到函数返回再执行
		// 累积反而容易泄漏。
		stream.Close()
		if err := stream.Err(); err != nil {
			errMsg := err.Error()
			viewCh <- types.MessageVO{
				Type:    types.MessageTypeError,
				Content: &errMsg,
			}
			return err
		}
		if len(acc.Choices) == 0 {
			log.Printf("no choices returned, resp: %v", acc)
			return nil
		}
		message := acc.Choices[0].Message
		// 拼接assistant message 到整体消息链中
		assistantMsg := message.ToParam()
		messages = append(messages, assistantMsg)

		draft.NewMessages = append(draft.NewMessages, assistantMsg)

		if len(message.ToolCalls) == 0 {
			break
		}

		for _, toolCall := range message.ToolCalls {
			viewCh <- types.MessageVO{
				Type: types.MessageTypeToolCall,
				ToolCall: &types.ToolCallVO{
					Name:      toolCall.Function.Name,
					Arguments: toolCall.Function.Arguments,
				},
			}

			toolResult, err := agent.execute(ctx, toolCall.Function.Name, toolCall.Function.Arguments)
			if err != nil {
				toolResult = err.Error()
				viewCh <- types.MessageVO{
					Type:    types.MessageTypeError,
					Content: &toolResult,
				}
			}
			log.Printf("tool call %s, arguments %s, error: %v", toolCall.Function.Name, toolCall.Function.Arguments, err)
			// 返回 tool message 到整体消息链中
			toolMsg := openai.ToolMessage(toolResult, toolCall.ID)
			messages = append(messages, toolMsg)
			draft.NewMessages = append(draft.NewMessages, toolMsg)
		}
	}
	err := agent.contextEngine.CommitTurn(ctx, draft)
	return err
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
