package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"github.com/openai/openai-go/v4"
	"github.com/ymkhimself/baby-agent/tool"
)

/**
 * agent loop的实现
 */
type Agent struct {
	model       string
	client      openai.Client
	messages    []openai.ChatCompletionMessageParamUnion
	nativeTools map[string]tool.Tool
	mcpClients  map[string]*McpClient
}

func NewAgent(modelConfig *ModelConfig, systemPrompt string, tools []tool.Tool, mcpClients []*McpClient) *Agent {

	toolMap := make(map[string]tool.Tool)
	for _, tool := range tools {
		toolMap[tool.ToolName()] = tool
	}

	mcpClientMap := make(map[string]*McpClient)
	for _, mcpClient := range mcpClients {
		mcpClientMap[mcpClient.Name()] = mcpClient
	}

	agent := &Agent{
		model:       modelConfig.Model,
		messages:    make([]openai.ChatCompletionMessageParamUnion, 0),
		nativeTools: toolMap,
		client:      NewLLMClient(modelConfig),
		mcpClients:  mcpClientMap,
	}

	agent.messages = append(agent.messages, openai.SystemMessage(systemPrompt))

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

// Run提供单次用户请求的tool loop,返回本轮结果的输出。
func (agent *Agent) Run(ctx context.Context, query string) (string, error) {
	agent.messages = append(agent.messages, openai.UserMessage(query))
	var result string
	for {
		param := openai.ChatCompletionNewParams{
			Model:    agent.model,
			Messages: agent.messages,
			Tools:    make([]openai.ChatCompletionToolUnionParam, 0),
		}
		param.Tools = agent.buildTools()
		resp, err := agent.client.Chat.Completions.New(ctx, param)
		if err != nil {
			return "", fmt.Errorf("send completion request err:%w", err) // %w 可以保留错误链的传递,即使被包过了，也可以用erros.Is 判断原始类型
		}
		if len(resp.Choices) == 0 {
			log.Printf("no choices returned, resp: %v", resp)
			return "", nil
		}
		message := resp.Choices[0].Message
		agent.messages = append(agent.messages, message.ToParam())
		if len(message.ToolCalls) == 0 {
			result = message.Content
			break
		}
		for _, toolCall := range message.ToolCalls {
			toolResult, err := agent.execute(ctx, toolCall.Function.Name, toolCall.Function.Arguments)
			if err != nil {
				toolResult = err.Error() // 把报错当成结果塞回去
			}
			log.Printf("tool call %s, argument %s, error:%v", toolCall.Function.Name, toolCall.Function.Arguments, err)
			agent.messages = append(agent.messages, openai.ToolMessage(toolResult, toolCall.ID))
		}
	}
	return result, nil
}

// 重置会话，其实就是把messages重置一下，变成系统prompt
func (agent *Agent) ResetSession() {
	agent.messages = []openai.ChatCompletionMessageParamUnion{openai.SystemMessage(CodingAgentSystemPrompt)}
}

func (agent *Agent) RunStreaming(ctx context.Context, query string, viewCh chan MessageVO) error {
	// 为本轮次创建新的消息链。这样如果流式过程中失败或者终止了，不会污染历史上下文。
	messages := make([]openai.ChatCompletionMessageParamUnion, 0, len(agent.messages)+1)
	messages = append(messages, agent.messages...)
	messages = append(messages, openai.UserMessage(query))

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
					viewCh <- MessageVO{
						Type:             MessageTypeReasoning,
						ReasoningContent: &reasoningContent,
					}
				}
				if delta.Content != "" {
					content := delta.Content
					viewCh <- MessageVO{
						Type:    MessageTypeContent,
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
			viewCh <- MessageVO{
				Type:    MessageTypeError,
				Content: &errMsg,
			}
			return err
		}
		if len(acc.Choices) == 0 {
			log.Printf("no choices returned, resp: %v", acc)
			return nil
		}
		message := acc.Choices[0].Message
		messages = append(messages, message.ToParam())
		if len(message.ToolCalls) == 0 {
			break
		}

		for _, toolCall := range message.ToolCalls {
			viewCh <- MessageVO{
				Type: MessageTypeToolCall,
				ToolCall: &ToolCallVO{
					Name:      toolCall.Function.Name,
					Arguments: toolCall.Function.Arguments,
				},
			}

			toolResult, err := agent.execute(ctx, toolCall.Function.Name, toolCall.Function.Arguments)
			if err != nil {
				toolResult = err.Error()
				viewCh <- MessageVO{
					Type:    MessageTypeError,
					Content: &toolResult,
				}
			}
			log.Printf("tool call %s, arguments %s, error: %v", toolCall.Function.Name, toolCall.Function.Arguments, err)
			messages = append(messages, openai.ToolMessage(toolResult, toolCall.ID))
		}
	}
	agent.messages = messages
	return nil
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
