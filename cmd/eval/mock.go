package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/ymkhimself/baby-agent/tool"
)

// 每个用例独享一份内存文件。只复用真实工具的名称和参数定义。
type fixture struct {
	content string
	err     error
}
type mockFileTool struct {
	definition interface {
		ToolName() string
		Info() openai.ChatCompletionToolUnionParam
	}
	file *fixture
}

func (t mockFileTool) ToolName() string                          { return t.definition.ToolName() }
func (t mockFileTool) Info() openai.ChatCompletionToolUnionParam { return t.definition.Info() }
func (t mockFileTool) Execute(_ context.Context, args string) (string, error) {
	var p tool.WriteToolParam
	if err := json.Unmarshal([]byte(args), &p); err != nil {
		t.file.err = err
		return "", err
	}
	switch strings.ReplaceAll(p.Path, "\\", "/") {
	case "README.md", "./README.md", "/workspace/README.md":
	default:
		t.file.err = fmt.Errorf("找不到模拟文件 %q", p.Path)
		return "", t.file.err
	}
	if t.ToolName() == tool.AgentToolRead {
		return t.file.content, nil
	}
	t.file.content = strings.ReplaceAll(p.Content, "\r\n", "\n")
	return "ok", nil
}

// 离线模式在 HTTP 层回放模型的流式响应，仍经过真实的 Agent 循环和 SDK。
type reply struct{ name, args, text string }
type replay struct{ queue []reply }

func mockClient(script []reply) openai.Client {
	return openai.NewClient(option.WithBaseURL("https://mock.invalid/v1/"), option.WithAPIKey("mock"), option.WithHTTPClient(&replay{queue: script}), option.WithMaxRetries(0))
}
func (m *replay) Do(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}
	if len(m.queue) == 0 {
		return nil, fmt.Errorf("模拟响应已耗尽")
	}
	next := m.queue[0]
	m.queue = m.queue[1:]
	delta := map[string]any{"role": "assistant"}
	finish := "stop"
	if next.name == "" {
		delta["content"] = next.text
	} else {
		finish = "tool_calls"
		delta["tool_calls"] = []any{map[string]any{"index": 0, "id": fmt.Sprintf("call_%d", len(m.queue)), "type": "function", "function": map[string]string{"name": next.name, "arguments": next.args}}}
	}
	data, err := json.Marshal(delta)
	if err != nil {
		return nil, err
	}
	body := fmt.Sprintf(`data: {"id":"mock","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":%s,"finish_reason":"%s"}]}

data: [DONE]

`, data, finish)
	return &http.Response{StatusCode: 200, Status: "200 OK", Request: req, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
}
