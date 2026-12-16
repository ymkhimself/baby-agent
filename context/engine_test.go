package context

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/openai/openai-go/v4"
	"github.com/ymkhimself/baby-agent/storage"
)

type fakeSummaryCall struct {
	running string
	batch   []OpenAIMessage
}

type fakeSummarizer struct {
	limit int
	calls []fakeSummaryCall
}

func (f *fakeSummarizer) GetSummaryInputTokenLimit() int { return f.limit }

func (f *fakeSummarizer) Summarize(_ context.Context, running string, msgs []OpenAIMessage) (string, error) {
	f.calls = append(f.calls, fakeSummaryCall{running: running, batch: msgs})
	return fmt.Sprintf("summary-%d", len(f.calls)), nil
}

type fakePolicy struct {
	name    string
	should  bool
	applied bool
	err     error
}

func (p *fakePolicy) Name() string { return p.name }
func (p *fakePolicy) ShouldApply(context.Context, *Engine) bool { return p.should }
func (p *fakePolicy) Apply(_ context.Context, e *Engine) (PolicyResult, error) {
	p.applied = true
	if p.err != nil {
		return PolicyResult{}, p.err
	}
	return PolicyResult{Messages: e.messages, ContextTokens: e.contextTokens}, nil
}

func newTestEngine(policies ...Policy) *Engine {
	e := NewContextEngine(policies, nil)
	e.Init("you are {runtime} at {workspace_path}", TokenBudget{ContextWindow: 1000})
	return e
}

func TestCountTokensCountsToolContent(t *testing.T) {
	short := CountTokens(openai.ToolMessage("hi", "c1"))
	long := CountTokens(openai.ToolMessage(strings.Repeat("hello ", 100), "c2"))
	if long <= short {
		t.Fatalf("long tool content should cost more: short=%d long=%d", short, long)
	}
}

func TestTruncatePolicyPreservesSummaryAndRecent(t *testing.T) {
	p := NewTruncatePolicy(2, 0.5)
	e := newTestEngine()
	e.messages = []messageWrap{
		{Message: openai.UserMessage(summaryMessagePrefix + "old summary"), Tokens: 10},
		{Message: openai.UserMessage("u1"), Tokens: 5},
		{Message: openai.AssistantMessage("a1"), Tokens: 5},
		{Message: openai.ToolMessage("t1", "c1"), Tokens: 5},
		{Message: openai.UserMessage("u2"), Tokens: 5},
		{Message: openai.AssistantMessage("a2"), Tokens: 5},
		{Message: openai.ToolMessage("t2", "c2"), Tokens: 5},
	}
	e.contextTokens = 40

	r, err := p.Apply(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Messages) == 0 || !isSummaryMessage(r.Messages[0].Message) {
		t.Fatal("summary message should be preserved at index 0")
	}
	if r.Messages[len(r.Messages)-1].Message.OfTool == nil {
		t.Fatal("recent messages should be kept")
	}
	if r.ContextTokens >= e.contextTokens {
		t.Fatalf("tokens should decrease: before=%d after=%d", e.contextTokens, r.ContextTokens)
	}
}

func TestSummaryPolicyRolling(t *testing.T) {
	fake := &fakeSummarizer{limit: 10000}
	p := NewSummaryPolicy(fake, 1, 2, 0.5)
	e := newTestEngine()
	for i := 0; i < 6; i++ {
		e.messages = append(e.messages, messageWrap{
			Message: openai.UserMessage(fmt.Sprintf("m%d", i)), Tokens: 10,
		})
	}
	e.contextTokens = 60

	r, err := p.Apply(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 3 {
		t.Fatalf("expected 3 batches, got %d", len(fake.calls))
	}
	if fake.calls[0].running != "" {
		t.Fatalf("first call should have empty running summary: %q", fake.calls[0].running)
	}
	if fake.calls[1].running != "summary-1" || fake.calls[2].running != "summary-2" {
		t.Fatal("running summary was not carried across batches")
	}
	if len(r.Messages) != 2 {
		t.Fatalf("expected 1 summary + 1 recent, got %d", len(r.Messages))
	}
	if !isSummaryMessage(r.Messages[0].Message) {
		t.Fatal("first message should be the summary")
	}
}

func TestOffloadPolicyStoresAndPreviews(t *testing.T) {
	store := storage.NewMemoryStorage()
	p := NewOffloadPolicy(store, 0.5, 0, 20)
	e := newTestEngine()
	long := strings.Repeat("长", 100)
	e.messages = []messageWrap{
		{Message: openai.ToolMessage(long, "c1"), Tokens: 100},
		{Message: openai.ToolMessage("short", "c2"), Tokens: 5},
	}
	e.contextTokens = 105

	r, err := p.Apply(context.Background(), e)
	if err != nil {
		t.Fatal(err)
	}
	content := *r.Messages[0].Message.GetContent().AsAny().(*string)
	if !strings.Contains(content, "load_storage") {
		t.Fatal("preview should mention load_storage")
	}
	if strings.Contains(content, long) {
		t.Fatal("long content should be replaced by preview")
	}
	shortContent := *r.Messages[1].Message.GetContent().AsAny().(*string)
	if shortContent != "short" {
		t.Fatalf("short tool message should be untouched: %q", shortContent)
	}
}

func TestEngineCommitAppliesPolicy(t *testing.T) {
	fp := &fakePolicy{name: "fake", should: true}
	e := newTestEngine(fp)
	draft := e.StartTurn(openai.UserMessage("hi"))
	if err := e.CommitTurn(context.Background(), draft); err != nil {
		t.Fatal(err)
	}
	if !fp.applied {
		t.Fatal("policy should have been applied")
	}
	if len(e.messages) != 1 {
		t.Fatalf("expected 1 committed message, got %d", len(e.messages))
	}
}

func TestEngineRollbackOnPolicyError(t *testing.T) {
	fp := &fakePolicy{name: "fake", should: true, err: errors.New("boom")}
	e := newTestEngine(fp)
	before := e.contextTokens
	draft := e.StartTurn(openai.UserMessage("hi"))
	if err := e.CommitTurn(context.Background(), draft); err == nil {
		t.Fatal("expected an error from policy")
	}
	if len(e.messages) != 0 {
		t.Fatalf("messages should roll back, got %d", len(e.messages))
	}
	if e.contextTokens != before {
		t.Fatalf("tokens should roll back: before=%d after=%d", before, e.contextTokens)
	}
}
