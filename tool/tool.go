package tool

import (
	"context"

	"github.com/openai/openai-go/v4"
)

const (
	AgentToolRead  string = "read"
	AgentToolWrite string = "write"
	AgentToolEdit  string = "edit"
	AgentToolShell string = "shell"

	AgentToolLoadStorage    string = "load_storage"
	AgentToolSemanticSearch string = "semantic_search"
	AgentToolFullTextSearch string = "full_text_search"
	AgentToolHybridSearch   string = "hybrid_search"
	AgentToolLoadSkill      string = "load_skill"
)

type Tool interface {
	ToolName() string
	Info() openai.ChatCompletionToolUnionParam
	Execute(ctx context.Context, argumentsInJSON string) (string, error)
}
