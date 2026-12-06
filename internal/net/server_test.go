package net

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

// echoHandler answers every frame with the same bytes, on the map table.
type echoHandler struct {
	handled chan protocol.Frame
	closed  chan struct{}
}

func newEcho() *echoHandler {
	return &echoHandler{handled: make(chan protocol.Frame, 16), closed: make(chan struct{}, 16)}
}

func (h *echoHandler) Handle(s *Session, f protocol.Frame) error {
	h.handled <- f
	return s.Send(append([]byte{0x87, 0x00}, f.Body...))
}

func (h *echoHandler) Closed(*Session) { h.closed <- struct{}{} }

func startServer(t *testing.T, h Handler, table protocol.Table) *Server {
	t.Helper()
	srv := &Server{
		Addr:        "127.0.0.1:0",
		Name:        "test",
		Table:       table,
		Handler:     h,
		Log:         slog.New(slog.DiscardHandler),
		IdleTimeout: 5 * time.Second,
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
	return srv
}

func dial(t *testing.T, srv *Server) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", srv.BoundAddr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestServerFramesSplitAndCoalescedPackets(t *testing.T) {
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	conn := dial(t, srv)

	// CZ_TICK_SEND is 6 bytes; send two in one write, then one split in halves.
	one := []byte{0x63, 0x03, 1, 2, 3, 4}
	if _, err := conn.Write(append(append([]byte{}, one...), one...)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	for range 2 {
		select {
		case <-h.handled:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for the first two frames")
		}
	}

	three := []byte{0x63, 0x03, 5, 6, 7, 8}
	if _, err := conn.Write(three[:3]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // no frame may arrive yet
	if _, err := conn.Write(three[3:]); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-h.handled:
		if f.Opcode != protocol.HeaderCZTickSend {
			t.Fatalf("opcode = 0x%04X", f.Opcode)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the split frame")
	}
}

func TestServerClosesOnUnknownOpcode(t *testing.T) {
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	conn := dial(t, srv)

	if _, err := conn.Write([]byte{0xFF, 0xFF, 0, 0}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not close the session on an unknown opcode")
	}
}

func TestServerWritesReply(t *testing.T) {
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	conn := dial(t, srv)

	if _, err := conn.Write([]byte{0x63, 0x03, 0, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 6)
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("ReadFull: %v", err)
	}
	if buf[0] != 0x87 || buf[1] != 0x00 {
		t.Fatalf("reply opcode = 0x%02X%02X, want 0x0087", buf[1], buf[0])
	}
}

func TestSessionSendDropsSlowClient(t *testing.T) {
	sess := &Session{Out: make(chan []byte, 1), done: make(chan struct{}), Conn: nil}
	if err := sess.Send([]byte{1}); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	// The queue is full and Close touches Conn, so give it a stub that cannot
	// panic on a nil interface.
	sess.Conn = nopConn{}
	if err := sess.Send([]byte{2}); err == nil {
		t.Fatal("Send: want an error once the queue is full")
	}
	select {
	case <-sess.Done():
	default:
		t.Fatal("a dropped client must be closed")
	}
}

type nopConn struct{ net.Conn }

func (nopConn) Close() error { return nil }

func TestIsCleanClose(t *testing.T) {
	if !isCleanClose(io.EOF) {
		t.Fatal("io.EOF must count as a clean close")
	}
	if !isCleanClose(net.ErrClosed) {
		t.Fatal("net.ErrClosed must count as a clean close")
	}
	if isCleanClose(errors.New("boom")) {
		t.Fatal("an arbitrary error must not count as a clean close")
	}
}
