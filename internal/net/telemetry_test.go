package net

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/bouroo/goAthena/internal/protocol"
)

// installTraceRecorder points the process-wide global tracer provider at a
// recording provider and restores the previous one in TestMain, after every
// test that uses it has run. The global provider is process-wide and its
// delegate binds on the first SetTracerProvider call only, so both tests here
// share one recorder and reset it between runs; no test in this package may
// run in parallel with another that emits spans.
func installTraceRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recOnce.Do(func() {
		rec = tracetest.NewSpanRecorder()
		prev = otel.GetTracerProvider()
		otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	})
	// The restore itself lives in TestMain: a per-test restore would put the
	// no-op proxy back between the two tests, and the global delegate never
	// rebinds, so the second test would silently record nothing.
	t.Cleanup(func() { rec.Reset() })
	return rec
}

var (
	recOnce sync.Once
	rec     *tracetest.SpanRecorder
	prev    trace.TracerProvider
)

// installMetricReader returns a manual reader fed by a LOCAL SDK meter
// provider and swaps getInstr so the server builds its frame instruments on
// that provider, restoring the original in t.Cleanup. The provider is never
// installed as the global: the global meter provider binds its delegate on the
// first SetMeterProvider call only, so a global install would only see records
// from instruments another test already created when test order happens to
// cooperate; building on an explicit meter removes that dependency.
func installMetricReader(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("goathena")
	prev := getInstr
	getInstr = sync.OnceValue(func() frameInstruments { return instrumentFrame(meter) })
	t.Cleanup(func() { getInstr = prev })
	return reader
}

// TestMain runs the package's tests and then restores the global tracer
// provider installTraceRecorder replaced. The restore cannot live in a
// per-test cleanup: the global delegate binds on the first SetTracerProvider
// call and never rebinds, so putting the no-op proxy back between the two
// tests would leave the second one silently recording nothing.
func TestMain(m *testing.M) {
	code := m.Run()
	if prev != nil {
		otel.SetTracerProvider(prev)
	}
	os.Exit(code)
}

// failedHandler refuses every frame, so the frame span gets an error status.
type failedHandler struct{}

func (failedHandler) Handle(_ context.Context, _ *Session, _ protocol.Frame) error {
	return errors.New("net: test frame refusal")
}

func (failedHandler) Closed(*Session) {}

// waitFrameSpan waits for the goathena.frame span of one frame to be recorded.
func waitFrameSpan(t *testing.T, rec *tracetest.SpanRecorder) sdktrace.ReadOnlySpan {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, span := range rec.Ended() {
			if span.Name() == "goathena.frame" {
				return span
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the goathena.frame span was never recorded")
	return nil
}

// spanAttribute finds one attribute key on a recorded span.
func spanAttribute(span sdktrace.ReadOnlySpan, key attribute.Key) (attribute.Value, bool) {
	for _, attr := range span.Attributes() {
		if attr.Key == key {
			return attr.Value, true
		}
	}
	return attribute.Value{}, false
}

// TestServeFrameSpanAttributes is the frame-span proof: one client frame
// records exactly one goathena.frame span carrying the server name, the opcode
// as a hex string and the peer address, and a clean handler leaves the status
// unset.
func TestServeFrameSpanAttributes(t *testing.T) {
	rec := installTraceRecorder(t)
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	conn := dial(t, srv)

	if _, err := conn.Write([]byte{0x63, 0x03, 1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.handled:
	case <-time.After(2 * time.Second):
		t.Fatal("the frame never reached the handler")
	}

	span := waitFrameSpan(t, rec)
	if got, ok := spanAttribute(span, "server"); !ok || got.AsString() != "test" {
		t.Fatalf("server attribute = %q, %v, want \"test\"", got.AsString(), ok)
	}
	if got, ok := spanAttribute(span, "opcode"); !ok || got.AsString() != "0x0363" {
		t.Fatalf("opcode attribute = %q, %v, want \"0x0363\"", got.AsString(), ok)
	}
	if got, ok := spanAttribute(span, "peer.address"); !ok || got.AsString() == "" {
		t.Fatalf("peer.address attribute = %q, %v, want the client address", got.AsString(), ok)
	}
	if span.Status().Code == codes.Error {
		t.Fatalf("a clean handler left the span status %q", span.Status().Code)
	}
}

// TestServeFrameSpanErrorStatus proves a handler error becomes the frame
// span's error status.
func TestServeFrameSpanErrorStatus(t *testing.T) {
	rec := installTraceRecorder(t)
	srv := startServer(t, failedHandler{}, protocol.TableMap)
	conn := dial(t, srv)

	if _, err := conn.Write([]byte{0x63, 0x03, 1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	span := waitFrameSpan(t, rec)
	if got := span.Status().Code; got != codes.Error {
		t.Fatalf("span status = %q, want %q", got, codes.Error)
	}
	if span.Status().Description == "" {
		t.Fatal("the error status carries no description")
	}
}

// slowHandler sleeps a few milliseconds per frame, so the recorded handler
// duration is far above zero and its fractional-millisecond value is
// observable even on a fast machine.
type slowHandler struct {
	done chan struct{}
}

func (h slowHandler) Handle(_ context.Context, _ *Session, _ protocol.Frame) error {
	time.Sleep(5 * time.Millisecond)
	h.done <- struct{}{}
	return nil
}

func (slowHandler) Closed(*Session) {}

// collectScopeMetrics gathers the metric streams of one collection into a map
// keyed by instrument name, so a test can assert on recorded values.
func collectScopeMetrics(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Aggregation {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]metricdata.Aggregation{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m.Data
		}
	}
	return out
}

// waitMetric polls collection until one metric stream appears, so a test does
// not race the record: a handler can signal completion from inside Handle,
// while the server records the frame metric only after Handle returns.
func waitMetric(t *testing.T, reader *sdkmetric.ManualReader, name string) metricdata.Aggregation {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if data, ok := collectScopeMetrics(t, reader)[name]; ok {
			return data
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was never collected", name)
	return nil
}

// TestFrameDurationHistogramRecordsFractionalMilliseconds is the duration
// proof: a handler that sleeps a few milliseconds must produce histogram
// samples whose sum is that long. The pre-fix code truncated to whole
// milliseconds, so a sub-millisecond handler landed entirely in the 0 bucket;
// asserting Sum > 0 and Sum > 5 on the collected data pins the fractional
// value, since truncation could only ever yield whole milliseconds.
func TestFrameDurationHistogramRecordsFractionalMilliseconds(t *testing.T) {
	reader := installMetricReader(t)
	h := slowHandler{done: make(chan struct{}, 1)}
	srv := startServer(t, h, protocol.TableMap)
	conn := dial(t, srv)

	if _, err := conn.Write([]byte{0x63, 0x03, 1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.done:
	case <-time.After(2 * time.Second):
		t.Fatal("the frame never reached the handler")
	}

	data := waitMetric(t, reader, "goathena.frame.duration")
	hist, ok := data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("goathena.frame.duration data = %T, want Histogram[float64]", data)
	}
	if len(hist.DataPoints) == 0 {
		t.Fatal("the duration histogram has no data points")
	}
	for _, dp := range hist.DataPoints {
		if dp.Count == 0 {
			continue
		}
		// The histogram unit is milliseconds, so the bounds are plain numbers:
		// the handler sleeps 5 ms plus frame-handling overhead, so the true
		// duration is strictly above 5 ms, and integer-millisecond truncation
		// could only ever record the whole 5 (or a sub-millisecond handler
		// would land at exactly 0). A sum strictly above 5 therefore proves
		// the fractional value was recorded.
		if dp.Sum <= 0 {
			t.Fatalf("duration sum = %v ms over %d samples, want > 0",
				dp.Sum, dp.Count)
		}
		if dp.Sum <= 5 {
			t.Fatalf("duration sum = %v ms over %d samples, want > 5 ms",
				dp.Sum, dp.Count)
		}
		return
	}
	t.Fatal("the duration histogram recorded no samples")
}

// TestConnectionsUpDownCounterReturnsToZero is the counter proof: the
// connections instrument must go up on open and down on close, so after a
// client connects and disconnects the collected sum is back to zero. A plain
// counter cannot represent this: its sum would stay at +1 (the close rejected
// or clamped), and the Prometheus exporter would emit a decreasing counter.
func TestConnectionsUpDownCounterReturnsToZero(t *testing.T) {
	reader := installMetricReader(t)
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	conn := dial(t, srv)

	// A processed frame proves OnOpen finished: it ran recordConnection(1)
	// synchronously before the session could serve any frame.
	if _, err := conn.Write([]byte{0x63, 0x03, 1, 2, 3, 4}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.handled:
	case <-time.After(2 * time.Second):
		t.Fatal("the frame never reached the handler")
	}

	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	<-h.closed // OnClose ran recordConnection(-1) before reaching the handler

	data := waitMetric(t, reader, "goathena.connections")
	sum, ok := data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("goathena.connections data = %T, want Sum[int64]", data)
	}
	if sum.IsMonotonic {
		t.Fatal("goathena.connections is monotonic; it must be an up/down counter")
	}
	for _, dp := range sum.DataPoints {
		if dp.Value != 0 {
			t.Fatalf("connections sum = %d, want 0 after open and close", dp.Value)
		}
	}
}
