package types

import "github.com/openai/openai-go/v4"

const (
	EventError      = "error"
	EventReasoning  = "reasoning"
	EventContent    = "content"
	EventToolCall   = "tool_call"
	EventToolResult = "tool_result"
)

// StreamEvent 是 agent 内部流式输出的事件类型，与传输层无关。
type StreamEvent struct {
	Event            string
	Content          string
	ReasoningContent string
	ToolCall         string
	ToolArguments    string
	ToolResult       string
}

// RunResult 是 Agent 一轮运行的结果，由上层负责持久化。
type RunResult struct {
	Response string
	Rounds   []OpenAIMessage
	Usage    openai.CompletionUsage
}
