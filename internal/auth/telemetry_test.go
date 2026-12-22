package auth

import (
	"log/slog"
	"os"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
)

// installTraceRecorder points the process-wide global tracer provider at a
// recording provider and restores the previous one in TestMain. The delegate
// binds on the first SetTracerProvider call and never rebinds, so a per-test
// restore would silence every later test in the package.
func installTraceRecorder(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	recOnce.Do(func() {
		rec = tracetest.NewSpanRecorder()
		prev = otel.GetTracerProvider()
		otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	})
	t.Cleanup(func() { rec.Reset() })
	return rec
}

var (
	recOnce sync.Once
	rec     *tracetest.SpanRecorder
	prev    trace.TracerProvider
)

// TestMain runs the package's tests and then restores the global tracer
// provider installTraceRecorder replaced.
func TestMain(m *testing.M) {
	code := m.Run()
	if prev != nil {
		otel.SetTracerProvider(prev)
	}
	os.Exit(code)
}

// TestLoginChildSpansNestUnderFrameSpan drives one live login through the real
// net layer and proves the role's database child spans open under the frame's
// goathena.frame span: same trace, frame span as their parent.
func TestLoginChildSpansNestUnderFrameSpan(t *testing.T) {
	rec := installTraceRecorder(t)
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": account("secret")}}
	login := &LoginServer{
		Auth:     Authenticator{Accounts: accs},
		Sessions: session.NewMemory(),
		Log:      slog.New(slog.DiscardHandler),
	}
	addr := startLogin(t, login)
	conn := dialLogin(t, addr)

	if _, err := conn.Write(caLogin("hero", "secret")); err != nil {
		t.Fatal(err)
	}
	if opcode, _ := readFramed(t, conn); opcode != protocol.HeaderACAcceptLogin {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACAcceptLogin)
	}

	deadline := time.Now().Add(2 * time.Second)
	var frame, account, mint sdktrace.ReadOnlySpan
	for time.Now().Before(deadline) {
		frame, account, mint = findSpans(rec.Ended())
		if frame != nil && account != nil && mint != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if frame == nil || account == nil || mint == nil {
		t.Fatalf("recorded spans: frame=%v account=%v mint=%v", frame, account, mint)
	}

	if account.Parent().SpanID() != frame.SpanContext().SpanID() {
		t.Fatalf("db.auth.account parent = %s, want the frame span %s",
			account.Parent().SpanID(), frame.SpanContext().SpanID())
	}
	if mint.Parent().SpanID() != account.SpanContext().SpanID() {
		t.Fatalf("db.auth.session parent = %s, want db.auth.account %s",
			mint.Parent().SpanID(), account.SpanContext().SpanID())
	}
	for name, span := range map[string]sdktrace.ReadOnlySpan{
		"db.auth.account": account, "db.auth.session": mint,
	} {
		if span.SpanContext().TraceID() != frame.SpanContext().TraceID() {
			t.Fatalf("%s trace = %s, want the frame trace %s",
				name, span.SpanContext().TraceID(), frame.SpanContext().TraceID())
		}
	}
	assertSessionTraceParent(t, login, accs.byUserID["hero"].AccountID)
}

func assertSessionTraceParent(t *testing.T, login *LoginServer, accountID uint32) {
	t.Helper()
	sessRec, ok, err := login.Sessions.Get(t.Context(), accountID)
	if err != nil || !ok {
		t.Fatalf("session missing: ok=%v err=%v", ok, err)
	}
	if sessRec.TraceParent == "" {
		t.Fatal("minted session is missing TraceParent")
	}
}

// findSpans picks the three spans the login flow records out of the recorder.
func findSpans(ended []sdktrace.ReadOnlySpan) (frame, account, mint sdktrace.ReadOnlySpan) {
	for _, span := range ended {
		switch span.Name() {
		case "goathena.frame":
			frame = span
		case "db.auth.account":
			account = span
		case "db.auth.session":
			mint = span
		}
	}
	return frame, account, mint
}
