package loadgen

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/auth"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
)

// The golden bytes below are the layouts cmd/e2e/main.go assembles by hand.
// Each test pins one encoder against them, so a wire-format drift fails here
// rather than against a live server.

func TestCaLoginGoldenBytes(t *testing.T) {
	got := caLogin("hero", "secret")
	if len(got) != 53 {
		t.Fatalf("body = %d bytes, want 53", len(got))
	}
	// cmd/e2e/main.go:1492-1498: version 55 at 0, user at 4, password at 28.
	if v := binary.LittleEndian.Uint32(got[0:]); v != 55 {
		t.Fatalf("version = %d, want 55", v)
	}
	if u := cString(got[4:28]); u != "hero" {
		t.Fatalf("user = %q, want hero", u)
	}
	if p := cString(got[28:52]); p != "secret" {
		t.Fatalf("password = %q, want secret", p)
	}
	// The repo's own decoder must read the same body back.
	decoded, err := protocol.DecodeCALogin(got)
	if err != nil {
		t.Fatalf("DecodeCALogin: %v", err)
	}
	if decoded.Version != 55 || decoded.Username != "hero" || decoded.Password != "secret" {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestConnectBodyGoldenBytes(t *testing.T) {
	cred := credential{aid: 2000001, loginID1: 0x11223344, loginID2: 0x55667788, sex: 1}
	got := connectBody(cred)
	// cmd/e2e/main.go:89-93: AID@0, loginID1@4, loginID2@8, sex@14.
	want := make([]byte, 15)
	binary.LittleEndian.PutUint32(want[0:], 2000001)
	binary.LittleEndian.PutUint32(want[4:], 0x11223344)
	binary.LittleEndian.PutUint32(want[8:], 0x55667788)
	want[14] = 1
	if !bytes.Equal(got, want) {
		t.Fatalf("connect body = %x, want %x", got, want)
	}
}

func TestMakeCharBodyGoldenBytes(t *testing.T) {
	got := makeCharBody("E2EHero")
	// cmd/e2e/main.go:180-186: name@0, slot@24, hair colour@25, hair style@27,
	// job@29, sex@33.
	if len(got) != 34 {
		t.Fatalf("body = %d bytes, want 34", len(got))
	}
	if n := cString(got[0:24]); n != "E2EHero" {
		t.Fatalf("name = %q, want E2EHero", n)
	}
	if got[24] != 0 {
		t.Fatalf("slot = %d, want 0", got[24])
	}
	if v := binary.LittleEndian.Uint16(got[25:]); v != 0 {
		t.Fatalf("hair colour = %d, want 0", v)
	}
	if v := binary.LittleEndian.Uint16(got[27:]); v != 1 {
		t.Fatalf("hair style = %d, want 1", v)
	}
	if v := binary.LittleEndian.Uint32(got[29:]); v != 0 {
		t.Fatalf("job = %d, want 0 (novice)", v)
	}
	if got[33] != 1 {
		t.Fatalf("sex = %d, want 1", got[33])
	}
}

func TestEnterBodyGoldenBytes(t *testing.T) {
	cred := credential{aid: 2000001, loginID1: 0x11223344, loginID2: 0x55667788, sex: 1}
	got := enterBody(cred, 150000)
	// cmd/e2e/main.go:293-298: AID@0, CID@4, authCode@8, tick@12, sex@16.
	if len(got) != 17 {
		t.Fatalf("body = %d bytes, want 17", len(got))
	}
	if v := binary.LittleEndian.Uint32(got[0:]); v != 2000001 {
		t.Fatalf("AID = %d, want 2000001", v)
	}
	if v := binary.LittleEndian.Uint32(got[4:]); v != 150000 {
		t.Fatalf("CID = %d, want 150000", v)
	}
	if v := binary.LittleEndian.Uint32(got[8:]); v != 0x11223344 {
		t.Fatalf("authCode = %d, want 0x11223344", v)
	}
	if v := binary.LittleEndian.Uint32(got[12:]); v != 1 {
		t.Fatalf("tick = %d, want 1", v)
	}
	if got[16] != 1 {
		t.Fatalf("sex = %d, want 1", got[16])
	}
	// The repo's own decoder must read the same body back.
	decoded, err := protocol.DecodeCZEnter(got)
	if err != nil {
		t.Fatalf("DecodeCZEnter: %v", err)
	}
	if decoded.AccountID != 2000001 || decoded.CharID != 150000 || decoded.AuthCode != 0x11223344 || decoded.Sex != 1 {
		t.Fatalf("decoded = %+v", decoded)
	}
}

func TestWriteFrameGoldenBytes(t *testing.T) {
	// writeFrame is the client framing: opcode then body, no length field
	// (cmd/e2e/main.go:1500-1508).
	var buf net.Conn = &pipeConn{bytes: make([]byte, 0, 64)}
	if err := writeFrame(buf, protocol.HeaderCAReqHash, nil); err != nil {
		t.Fatal(err)
	}
	if err := writeFrame(buf, protocol.HeaderCZLoadEndAck, nil); err != nil {
		t.Fatal(err)
	}
	want := []byte{0xDB, 0x01, 0x7D, 0x00}
	if !bytes.Equal(buf.(*pipeConn).bytes, want) {
		t.Fatalf("frames = %x, want %x", buf.(*pipeConn).bytes, want)
	}
}

// pipeConn is a net.Conn that records writes, so the frame encoders can be
// tested without a server.
type pipeConn struct {
	bytes  []byte
	remote net.Addr
}

func (p *pipeConn) Write(b []byte) (int, error)      { p.bytes = append(p.bytes, b...); return len(b), nil }
func (p *pipeConn) Read([]byte) (int, error)         { return 0, errors.New("eof") }
func (p *pipeConn) Close() error                     { return nil }
func (p *pipeConn) LocalAddr() net.Addr              { return p.remote }
func (p *pipeConn) RemoteAddr() net.Addr             { return p.remote }
func (p *pipeConn) SetDeadline(time.Time) error      { return nil }
func (p *pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (p *pipeConn) SetWriteDeadline(time.Time) error { return nil }

func TestPercentile(t *testing.T) {
	samples := []time.Duration{
		10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond,
		40 * time.Millisecond, 50 * time.Millisecond, 60 * time.Millisecond,
		70 * time.Millisecond, 80 * time.Millisecond, 90 * time.Millisecond,
		100 * time.Millisecond,
	}
	// Nearest-rank: p50 of 10 sorted samples is index 5 (60ms), p95 index 9
	// (100ms), p99 index 9 (100ms).
	if got := percentile(samples, 50); got != 60*time.Millisecond {
		t.Fatalf("p50 = %s, want 60ms", got)
	}
	if got := percentile(samples, 95); got != 100*time.Millisecond {
		t.Fatalf("p95 = %s, want 100ms", got)
	}
	if got := percentile(samples, 99); got != 100*time.Millisecond {
		t.Fatalf("p99 = %s, want 100ms", got)
	}
	if got := percentile(nil, 95); got != 0 {
		t.Fatalf("empty p95 = %s, want 0", got)
	}
	// Unsorted input must give the same answer.
	shuffled := []time.Duration{100 * time.Millisecond, 10 * time.Millisecond, 60 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond, 40 * time.Millisecond, 50 * time.Millisecond, 70 * time.Millisecond, 80 * time.Millisecond, 90 * time.Millisecond}
	if got := percentile(shuffled, 50); got != 60*time.Millisecond {
		t.Fatalf("shuffled p50 = %s, want 60ms", got)
	}
}

func TestStatsOf(t *testing.T) {
	samples := []time.Duration{5, 10, 15, 20, 25}
	s := statsOf(samples, 2)
	if s.Count != 5 || s.Fail != 2 {
		t.Fatalf("count/fail = %d/%d, want 5/2", s.Count, s.Fail)
	}
	if s.Min != 5 || s.Max != 25 {
		t.Fatalf("min/max = %d/%d, want 5/25", s.Min, s.Max)
	}
	if s.P50 != 15 || s.P95 != 25 || s.P99 != 25 {
		t.Fatalf("p50/p95/p99 = %d/%d/%d, want 15/25/25", s.P50, s.P95, s.P99)
	}
	empty := statsOf(nil, 3)
	if empty.Count != 0 || empty.Fail != 3 || empty.P95 != 0 {
		t.Fatalf("empty stats = %+v", empty)
	}
}

func TestApplyBudget(t *testing.T) {
	s := Summary{}
	s.Stages[StageLogin].P95 = 100 * time.Millisecond
	s.Stages[StageChar].P95 = 300 * time.Millisecond
	s.Stages[StageMap].P95 = 50 * time.Millisecond
	s.Stages[StageTotal].P95 = 30 * time.Second

	applyBudget(&s, 200*time.Millisecond)
	if len(s.OverBudget) != 1 || s.OverBudget[0] != "char" {
		t.Fatalf("over budget = %v, want [char]", s.OverBudget)
	}
	if !s.Failed() {
		t.Fatal("summary with an over-budget stage must fail")
	}

	// The total stage is never judged: it samples the whole session including
	// the hold, so it stays reported but out of the budget verdict.
	sTotal := Summary{}
	sTotal.Stages[StageLogin].P95 = 93 * time.Millisecond
	sTotal.Stages[StageChar].P95 = 22 * time.Millisecond
	sTotal.Stages[StageMap].P95 = 17 * time.Millisecond
	sTotal.Stages[StageTotal].P95 = 20115 * time.Millisecond

	applyBudget(&sTotal, 2*time.Second)
	if len(sTotal.OverBudget) != 0 {
		t.Fatalf("total judged against budget = %v, want none", sTotal.OverBudget)
	}
	if sTotal.Failed() {
		t.Fatal("summary with only total over budget must pass")
	}

	// A zero budget marks nothing.
	s2 := Summary{}
	s2.Stages[StageLogin].P95 = time.Hour
	applyBudget(&s2, 0)
	if len(s2.OverBudget) != 0 || s2.Failed() {
		t.Fatalf("zero budget = %+v, want no verdict", s2)
	}

	// Session failures fail the run on their own.
	s3 := Summary{Failures: 1}
	if !s3.Failed() {
		t.Fatal("summary with a failed session must fail")
	}
}

func TestErrorKind(t *testing.T) {
	refusal := &Refusal{Stage: StageLogin, Code: 1}
	if got := errorKind(StageLogin, refusal); got != "login refused (code 1)" {
		t.Fatalf("refusal kind = %q", got)
	}
	wrapped := errors.Join(errors.New("outer"), refusal)
	if got := errorKind(StageChar, wrapped); got != "char refused (code 1)" {
		t.Fatalf("wrapped refusal kind = %q", got)
	}
	if got := errorKind(StageMap, errors.New("dial map: boom")); !strings.Contains(got, "dial map: boom") {
		t.Fatalf("plain error kind = %q", got)
	}
}

func TestParseStopAfter(t *testing.T) {
	for in, want := range map[string]StopAfter{
		"login": StopLogin, "char": StopChar, "map": StopMap, "": StopMap, "MAP": StopMap,
	} {
		got, err := ParseStopAfter(in)
		if err != nil || got != want {
			t.Fatalf("ParseStopAfter(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	if _, err := ParseStopAfter("nope"); err == nil {
		t.Fatal("ParseStopAfter(nope) must fail")
	}
}

// fakeAccounts is the in-memory account table the login role needs, the shape
// internal/auth's own test stub uses (internal/auth/auth_test.go:19).
type fakeAccounts struct {
	mu      sync.Mutex
	byUser  map[string]persistence.Account
	touched []uint32
}

func (f *fakeAccounts) ByUserID(_ context.Context, userID string) (persistence.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	acc, ok := f.byUser[userID]
	if !ok {
		return persistence.Account{}, persistence.ErrNotFound
	}
	return acc, nil
}

func (f *fakeAccounts) TouchLogin(_ context.Context, accountID uint32, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched = append(f.touched, accountID)
	return nil
}

// startLogin starts the real login role on a random port and returns its
// address, the way internal/auth/login_test.go:19 does.
func startLogin(t *testing.T, login *auth.LoginServer) string {
	t.Helper()
	srv := &gonet.Server{
		Addr:        "127.0.0.1:0",
		Name:        "login",
		Table:       protocol.TableLogin,
		Handler:     login,
		Log:         slog.New(slog.DiscardHandler),
		IdleTimeout: 30 * time.Second,
	}
	if err := srv.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		srv.Close()
		<-done
	})
	return srv.BoundAddr()
}

// TestRunAgainstLiveLoginRole drives 20 concurrent sessions through the real
// login role in-process: zero failures, a sane p95 and the account ids the
// store minted. The char and map roles need a database and a map cache, so
// the flow stops after login; the char and map legs are proven by cmd/e2e
// against the live stack.
func TestRunAgainstLiveLoginRole(t *testing.T) {
	accs := &fakeAccounts{byUser: make(map[string]persistence.Account)}
	for i := range 20 {
		user := Options{AccountPrefix: "lg"}.accountName(i)
		accs.byUser[user] = persistence.Account{
			AccountID: uint32(2000000 + i), UserID: user, UserPass: "secret", Sex: "M",
		}
	}
	login := &auth.LoginServer{
		Auth:     auth.Authenticator{Accounts: accs},
		Sessions: session.NewMemory(),
		Log:      slog.New(slog.DiscardHandler),
	}
	addr := startLogin(t, login)

	summary := Run(Options{
		LoginAddr:     addr,
		Users:         20,
		Duration:      50 * time.Millisecond,
		AccountPrefix: "lg",
		Password:      "secret",
		StopAfter:     StopLogin,
		ReadTimeout:   5 * time.Second,
		DialTimeout:   5 * time.Second,
	})

	if summary.Failures != 0 {
		t.Fatalf("failures = %d, errors = %v", summary.Failures, summary.Errors)
	}
	if summary.Stages[StageLogin].Count != 20 {
		t.Fatalf("login samples = %d, want 20", summary.Stages[StageLogin].Count)
	}
	if summary.Stages[StageLogin].P95 <= 0 {
		t.Fatal("login p95 must be positive")
	}
	if summary.Stages[StageLogin].P95 > 2*time.Second {
		t.Fatalf("login p95 = %s, want under 2s on loopback", summary.Stages[StageLogin].P95)
	}
	accs.mu.Lock()
	touched := len(accs.touched)
	accs.mu.Unlock()
	if touched != 20 {
		t.Fatalf("TouchLogin calls = %d, want 20", touched)
	}
}

// TestRunRejectsHugeRate pins that a -rate whose keepalive interval would
// truncate to zero fails the run with a clear error instead of panicking
// inside time.NewTicker: the CLI must exit on a bad flag, not crash.
func TestRunRejectsHugeRate(t *testing.T) {
	summary := Run(Options{
		LoginAddr:     "127.0.0.1:1",
		Users:         2,
		Duration:      time.Millisecond,
		AccountPrefix: "lg",
		Password:      "secret",
		StopAfter:     StopLogin,
		Rate:          2_000_000_000,
	})
	if summary.Failures != 1 {
		t.Fatalf("failures = %d, want 1 rejected run", summary.Failures)
	}
	if len(summary.Errors) != 1 {
		t.Fatalf("errors = %v, want exactly one", summary.Errors)
	}
	for kind := range summary.Errors {
		if !strings.Contains(kind, "-rate") {
			t.Fatalf("error kind = %q, want it to name -rate", kind)
		}
	}
}

// TestRunConcurrentNoSharedState runs two Runs at once through the live login
// role: Run must stay reentrant, so neither run may trip the race detector on
// package-level state the other writes (the readTimeout global is gone).
func TestRunConcurrentNoSharedState(t *testing.T) {
	accs := &fakeAccounts{byUser: make(map[string]persistence.Account)}
	id := uint32(2000000)
	for _, prefix := range []string{"cc0", "cc1"} {
		for i := range 10 {
			user := Options{AccountPrefix: prefix}.accountName(i)
			accs.byUser[user] = persistence.Account{
				AccountID: id, UserID: user, UserPass: "secret", Sex: "M",
			}
			id++
		}
	}
	login := &auth.LoginServer{
		Auth:     auth.Authenticator{Accounts: accs},
		Sessions: session.NewMemory(),
		Log:      slog.New(slog.DiscardHandler),
	}
	addr := startLogin(t, login)

	summaries := make([]Summary, 2)
	var wg sync.WaitGroup
	for n := range 2 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			summaries[n] = Run(Options{
				LoginAddr:     addr,
				Users:         10,
				Duration:      50 * time.Millisecond,
				AccountPrefix: fmt.Sprintf("cc%d", n),
				Password:      "secret",
				StopAfter:     StopLogin,
				ReadTimeout:   time.Duration(n+1) * time.Second,
				DialTimeout:   5 * time.Second,
			})
		}(n)
	}
	wg.Wait()

	for n, summary := range summaries {
		if summary.Failures != 0 {
			t.Fatalf("run %d: failures = %d, errors = %v", n, summary.Failures, summary.Errors)
		}
		if summary.Stages[StageLogin].Count != 10 {
			t.Fatalf("run %d: login samples = %d, want 10", n, summary.Stages[StageLogin].Count)
		}
	}
}
