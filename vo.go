package main

const (
	MessageTypeReasoning = "reasoning"
	MessageTypeContent   = "content"
	MessageTypeToolCall  = "tool_call"
	MessageTypeError     = "error"
	MessageTypePolicy    = "policy"
)

type MessageVO struct {
	Type             string      `json:"type"`
	ReasoningContent *string     `json:"reasoning_content,omitempty"`
	Content          *string     `json:"content"`
	ToolCall         *ToolCallVO `json:"tool,omitempty"`
	Policy           *PolicyVO   `json:"policy,omitempty"`
}

type ToolCallVO struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type PolicyVO struct {
	Name    string `json:"name"`    // 策略名称
	Running bool   `json:"running"` // 是否正在执行
	Error   error  `json:"error"`
}