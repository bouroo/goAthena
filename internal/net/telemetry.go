package net

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/bouroo/goAthena/internal/platform/telemetry"
	"github.com/bouroo/goAthena/internal/protocol"
)

// The tracer and the four metrics are resolved once, lazily, from the global
// providers: telemetry.Setup installs them at boot, and a test binary that
// never sets one up gets the no-op defaults. The global provider forwards a
// tracer or meter handed out before Setup to the real delegate, so resolving
// early is safe. Attribute keys stay low-cardinality: role and opcode only.
var (
	getTracer = sync.OnceValue(func() trace.Tracer { return telemetry.Tracer("goathena.net") })
	// getInstr is a package-level variable, not an inline sync.OnceValue, so
	// tests can swap it to build instruments on their own meter: the global
	// meter provider binds its delegate on the first SetMeterProvider call
	// only, so a test installing an SDK provider after another test already
	// consumed the instruments would only see records when test order happens
	// to cooperate. Production code never writes it.
	getInstr = sync.OnceValue(func() frameInstruments { return instrumentFrame(otel.Meter("goathena")) })
)

func instrumentFrame(m metric.Meter) frameInstruments {
	frames, _ := m.Int64Counter("goathena.frames",
		metric.WithUnit("1"),
		metric.WithDescription("client frames handled, by role and opcode"))
	errors, _ := m.Int64Counter("goathena.frame.errors",
		metric.WithUnit("1"),
		metric.WithDescription("client frames whose handler failed, by role and opcode"))
	duration, _ := m.Float64Histogram("goathena.frame.duration",
		metric.WithUnit("ms"),
		metric.WithDescription("client frame handler duration in milliseconds"))
	// An up/down counter, not a counter: the value goes down on close, and the
	// Prometheus exporter only maps a non-monotonic sum to a gauge a scrape can
	// read; a plain counter's sum would trend negative under rate().
	connections, _ := m.Int64UpDownCounter("goathena.connections",
		metric.WithDescription("open client connections, up on open and down on close"))
	return frameInstruments{frames, errors, duration, connections}
}

type frameInstruments struct {
	frames      metric.Int64Counter
	errors      metric.Int64Counter
	duration    metric.Float64Histogram
	connections metric.Int64UpDownCounter
}

// traceFrame opens the goathena.frame span for one client frame: the role
// name, the opcode as a hex string, and the peer address. The returned context
// carries the span into the handler, so a role's child spans link to it.
func (s *Server) traceFrame(sess *Session, f protocol.Frame) (context.Context, trace.Span) {
	peer := ""
	if sess.Remote != nil {
		peer = sess.Remote.String()
	}
	return getTracer().Start(context.Background(), "goathena.frame",
		trace.WithAttributes(
			attribute.String("server", s.Name),
			attribute.String("opcode", fmt.Sprintf("0x%04X", f.Opcode)),
			attribute.String("peer.address", peer),
		))
}

// recordFrame counts the frame and its handler duration in milliseconds, plus
// the error counter when the handler failed.
func (s *Server) recordFrame(f protocol.Frame, err error, start time.Time) {
	instr := getInstr()
	role := attribute.String("role", s.Name)
	op := attribute.String("opcode", fmt.Sprintf("0x%04X", f.Opcode))
	ctx := context.Background()
	instr.frames.Add(ctx, 1, metric.WithAttributes(role, op))
	// Fractional milliseconds: a whole-millisecond truncation would collapse
	// sub-millisecond handlers into the 0 bucket, measuring nothing.
	instr.duration.Record(ctx, float64(time.Since(start).Microseconds())/1000, metric.WithAttributes(role))
	if err != nil {
		instr.errors.Add(ctx, 1, metric.WithAttributes(role, op))
	}
}

// recordConnection moves the up/down connection counter for one role.
func (s *Server) recordConnection(delta int64) {
	getInstr().connections.Add(context.Background(), delta,
		metric.WithAttributes(attribute.String("role", s.Name)))
}
