package server_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/otel"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/ymkhimself/baby-agent/agent"
	"github.com/ymkhimself/baby-agent/config"
	ctxengine "github.com/ymkhimself/baby-agent/context"
	"github.com/ymkhimself/baby-agent/observe"
	"github.com/ymkhimself/baby-agent/server"
	"github.com/ymkhimself/baby-agent/vo"
)

func TestChatObservability(t *testing.T) {
	var calls atomic.Int32
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		delta := `{"role":"assistant","content":"done"}`
		finish := "stop"
		if calls.Add(1) == 1 {
			delta = `{"role":"assistant","tool_calls":[{"index":0,"id":"call1","type":"function","function":{"name":"missing","arguments":"{}"}}]}`
			finish = "tool_calls"
		}
		fmt.Fprintf(w, `data: {"id":"chat1","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":%s,"finish_reason":"%s"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}

data: [DONE]

`, delta, finish)
	}))
	defer model.Close()
	rec := tracetest.NewSpanRecorder()
	tp := sdk.NewTracerProvider(sdk.WithSpanProcessor(rec))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	defer func() { otel.SetTracerProvider(previous); _ = tp.Shutdown(context.Background()) }()
	metrics := observe.NewMetrics(prometheus.DefaultRegisterer)
	for _, c := range []prometheus.Collector{metrics.Requests, metrics.InFlight, metrics.Duration, metrics.FirstToken, metrics.Tokens, metrics.TokensPerSec, metrics.ToolCalls, metrics.ToolDuration} {
		defer prometheus.Unregister(c)
	}
	client := openai.NewClient(
		option.WithBaseURL(model.URL+"/"), option.WithHTTPClient(model.Client()),
		option.WithAPIKey("test"), option.WithMaxRetries(0),
	)
	runner := agent.NewWithClient(client, config.ModelConfig{Model: "mock"}, "", nil, nil, ctxengine.NewContextEngine(nil, nil, nil), metrics)
	db, err := server.InitDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseDB(db)
	s := server.NewServer(db, runner)
	conv, err := s.CreateConversation(vo.CreateConversationReq{UserID: "test"})
	if err != nil {
		t.Fatal(err)
	}
	router := server.NewRouter(s, metrics)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, r)
		return w
	}
	stream := request("POST", "/api/conversation/"+conv.ConversationID+"/message", `{"user_id":"test","query":"hello"}`)
	msgs, err := s.ListMessages(conv.ConversationID)
	if err != nil || len(msgs) != 1 {
		t.Fatalf("messages: %v, stream: %s", err, stream.Body)
	}
	id := msgs[0].TraceID
	if len(id) != 32 || !strings.Contains(stream.Body.String(), id) {
		t.Fatalf("trace id %q, stream %s", id, stream.Body)
	}
	spans := rec.Ended()
	if len(spans) != 4 || spans[3].Name() != "agent.query" {
		t.Fatalf("unexpected spans: %v", spans)
	}
	for i, name := range []string{"llm.call", "tool.call", "llm.call"} {
		if spans[i].Name() != name || spans[i].Parent().SpanID() != spans[3].SpanContext().SpanID() || spans[i].SpanContext().TraceID().String() != id {
			t.Fatalf("incorrect span %s", name)
		}
	}
	path := "/api/trace/" + id
	response := request("GET", path, "")
	for _, want := range []string{id, `"LLMCallCount":2`, `"TotalPromptTokens":6`, `"ToolCallCount":1`, `"status":"error"`, `"query_end"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Fatalf("missing %s in %s", want, response.Body)
		}
	}
	m := request("GET", "/metrics", "")
	if !strings.Contains(m.Body.String(), `babyagent_tool_calls_total{status="error",tool="unknown"} 1`) || !strings.Contains(m.Body.String(), "babyagent_llm_first_token_duration_seconds_count") {
		t.Error("missing metrics")
	}
	if err := s.DeleteConversation(conv.ConversationID); err != nil {
		t.Fatal(err)
	}
	if request("GET", path, "").Code != 404 {
		t.Error("deleted trace remains")
	}
}
