package main

import (
	"context"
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
	model    string
	client   openai.Client
	messages []openai.ChatCompletionMessageParamUnion
	tools    map[string]tool.Tool
}

func NewAgent(modelConfig *ModelConfig, systemPrompt string, tools []tool.Tool) *Agent {

	toolMap := make(map[string]tool.Tool)
	for _, tool := range tools {
		toolMap[tool.ToolName()] = tool
	}

	agent := &Agent{
		model:    modelConfig.Model,
		messages: make([]openai.ChatCompletionMessageParamUnion, 0),
		tools:    toolMap,
		client:   NewLLMClient(modelConfig),
	}

	agent.messages = append(agent.messages, openai.SystemMessage(systemPrompt))

	return agent
}

func (agent *Agent) execute(ctx context.Context, name string, arguments string) (string, error) {
	tool, ok := agent.tools[name] // 找不到就报错
	if !ok {
		return "", errors.New("tool not found")
	}
	return tool.Execute(ctx, arguments)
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
		for _, t := range agent.tools {
			param.Tools = append(param.Tools, t.Info())
		}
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
