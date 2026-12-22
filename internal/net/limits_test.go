package net

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

// startLimitedServer is startServer plus a tune hook for the connection
// limits these tests pin.
func startLimitedServer(t *testing.T, h Handler, table protocol.Table, tune func(*Server)) *Server {
	t.Helper()
	srv := &Server{
		Addr:        "127.0.0.1:0",
		Name:        "test",
		Table:       table,
		Handler:     h,
		Log:         slog.New(slog.DiscardHandler),
		IdleTimeout: 5 * time.Second,
	}
	tune(srv)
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
	return srv
}

// TestServerClosesOnFrameFlood pins the token bucket: a client that outpaces
// the sustained rate plus burst is disconnected instead of being allowed to
// queue unbounded work on the event loop.
func TestServerClosesOnFrameFlood(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.FrameRate = 5
		s.FrameBurst = 5
	})
	conn := dial(t, srv)

	// 200 whole CZ_TICK_SEND frames, far beyond the burst of 5; the loop
	// answers as fast as it can, so the bucket empties and the connection
	// drops.
	flood := make([]byte, 6*200)
	for i := range 200 {
		flood[i*6+0] = 0x63 // CZ_TICK_SEND = 0x0363 little-endian
		flood[i*6+1] = 0x03
	}
	for range 200 {
		if _, err := conn.Write(flood); err != nil {
			break // the server closed us: that is the outcome under test
		}
	}
	select {
	case <-h.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the server did not close the flooding session")
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// Drain: the close ends whatever is still in flight, as EOF or a reset
	// when the server closes over unread inbound data.
	_, _ = io.ReadAll(conn)
}

// TestServerAcceptsFramesWithinTheBurst guards the bucket against an
// off-by-one: exactly FrameBurst frames arriving at once must all be served,
// with no disconnect.
func TestServerAcceptsFramesWithinTheBurst(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.FrameRate = 5
		s.FrameBurst = 10
	})
	conn := dial(t, srv)

	flood := make([]byte, 6*10)
	for i := range 10 {
		flood[i*6+0] = 0x63
		flood[i*6+1] = 0x03
	}
	if _, err := conn.Write(flood); err != nil {
		t.Fatalf("Write: %v", err)
	}
	for range 10 {
		select {
		case <-h.handled:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for a burst frame")
		}
	}
	// Wait past two refill windows: an off-by-one bucket would have closed
	// the connection by now; a live one still answers a frame.
	time.Sleep(1200 * time.Millisecond)
	if _, err := conn.Write(flood[:6]); err != nil {
		t.Fatalf("the burst client was disconnected: %v", err)
	}
	buf := make([]byte, 6)
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("the burst client was disconnected: %v", err)
	}
}

// TestServerClosesOnOversizedPending pins the partial-frame cap: a client
// that sends a length prefix and never the body must not grow the pending
// buffer past MaxPendingBytes.
func TestServerClosesOnOversizedPending(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.MaxPendingBytes = 32772 // the config floor (32768) plus slack
		s.FrameRate = 0           // isolate the cap from the bucket
	})
	conn := dial(t, srv)

	// A variable-length opcode (0x0069) declares 0x8000 = 32768 bytes total,
	// exactly the legal ceiling (protocol.MaxFrameSize), so the frame itself
	// is legal; what breaks the cap is the missing body: the client dribbles
	// 64 KiB that never completes the frame, so the undecoded remainder grows
	// past MaxPendingBytes and the connection drops.
	head := []byte{0x69, 0x00, 0x00, 0x80}
	if _, err := conn.Write(head); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1024)
	for range 64 { // 64 KiB, twice the cap
		if _, err := conn.Write(chunk); err != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-h.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the server did not close the oversized-pending session")
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(conn)
}

// TestServerReapsPartialFrameClient pins the idle rule: raw inbound bytes no
// longer refresh the idle stamp, so a client dribbling one byte and never
// completing a frame is reaped by IdleTimeout.
func TestServerReapsPartialFrameClient(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.IdleTimeout = 500 * time.Millisecond
		s.FrameRate = 0 // only the reaper may close this session
	})
	conn := dial(t, srv)

	// One byte, then silence: the frame never completes, so the stamp stays at
	// the open time and the reaper must collect the session.
	if _, err := conn.Write([]byte{0x63}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the reaper did not close the partial-frame session")
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(conn)
}

// TestServerAcceptsPipelinedFramesAboveThePendingCap pins the undecoded-remainder rule:
// a client that pipelines whole legal frames in ONE write whose total exceeds
// MaxPendingBytes must NOT be disconnected, because the cap only counts bytes not yet
// forming a complete frame - everything drain decoded is gone from the buffer.
func TestServerAcceptsPipelinedFramesAboveThePendingCap(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.MaxPendingBytes = 32772
		s.FrameRate = 0 // isolate the cap from the bucket
	})
	conn := dial(t, srv)

	// Two complete CZ_GLOBAL_MESSAGE (0x00F3) frames, each declaring the biggest
	// legal total wire length (0x8000 = 32768, header included) with a full body:
	// 65536 bytes in one write, twice the pending cap. Under the undecoded-remainder
	// rule both frames decode and the buffer drains to empty, so the connection
	// stays up.
	const body = protocol.MaxFrameSize - 4
	blob := make([]byte, 0, 2*protocol.MaxFrameSize)
	for range 2 {
		frame := make([]byte, protocol.MaxFrameSize)
		frame[0] = 0xF3 // CZ_GLOBAL_MESSAGE, variable-length on the map table
		frame[1] = 0x00
		frame[2] = 0x00 // declared total, little-endian
		frame[3] = 0x80 // 0x8000 = 32768
		for i := range body {
			frame[4+i] = byte(i)
		}
		blob = append(blob, frame...)
	}
	if _, err := conn.Write(blob); err != nil {
		t.Fatalf("Write: %v", err)
	}
	for range 2 {
		select {
		case f := <-h.handled:
			if f.Opcode != 0x00F3 || len(f.Body) != body {
				t.Fatalf("pipelined frame = opcode 0x%04X, body %d bytes", f.Opcode, len(f.Body))
			}
		case <-h.closed:
			t.Fatal("the server disconnected a pipelined client that sent only complete frames")
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for a pipelined frame")
		}
	}
	// The connection must still be live after the cap-exceeding write.
	if _, err := conn.Write([]byte{0x63, 0x03, 9, 9, 9, 9}); err != nil {
		t.Fatalf("the pipelined client was disconnected: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("the pipelined client was disconnected: %v", err)
	}
}

// TestServerClosesWhenUndecodedRemainderExceedsTheCap pins the other half of the
// rule: the cap applies to the UNDECODED remainder drain hands back, so a client
// whose declared length body never arrives is disconnected even though no single
// write exceeds MaxPendingBytes.
func TestServerClosesWhenUndecodedRemainderExceedsTheCap(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.MaxPendingBytes = 32772
		s.FrameRate = 0 // isolate the cap from the bucket
	})
	conn := dial(t, srv)

	// Declare a legal maximum-size frame (0x8000 = 32768 bytes total, so a
	// 32764-byte body) and then dribble 64 KiB of body: the declared frame
	// completes midway and the leftover bytes form no frame at all, so the
	// undecoded remainder grows past the cap. Each chunk stays far below it,
	// so only that remainder can trip the close.
	head := []byte{0xF3, 0x00, 0x00, 0x80}
	if _, err := conn.Write(head); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // let the head decode to a short frame
	chunk := make([]byte, 1024)
	for range 64 { // 64 KiB: the declared body finishes, then 32 KiB decode to nothing
		if _, err := conn.Write(chunk); err != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-h.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("the server did not close the client whose undecoded remainder exceeded the cap")
	}
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(conn)
}

// TestTokenBucketRefillsAtConfiguredRate guards the refill math: after draining
// a burst of 5, waiting one full second at FrameRate 5 must restore 5 tokens,
// not 1.
func TestTokenBucketRefillsAtConfiguredRate(t *testing.T) {
	sess := &Session{}
	for range 5 {
		if !sess.takeToken(5, 5) {
			t.Fatal("initial burst exhausted early")
		}
	}
	if sess.takeToken(5, 5) {
		t.Fatal("bucket allowed a frame past the burst before refill")
	}
	sess.refillAt = sess.refillAt.Add(-time.Second)
	for i := range 5 {
		if !sess.takeToken(5, 5) {
			t.Fatalf("refilled bucket denied frame %d of 5", i+1)
		}
	}
	if sess.takeToken(5, 5) {
		t.Fatal("refilled bucket exceeded FrameRate")
	}
}

// TestServerReapsPeriodicPartialByteDribble verifies that sending incomplete
// bytes faster than IdleTimeout never refreshes the idle stamp.
func TestServerReapsPeriodicPartialByteDribble(t *testing.T) {
	h := newEcho()
	srv := startLimitedServer(t, h, protocol.TableMap, func(s *Server) {
		s.IdleTimeout = 500 * time.Millisecond
		s.FrameRate = 0
	})
	conn := dial(t, srv)

	done := make(chan struct{})
	go func() {
		defer close(done)
		// Send a variable-length header 0x00F3 declaring 32768 bytes, then 1
		// byte every 100ms so no frame ever completes while traffic keeps arriving.
		_, _ = conn.Write([]byte{0xF3, 0x00, 0x00, 0x80})
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-h.closed:
				return
			case <-ticker.C:
				if _, err := conn.Write([]byte{0x01}); err != nil {
					return
				}
			}
		}
	}()
	select {
	case <-h.closed:
	case <-time.After(3 * time.Second):
		t.Fatal("the reaper did not close the periodically dribbling partial-frame session")
	}
	<-done
}
