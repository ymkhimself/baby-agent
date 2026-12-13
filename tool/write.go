package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
)

type WriteToolParam struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type WriteTool struct{}

func (w WriteTool) ToolName() string {
	return AgentToolWrite
}

func (w WriteTool) Info() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        AgentToolWrite,
		Description: openai.String("write content to file"),
		Parameters: openai.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "the file path to read",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "the file content",
				},
			},
			"required": []string{"path", "content"},
		},
	})
}

func (w WriteTool) Execute(ctx context.Context, argumentsInJSON string) (string, error) {
	p := WriteToolParam{}
	err := json.Unmarshal([]byte(argumentsInJSON), &p)
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(p.Path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return "", err
	}
	defer file.Close()
	_, err = file.WriteString(p.Content)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(p.Content), p.Path), nil
}

func NewWriteTool() *WriteTool {
	return &WriteTool{}
}
