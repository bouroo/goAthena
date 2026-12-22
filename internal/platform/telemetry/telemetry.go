// Package telemetry wires OpenTelemetry traces (OTLP) and metrics (Prometheus
// exporter), so one registry is the single source for /metrics.
package telemetry

import (
	"context"
	"fmt"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otelprom "go.opentelemetry.io/otel/exporters/prometheus"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/bouroo/goAthena/internal/config"
)

// Provider owns the OTel instrumentation installed on the global otel handles.
type Provider struct {
	shutdown []func(context.Context) error
	metrics  http.Handler
}

// Setup installs global trace and metric providers. The Prometheus handler in
// the result is always usable; OTLP trace export only starts when an endpoint
// is configured.
func Setup(ctx context.Context, cfg config.Telemetry) (Provider, error) {
	res := resource.NewSchemaless(
		attribute.String("service.name", cfg.ServiceName),
		attribute.String("service.version", Version()),
	)

	var p Provider

	registry := prometheus.NewRegistry()
	reg, err := otelprom.New(otelprom.WithRegisterer(registry))
	if err != nil {
		return Provider{}, fmt.Errorf("prometheus metric exporter: %w", err)
	}
	meterProvider := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reg),
	)
	otel.SetMeterProvider(meterProvider)
	p.shutdown = append(p.shutdown, meterProvider.Shutdown)
	p.metrics = promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{}, propagation.Baggage{},
	))

	traceOpts := []sdktrace.TracerProviderOption{sdktrace.WithResource(res)}
	if cfg.OTLPEndpoint != "" {
		expOpts := []otlptracegrpc.Option{otlptracegrpc.WithEndpoint(cfg.OTLPEndpoint)}
		if cfg.Insecure {
			expOpts = append(expOpts, otlptracegrpc.WithInsecure())
		}
		exp, err := otlptracegrpc.New(ctx, expOpts...)
		if err != nil {
			_ = meterProvider.Shutdown(ctx)
			return Provider{}, fmt.Errorf("otlp trace exporter: %w", err)
		}
		traceOpts = append(traceOpts, sdktrace.WithBatcher(exp))
	}
	tracerProvider := sdktrace.NewTracerProvider(traceOpts...)
	otel.SetTracerProvider(tracerProvider)
	p.shutdown = append(p.shutdown, tracerProvider.Shutdown)

	return p, nil
}

// Metrics is the Prometheus scrape handler.
func (p Provider) Metrics() http.Handler { return p.metrics }

// Tracer returns a tracer in the named scope from the global tracer provider.
// The net layer and the roles take their tracers through here, so one provider
// serves the whole process: Setup installs it at boot, and the global provider
// forwards tracers created before Setup to the delegate once it lands.
func Tracer(name string) trace.Tracer { return otel.Tracer(name) }

// Shutdown flushes and stops every provider, newest first.
func (p Provider) Shutdown(ctx context.Context) error {
	var firstErr error
	for i := len(p.shutdown) - 1; i >= 0; i-- {
		if err := p.shutdown[i](ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// InjectTraceParent serializes the span context in ctx as a W3C traceparent
// string, or returns "" when ctx carries no valid span context.
func InjectTraceParent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

// ExtractTraceParent parses a W3C traceparent string onto ctx so callers can
// link cross-role spans back to the originating login trace. An empty or
// invalid value returns ctx unchanged.
func ExtractTraceParent(ctx context.Context, traceParent string) context.Context {
	if traceParent == "" {
		return ctx
	}
	carrier := propagation.MapCarrier{"traceparent": traceParent}
	return propagation.TraceContext{}.Extract(ctx, carrier)
}
