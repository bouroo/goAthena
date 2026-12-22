package telemetry

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

func TestInfoFallback(t *testing.T) {
	info := Info()
	if info.Version == "" {
		t.Fatal("Info().Version must not be empty")
	}
	if Version() != info.Version {
		t.Fatalf("Version() = %q, want %q", Version(), info.Version)
	}
}

func TestTraceParentRoundTrip(t *testing.T) {
	tp := sdktrace.NewTracerProvider()
	ctx, span := tp.Tracer("test").Start(context.Background(), "login")
	defer span.End()

	encoded := InjectTraceParent(ctx)
	if encoded == "" {
		t.Fatal("InjectTraceParent returned empty string for active span")
	}
	extracted := ExtractTraceParent(context.Background(), encoded)
	sc := trace.SpanContextFromContext(extracted)
	if !sc.IsValid() {
		t.Fatalf("extracted span context is invalid from %q", encoded)
	}
	if sc.TraceID() != span.SpanContext().TraceID() {
		t.Fatalf("trace ID = %s, want %s", sc.TraceID(), span.SpanContext().TraceID())
	}
	if sc.SpanID() != span.SpanContext().SpanID() {
		t.Fatalf("span ID = %s, want %s", sc.SpanID(), span.SpanContext().SpanID())
	}
	if got := InjectTraceParent(context.Background()); got != "" {
		t.Fatalf("InjectTraceParent(Background) = %q, want empty", got)
	}
}
