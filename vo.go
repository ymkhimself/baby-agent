package main

const (
	MessageTypeReasoning = "reasoning"
	MessageTypeContent   = "content"
	MessageTypeToolCall  = "tool_call"
	MessageTypeError     = "error"
)

type MessageVO struct {
	Type             string      `json:"type"`
	ReasoningContent *string     `json:"reasoning_content,omitempty"`
	Content          *string     `json:"content"`
	ToolCall         *ToolCallVO `json:"tool,omitempty"`
}

type ToolCallVO struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}
