package observe

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
)

func TestOTLPExportOnShutdown(t *testing.T) {
	var received atomic.Bool
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/traces" && r.Method == "POST" && r.ContentLength > 0 {
			received.Store(true)
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", collector.URL)
	prev := otel.GetTracerProvider()
	defer otel.SetTracerProvider(prev)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown, err := InitTracer(ctx, "test")
	if err != nil {
		t.Fatal(err)
	}
	_, span := StartAgentSpan(ctx, "conversation", "message")
	span.End()
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if !received.Load() {
		t.Fatal("expected OTLP trace export")
	}
}
