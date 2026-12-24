package main

import (
	"context"

	"encoding/json"
	"log"

	"github.com/openai/openai-go/v4"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/llm"
	"github.com/ymkhimself/baby-agent/tool"
	"github.com/ymkhimself/baby-agent/types"
)

type ToolConfirmConfig struct {
	RequireConfirmTools map[string]bool
}

/**
 * agent loop的实现
 */
type Agent struct {
	confirmConfig    ToolConfirmConfig
	alwaysAllowTools map[string]bool
	model            string
	client           openai.Client
	nativeTools      map[string]tool.Tool
	mcpClients       map[string]*McpClient
	contextEngine    *ctxengine.Engine
}

func NewAgent(modelConfig config.ModelConfig, systemPrompt string, confirmConfig ToolConfirmConfig, tools []tool.Tool, mcpClients []*McpClient, contextEngine *ctxengine.Engine) *Agent {
	a := Agent{
		confirmConfig:    confirmConfig,
		alwaysAllowTools: make(map[string]bool),
		model:            modelConfig.Model,
		client:           llm.NewLLMClient(modelConfig),
		contextEngine:    contextEngine,
		nativeTools:      make(map[string]tool.Tool),
		mcpClients:       make(map[string]*McpClient),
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

func (agent *Agent) RunStreaming(ctx context.Context, query string, viewCh chan types.MessageVO, confirmCh chan types.ConfirmationAction) error {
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
			t, ok := agent.findTool(toolCall.Function.Name)
			if !ok {
				content := "tool not found"
				viewCh <- types.MessageVO{
					Type:    types.MessageTypeError,
					Content: &content,
				}
				toolMsg := openai.ToolMessage("tool not found", toolCall.ID)
				messages = append(messages, toolMsg)
				draft.NewMessages = append(draft.NewMessages, toolMsg)
				continue
			}

			toolName := t.ToolName()
			needConfirm := agent.confirmConfig.RequireConfirmTools[toolName] && !agent.alwaysAllowTools[toolName]
			if needConfirm {
				confirmReq := types.ToolConfirmationVO{
					ToolName:  toolCall.Function.Name,
					Arguments: toolCall.Function.Arguments,
				}
				viewCh <- types.MessageVO{
					Type:                    types.MessageTypeToolConfirm,
					ToolConfirmationRequest: &confirmReq,
				}
				select {
				case <-ctx.Done():
					return nil
				case action := <-confirmCh:
					switch action {
					case types.ConfirmReject:
						toolMsg := openai.ToolMessage("user rejected tool call", toolCall.ID)
						messages = append(messages, toolMsg)
						draft.NewMessages = append(draft.NewMessages, toolMsg)
						continue
					case types.ConfirmAlwaysAllow:
						agent.alwaysAllowTools[toolName] = true
					case types.ConfirmAllow:
						// do nothing
					}
				}
			}

			toolResult, err := t.Execute(ctx, toolCall.Function.Arguments)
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
		// 每次循环后检查 context 是否被取消（用户按 ESC）
		select {
		case <-ctx.Done():
			// 用户按 ESC，保存消息但不执行 policies/memory
			_ = agent.contextEngine.CommitTurn(ctx, draft, true)
			return nil
		default:
		}
	}
	err := agent.contextEngine.CommitTurn(ctx, draft, false)
	return err
}

func (a *Agent) findTool(toolName string) (tool.Tool, bool) {
	t, ok := a.nativeTools[toolName]
	if ok {
		return t, true
	}
	for _, mcpClient := range a.mcpClients {
		for _, t := range mcpClient.GetTools() {
			if string(t.ToolName()) == toolName {
				return t, true
			}
		}
	}
	return nil, false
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
