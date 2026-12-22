// Package net owns the game client TCP endpoints: gnet event loops, framing
// over the protocol codec, and graceful shutdown.
//
// Concurrency: gnet runs one event loop per core (Multicore, the default), and
// every callback for a connection runs on the loop that owns it — never two at
// once for the same session, and always the same goroutine for that session's
// lifetime. Different connections run on different loops concurrently, which
// matches what the stdlib goroutine-per-connection server gave the roles: the
// auth and char handlers keep per-connection state in Session.State and see
// only their own session, and the world role marshals shared state onto its
// shard goroutine. Session.Send is the one method callable from any goroutine
// (the shard answers from its own loop); it hands the packet to the session's
// bounded queue and wakes the owning loop to flush it, so the write itself
// stays on one goroutine and per-connection order is preserved.
package net

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"

	gnet "github.com/panjf2000/gnet/v2"
	"go.opentelemetry.io/otel/codes"

	"github.com/bouroo/goAthena/internal/protocol"
)

// Handler serves one decoded frame. Returning an error closes the connection.
// Implementations are called from the connection's own event loop, never
// concurrently for the same session.
type Handler interface {
	// Handle processes one client frame. ctx carries the frame's span, so a
	// handler's own child spans link to goathena.frame.
	Handle(ctx context.Context, sess *Session, frame protocol.Frame) error
	// Closed runs once after the session ends.
	Closed(*Session)
}

// Session is one client connection.
type Session struct {
	// Remote is the client's address, resolving IPv6 forms.
	Remote net.Addr

	// Out queues a packet for the write path. It never blocks: a client that
	// cannot keep up is dropped rather than allowed to stall its server.
	Out chan []byte

	// State is per-connection application state, owned by the handler.
	State any

	conn      gnet.Conn
	dec       protocol.Decoder
	pending   []byte
	closeOnce sync.Once
	done      chan struct{}

	// Flood control, owned by the connection's event loop: tokens is the
	// bucket balance and refillAt the next refill deadline.
	tokens   int
	refillAt time.Time
}

// Send queues a packet, dropping the connection when the client is too slow.
// Safe from any goroutine: the queue is the only shared state, the write itself
// happens on the session's event loop.
func (s *Session) Send(packet []byte) error {
	select {
	case s.Out <- packet:
	case <-s.done:
		return errors.New("net: session closed")
	default:
		// Full queue: drop the client instead of blocking the caller (the
		// world shard must never stall on a slow socket).
		s.Close()
		return errors.New("net: client write queue full")
	}
	if s.conn != nil {
		// Ask the owning loop to flush. Not concurrency-safe elsewhere is
		// fine: Wake is documented as safe from any goroutine, and the flush
		// still runs on that loop.
		_ = s.conn.Wake(nil)
	}
	return nil
}

// Close shuts the connection down once. Packets already queued are flushed by
// gnet before the socket closes.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
		if s.conn != nil {
			_ = s.conn.Close()
		}
	})
}

// Done reports when the session is closed.
func (s *Session) Done() <-chan struct{} { return s.done }

// Server accepts client connections on one address and drives them with a
// Handler. One Server is one gnet engine, i.e. one role listener.
type Server struct {
	// Addr is the address to bind, e.g. ":6900".
	Addr    string
	Name    string
	Table   protocol.Table
	Handler Handler
	Log     *slog.Logger

	// IdleTimeout bounds an idle session. gnet has no per-connection read
	// deadline (Conn.SetReadDeadline returns ErrUnsupportedOp), so it is
	// enforced by a reaper that closes quiet sessions.
	IdleTimeout time.Duration

	// WriteQueue is the per-session outbound buffer depth.
	WriteQueue int

	// FrameRate is the sustained inbound frames per second one connection may
	// send, refilled into a per-connection token bucket. <= 0 disables the
	// flood limit.
	FrameRate int
	// FrameBurst is the bucket capacity, i.e. how many frames a connection may
	// send at once. <= 0 means twice FrameRate.
	FrameBurst int
	// MaxPendingBytes bounds the bytes received but not yet forming a complete
	// frame, per connection. <= 0 disables the cap.
	MaxPendingBytes int

	probe     net.Listener
	addr      string
	closing   atomic.Bool
	booted    chan struct{}
	bootOnce  sync.Once
	closed    chan struct{}
	serveDone chan struct{}
	serveOnce sync.Once
	// evMu guards ev: Serve installs it, Close may run before, during or after.
	evMu sync.Mutex
	ev   *events
	once sync.Once
}

// Bind reserves the address so a bind failure surfaces before serving, and
// records the real one for BoundAddr when the config asked for :0. gnet builds
// its own socket from the address string, so the probe listener is closed again
// in Serve.
func (s *Server) Bind() error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return fmt.Errorf("net: listen %s: %w", s.Addr, err)
	}
	s.probe = ln
	s.addr = ln.Addr().String()
	s.booted = make(chan struct{})
	s.closed = make(chan struct{})
	s.serveDone = make(chan struct{})
	return nil
}

// probeFailure reports and clears a probe listener that never became a server:
// gnet has to own the socket, so a probe that fails here would leave the port
// bound for the process lifetime.
func (s *Server) probeFailure() error {
	if s.probe == nil {
		return nil
	}
	err := s.probe.Close()
	s.probe = nil
	s.markBooted()
	if err != nil {
		return fmt.Errorf("net: release probe listener: %w", err)
	}
	return nil
}

// BoundAddr returns the bound address (useful when the config asked for :0).
//
// gnet cannot adopt a socket it did not create, so Bind's probe listener is
// closed when Serve starts and gnet binds the same port itself. Until the engine
// boots (OnBoot) nothing is listening on that port, which makes "dial the bound
// address right after starting Serve" racy. This waits up to a second for the
// engine to come up, so that pattern is reliable, and returns the address
// anyway when the server is closed, the boot failed, or Serve was never called.
func (s *Server) BoundAddr() string {
	if s.booted != nil {
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-s.booted:
		case <-s.closed:
		case <-timer.C:
		}
	}
	return s.addr
}

// Serve runs the engine until ctx is cancelled or the engine stops.
func (s *Server) Serve(ctx context.Context) error {
	defer s.markServed()
	if s.probe == nil {
		if err := s.Bind(); err != nil {
			return err
		}
	}
	if s.closing.Load() {
		// Close ran before Serve: do not start an engine nobody will stop.
		_ = s.probeFailure()
		return nil
	}
	addr := s.addr
	if s.WriteQueue <= 0 {
		s.WriteQueue = 64
	}
	ev := newEvents(s, s.booted)
	s.evMu.Lock()
	s.ev = ev
	s.evMu.Unlock()
	if s.closing.Load() {
		// Close raced past the check above; stop before Rotate blocks.
		ev.stop()
		return nil
	}
	// Free the port for gnet, which cannot adopt an existing listener.
	if err := s.probe.Close(); err != nil {
		return fmt.Errorf("net: release probe listener: %w", err)
	}
	s.probe = nil

	go func() {
		select {
		case <-ctx.Done():
			s.Close()
		case <-ev.stopped:
		}
	}()

	err := gnet.Rotate(ev, []string{"tcp://" + gnetAddr(addr)}, s.options()...)
	// A failed boot never signals readiness; release any BoundAddr waiter.
	s.markBooted()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// options are the gnet settings a game listener needs.
func (s *Server) options() []gnet.Option {
	return []gnet.Option{
		// One loop per core. A single loop would put every role's traffic on
		// one core, and the handlers are already serialized per connection.
		gnet.WithMulticore(true),
		gnet.WithReuseAddr(true),
		gnet.WithTCPNoDelay(gnet.TCPNoDelay),
		gnet.WithLogger(gnetLogger{s.log()}),
	}
}

// Close stops the engine and waits for it: gnet closes every connection and
// runs its OnClose before Stop returns, so handlers finish their disconnect
// work (the world role saves the character there). Close is sticky: a Close
// that arrives before or during Serve prevents the engine from running at all.
func (s *Server) Close() {
	s.closing.Store(true)
	s.once.Do(func() {
		if s.closed != nil {
			close(s.closed)
		}
		s.evMu.Lock()
		ev := s.ev
		s.evMu.Unlock()
		if ev != nil {
			ev.stop()
		}
	})
	// When the engine was still booting, Stop had nothing to stop: wait for
	// Serve to unwind, which is what actually releases the port.
	if s.serveDone != nil {
		if s.engineBooted() {
			return
		}
		select {
		case <-s.serveDone:
		case <-time.After(5 * time.Second):
			s.log().Warn("engine did not stop in 5s", "server", s.Name)
		}
	}
}

// engineBooted reports whether the engine got far enough to be stoppable.
func (s *Server) engineBooted() bool {
	s.evMu.Lock()
	ev := s.ev
	s.evMu.Unlock()
	return ev != nil && ev.bootedEngine()
}

// gnetAddr turns the bound address into the string gnet binds.
//
// The wildcard case matters: gnet resolves an explicit "[::]" to its "tcp6"
// socket and sets IPV6_V6ONLY on it (pkg/socket.GetTCPSockAddr), so passing the
// resolved address would refuse every IPv4 client. The bare ":port" form
// resolves to a nil IP and stays dual-stack, which is what
// net.Listen("tcp", ":port") gave the roles before the gnet move.
func gnetAddr(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "::" || host == "0.0.0.0" {
		return ":" + port
	}
	return net.JoinHostPort(host, port)
}

// markServed records that Serve has returned, releasing Close.
func (s *Server) markServed() {
	if s.serveDone == nil {
		return
	}
	s.serveOnce.Do(func() { close(s.serveDone) })
}

// markBooted releases BoundAddr waiters once, whether the engine came up or
// failed to.
func (s *Server) markBooted() {
	if s.booted == nil {
		return
	}
	s.bootOnce.Do(func() { close(s.booted) })
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// drain decodes every whole frame in buf and returns what is left over and
// whether at least one complete frame was decoded. It is the only decode path
// in the package.
func (s *Server) drain(sess *Session, buf []byte, log *slog.Logger) ([]byte, bool, error) {
	decoded := false
	for {
		frame, rest, err := sess.dec.ReadFrame(buf)
		if errors.Is(err, protocol.ErrShortFrame) {
			return buf, decoded, nil
		}
		if err != nil {
			return nil, decoded, err
		}
		if len(rest) == len(buf) {
			return buf, decoded, nil // nothing consumed
		}
		decoded = true
		// The bucket is checked per whole frame, which also bounds how many
		// frames one inbound event may process: a burst of frames sitting in a
		// single read drains the bucket and closes the connection mid-loop.
		if !sess.takeToken(s.FrameRate, s.FrameBurst) {
			log.Warn("frame rate exceeded", "remote", sess.Remote.String())
			return nil, decoded, errFlood
		}
		buf = rest
		if err := s.serveFrame(sess, frame); err != nil {
			log.Debug("frame rejected", "opcode", fmt.Sprintf("0x%04X", frame.Opcode), "err", err)
			return nil, decoded, err
		}
		if len(buf) == 0 {
			return buf, decoded, nil
		}
	}
}

// serveFrame is the one choke point every role's frames pass through: it opens
// the goathena.frame span, hands the frame's context to the handler, and closes
// the span and the frame metrics when the handler returns. A handler error
// becomes the span status.
func (s *Server) serveFrame(sess *Session, frame protocol.Frame) error {
	ctx, span := s.traceFrame(sess, frame)
	start := time.Now()
	err := s.Handler.Handle(ctx, sess, frame)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
	s.recordFrame(frame, err, start)
	return err
}

// isCleanClose reports whether err is an ordinary disconnect rather than a
// protocol violation, so the log stays quiet for clients that just leave.
func isCleanClose(err error) bool {
	return errors.Is(err, net.ErrClosed) || errors.Is(err, context.Canceled) || errors.Is(err, io.EOF)
}

// errFlood marks a connection closed by the per-connection token bucket.
var errFlood = errors.New("net: frame rate exceeded")

// takeToken consumes one frame credit, refilling the bucket from the wall
// clock first. It runs on the connection's event loop, so the balance needs no
// lock. An empty bucket reports false and the caller closes the connection.
func (s *Session) takeToken(rate, burst int) bool {
	if rate <= 0 {
		return true
	}
	if burst <= 0 {
		burst = 2 * rate
	}
	now := time.Now()
	if s.refillAt.IsZero() {
		s.refillAt = now
		s.tokens = burst
	}
	if elapsed := now.Sub(s.refillAt); elapsed >= time.Second {
		// Whole seconds only: a fractional credit would let a sub-second
		// dribble outrun the sustained rate. The remainder stays banked so the
		// average rate holds.
		whole := int(elapsed / time.Second)
		if s.tokens >= burst || whole > (burst-s.tokens)/rate {
			s.tokens = burst
		} else {
			s.tokens += whole * rate
		}
		s.refillAt = s.refillAt.Add(time.Duration(whole) * time.Second)
	}
	if s.tokens <= 0 {
		return false
	}
	s.tokens--
	return true
}

// gnetLogger routes gnet's own messages into the server log instead of letting
// it install a second, zap-backed logger.
type gnetLogger struct{ l *slog.Logger }

func (g gnetLogger) Debugf(format string, args ...any) { g.l.Debug(fmt.Sprintf(format, args...)) }
func (g gnetLogger) Infof(format string, args ...any)  { g.l.Info(fmt.Sprintf(format, args...)) }
func (g gnetLogger) Warnf(format string, args ...any)  { g.l.Warn(fmt.Sprintf(format, args...)) }
func (g gnetLogger) Errorf(format string, args ...any) { g.l.Error(fmt.Sprintf(format, args...)) }
func (g gnetLogger) Fatalf(format string, args ...any) { g.l.Error(fmt.Sprintf(format, args...)) }
