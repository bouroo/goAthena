package net

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

// echoHandler answers every frame with the same bytes, on the map table. The
// channels are optional so the same type serves both the scripted tests and the
// throughput one.
type echoHandler struct {
	handled chan protocol.Frame
	closed  chan struct{}
}

func newEcho() *echoHandler {
	return &echoHandler{handled: make(chan protocol.Frame, 16), closed: make(chan struct{}, 16)}
}

func (h *echoHandler) Handle(_ context.Context, s *Session, f protocol.Frame) error {
	if h.handled != nil {
		h.handled <- f
	}
	return s.Send(append([]byte{0x87, 0x00}, f.Body...))
}

func (h *echoHandler) Closed(*Session) {
	if h.closed != nil {
		h.closed <- struct{}{}
	}
}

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
	// No gnet connection: a session with a full queue and no socket is exactly
	// the state Send has to handle when the shard pushes to a dead client.
	sess := &Session{Out: make(chan []byte, 1), done: make(chan struct{})}
	if err := sess.Send([]byte{1}); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if err := sess.Send([]byte{2}); err == nil {
		t.Fatal("Send: want an error once the queue is full")
	}
	select {
	case <-sess.Done():
	default:
		t.Fatal("a dropped client must be closed")
	}
}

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

// TestServerManyConnectionsInterleave is the check the stdlib server did not
// need: under Multicore, gnet pins each connection to one event loop and runs
// several loops at once, so N clients pushing frames concurrently must each get
// their own replies, in their own order, with no cross-connection bleed. Run
// with -race, this is the proof that per-connection state survives multicore.
func TestServerManyConnectionsInterleave(t *testing.T) {
	// A dedicated handler: echoHandler reports through a small channel that
	// this test would have to drain, and a blocked Handle now stalls the event
	// loop it runs on, not just one connection.
	srv := startServer(t, &echoHandler{}, protocol.TableMap)

	const clients = 16
	const frames = 40

	var wg sync.WaitGroup
	errs := make(chan error, clients)
	for i := range clients {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			conn, err := net.Dial("tcp", srv.BoundAddr())
			if err != nil {
				errs <- fmt.Errorf("client %d dial: %w", id, err)
				return
			}
			defer func() { _ = conn.Close() }()

			// Each frame carries the client id and its sequence number; the
			// echo server returns the body, so a reply that belongs to another
			// connection or arrives out of order is visible.
			go func() {
				for seq := range frames {
					pkt := []byte{0x63, 0x03, byte(id), byte(seq), 0, 0}
					if _, err := conn.Write(pkt); err != nil {
						return
					}
				}
			}()

			reply := make([]byte, 6)
			for seq := range frames {
				if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
					errs <- err
					return
				}
				if _, err := io.ReadFull(conn, reply); err != nil {
					errs <- fmt.Errorf("client %d seq %d: %w", id, seq, err)
					return
				}
				if reply[2] != byte(id) || reply[3] != byte(seq) {
					errs <- fmt.Errorf("client %d seq %d: got client %d seq %d",
						id, seq, reply[2], reply[3])
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

// TestServerReleasesPortOnClose proves the Bind probe listener does not squat
// the port: Serve hands it to gnet, and Close frees it again so the address can
// be rebound.
func TestServerReleasesPortOnClose(t *testing.T) {
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	addr := srv.BoundAddr()
	srv.Close()

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("the port stayed bound after Close: %v", err)
	}
	_ = ln.Close()
}

// TestGnetAddrKeepsTheWildcardDualStack pins the address handed to gnet. The
// resolved form "[::]:5121" makes gnet bind its tcp6 socket with IPV6_V6ONLY
// (pkg/socket.GetTCPSockAddr), which refuses every IPv4 client — the container
// listens on ":5121", so without this every role would be unreachable. A
// concrete host is passed through unchanged.
func TestGnetAddrKeepsTheWildcardDualStack(t *testing.T) {
	cases := map[string]string{
		"[::]:5121":        ":5121",
		"0.0.0.0:6900":     ":6900",
		"[::]:0":           ":0",
		"127.0.0.1:6121":   "127.0.0.1:6121",
		"[::1]:6121":       "[::1]:6121",
		"192.168.1.5:6900": "192.168.1.5:6900",
	}
	for in, want := range cases {
		if got := gnetAddr(in); got != want {
			t.Fatalf("gnetAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestServerWildcardAcceptsIPv4 is the end-to-end form of that rule: a server on
// ":0" must answer a client that dials 127.0.0.1.
func TestServerWildcardAcceptsIPv4(t *testing.T) {
	h := newEcho()
	srv := startServer(t, h, protocol.TableMap)
	if _, _, err := net.SplitHostPort(srv.BoundAddr()); err != nil {
		t.Fatalf("bound address %q is not host:port: %v", srv.BoundAddr(), err)
	}
	conn := dial(t, srv)
	if _, err := conn.Write([]byte{0x63, 0x03, 9, 9, 0, 0}); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 6)
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, reply); err != nil {
		t.Fatalf("an IPv4 client on a wildcard listener got no reply: %v", err)
	}
	if reply[2] != 9 || reply[3] != 9 {
		t.Fatalf("echo mismatch: %v", reply)
	}
}
