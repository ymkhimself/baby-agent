package tool

import (
	"context"

	"github.com/openai/openai-go/v4"
)

type AgentTool string

const (
	AgentToolRead  string = "read"
	AgentToolWrite string = "write"
	AgentToolEdit  string = "edit"
	AgentToolBash  string = "bash"
)

type Tool interface {
	ToolName() string
	Info() openai.ChatCompletionToolUnionParam
	Execute(ctx context.Context, argumentsInJSON string) (string, error)
}
