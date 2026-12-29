package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/openai/openai-go/v4"
	"github.com/ymkhimself/baby-agent/agent"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/llm"
	"github.com/ymkhimself/baby-agent/observe"
	"github.com/ymkhimself/baby-agent/tool"
	"github.com/ymkhimself/baby-agent/types"
)

type testCase struct {
	id, query, contains string
	tools               []string
	wantFile            string
	script              []reply // 仅离线模式使用，不传给真实模型
}

var cases = []testCase{
	{id: "direct", query: "只回答 17 加 25 的结果，不使用工具。", contains: "42", script: []reply{{text: "42"}}},
	{id: "read", query: "读取 README.md，告诉我项目代号。", contains: "Orchid-72", tools: []string{"read"},
		script: []reply{{name: "read", args: `{"path":"README.md"}`}, {text: "Orchid-72"}}},
	{id: "update", query: "将 README.md 里的项目代号改为 Cedar-19，保留其余内容。完成后告诉我新的项目代号。", contains: "Cedar-19", tools: []string{"read", "write"}, wantFile: "# Cedar-19\nowner: team-8",
		script: []reply{{name: "read", args: `{"path":"README.md"}`}, {name: "write", args: `{"path":"README.md","content":"# Cedar-19\nowner: team-8"}`}, {name: "read", args: `{"path":"README.md"}`}, {text: "Cedar-19"}}},
}

type result struct {
	ID       string   `json:"id"`
	Passed   bool     `json:"passed"`
	Response string   `json:"response"`
	Tools    []string `json:"tools"`
	Loops    int      `json:"loops"`
	Tokens   int64    `json:"tokens"`
	Failures []string `json:"failures,omitempty"`
}

func evaluate(c testCase, client openai.Client, cfg config.ModelConfig) result {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	file := &fixture{content: "# Orchid-72\nowner: team-8"}
	tools := []tool.Tool{mockFileTool{tool.ReadTool{}, file}, mockFileTool{tool.WriteTool{}, file}}
	prompt := strings.NewReplacer("{shell}", "unavailable", "{workspace_path}", "/workspace").Replace(agent.CodingAgentSystemPrompt)
	runner := agent.NewWithClient(client, cfg, prompt, tools, nil, ctxengine.NewContextEngine(nil, nil, nil), nil).WithMaxLoops(4)
	tr := observe.NewAgentTrace(c.id, "eval", c.id, c.query)
	events := make(chan types.StreamEvent)
	r := result{ID: c.id, Tools: []string{}}
	// 连续消费流式事件，记录模型发出的所有调用，包括不存在的工具。
	done := make(chan struct{})
	go func() {
		defer close(done)
		for e := range events {
			if e.Event == types.EventToolCall {
				r.Tools = append(r.Tools, e.ToolCall)
			}
		}
	}()
	out, err := runner.RunStreaming(ctx, nil, c.query, events, tr)
	close(events)
	<-done
	r.Response = out.Response
	r.Loops = tr.Summary.LLMCallCount
	r.Tokens = tr.Summary.TotalPromptTokens + tr.Summary.TotalCompletionTokens
	if err != nil {
		r.Failures = append(r.Failures, err.Error())
	}
	if !strings.Contains(r.Response, c.contains) {
		r.Failures = append(r.Failures, "回答缺少 "+c.contains)
	}
	// 修改后允许再读一次，验证写入结果。
	if !slices.Equal(r.Tools, c.tools) && !(c.wantFile != "" && slices.Equal(r.Tools, []string{"read", "write", "read"})) {
		r.Failures = append(r.Failures, fmt.Sprintf("预期工具顺序 %v", c.tools))
	}
	if file.err != nil {
		r.Failures = append(r.Failures, file.err.Error())
	}
	if c.wantFile != "" && strings.TrimSpace(file.content) != c.wantFile {
		r.Failures = append(r.Failures, "文件最终内容不符合预期")
	}
	r.Passed = len(r.Failures) == 0
	return r
}

func main() {
	mode := flag.String("mode", "mock", "mock 离线回放，real 调用 front_model")
	flag.Parse()
	cfg := config.ModelConfig{Model: "mock"}
	var client openai.Client
	switch *mode {
	case "mock":
	case "real":
		_ = godotenv.Load()
		conf, err := config.LoadAppConfig("config.json")
		if err != nil {
			log.Fatal(err)
		}
		cfg = conf.LLMProviders.FrontModel
		if cfg.Model == "" || cfg.BaseURL == "" {
			log.Fatal("请配置 front_model 的 model 和 base_url")
		}
		client = llm.NewLLMClient(cfg)
	default:
		log.Fatal("mode 必须是 mock 或 real")
	}
	results := make([]result, 0, len(cases))
	passed := 0
	for _, c := range cases {
		if *mode == "mock" {
			client = mockClient(c.script)
		}
		r := evaluate(c, client, cfg)
		results = append(results, r)
		if r.Passed {
			passed++
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(map[string]any{"mode": *mode, "model": cfg.Model, "passed": passed, "total": len(cases), "cases": results}); err != nil {
		log.Fatal(err)
	}
	if passed != len(cases) {
		os.Exit(1)
	}
}
