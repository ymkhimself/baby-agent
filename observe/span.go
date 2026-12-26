// Adapted from study-baby-agent/ch11 for baby-agent (Apache-2.0).
package observe

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const scopeName = "baby-agent"

func StartAgentSpan(ctx context.Context, conversationID, messageID string) (context.Context, trace.Span) {
	return otel.Tracer(scopeName).Start(ctx, "agent.query", trace.WithAttributes(attribute.String("conversation.id", conversationID), attribute.String("message.id", messageID)))
}

func StartLLMSpan(ctx context.Context, model string, loop int) (context.Context, trace.Span) {
	return otel.Tracer(scopeName).Start(ctx, "llm.call", trace.WithAttributes(attribute.String("gen_ai.request.model", model), attribute.Int("agent.loop", loop)))
}

func StartToolSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	return otel.Tracer(scopeName).Start(ctx, "tool.call", trace.WithAttributes(attribute.String("tool.name", name)))
}
