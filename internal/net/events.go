package net

import (
	"context"
	"sync"
	"time"

	gnet "github.com/panjf2000/gnet/v2"

	"github.com/bouroo/goAthena/internal/protocol"
)

// events is the gnet EventHandler for one role listener. gnet calls these from
// the event loop that owns the connection, so the per-connection state they
// touch needs no lock; Session.Send is the only cross-goroutine entry.
type events struct {
	server *Server

	// mu guards eng and closed: OnBoot runs on the engine goroutine that
	// Rotate owns, Close on the caller's, and Close can arrive before OnBoot.
	mu     sync.Mutex
	eng    gnet.Engine
	closed bool

	// idle holds the last-activity time of every live session, so the reaper
	// can close the quiet ones: gnet has no per-connection read deadline.
	idle sync.Map // *Session -> int64 (unix nanos)

	booted chan struct{}

	stopOnce sync.Once
	stopped  chan struct{}
}

func newEvents(s *Server, booted chan struct{}) *events {
	return &events{server: s, booted: booted, stopped: make(chan struct{})}
}

// OnBoot keeps the engine handle so Close can stop it, and refuses to boot if
// Close already ran — otherwise a server closed during startup would run its
// event loops forever. gnet exposes no bound address of its own, which is why
// BoundAddr comes from Bind's probe listener.
func (e *events) OnBoot(eng gnet.Engine) gnet.Action {
	e.mu.Lock()
	e.eng = eng
	closed := e.closed
	e.mu.Unlock()
	if closed {
		return gnet.Shutdown
	}
	e.server.markBooted()
	go e.reap()
	return gnet.None
}

func (*events) OnShutdown(gnet.Engine) {}

// OnOpen builds the Session the roles see: same fields as the stdlib server,
// with the gnet connection attached for writes.
func (e *events) OnOpen(c gnet.Conn) ([]byte, gnet.Action) {
	sess := &Session{
		Remote: c.RemoteAddr(),
		Out:    make(chan []byte, e.server.WriteQueue),
		done:   make(chan struct{}),
		conn:   c,
		dec:    protocol.DecoderFor(e.server.Table),
	}
	c.SetContext(sess)
	e.idle.Store(sess, time.Now().UnixNano())
	e.server.recordConnection(1)
	e.server.log().Debug("session opened", "remote", sess.Remote.String())
	return nil, gnet.None
}

// OnClose ends the session once and tells the handler, as the stdlib loop did
// in its deferred cleanup.
func (e *events) OnClose(c gnet.Conn, err error) gnet.Action {
	sess, ok := c.Context().(*Session)
	if !ok {
		return gnet.None
	}
	e.idle.Delete(sess)
	sess.Close()
	e.server.recordConnection(-1)
	e.server.Handler.Closed(sess)
	if err != nil && !isCleanClose(err) {
		e.server.log().Debug("session ended", "remote", sess.Remote.String(), "err", err)
	}
	return gnet.None
}

// bootedEngine reports whether OnBoot has handed over a live engine.
func (e *events) bootedEngine() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.eng.Validate() == nil
}

// OnTick is required by the interface; the idle reaper is its own goroutine,
// so nothing here needs a timer per loop.
func (*events) OnTick() (time.Duration, gnet.Action) { return time.Hour, gnet.None }

// OnTraffic decodes what arrived and flushes the out queue. It also runs when
// Session.Send calls Wake, which is how a packet queued by another goroutine
// (the world shard) reaches the wire from the owning loop.
func (e *events) OnTraffic(c gnet.Conn) gnet.Action {
	sess, ok := c.Context().(*Session)
	if !ok {
		return gnet.Close
	}

	if c.InboundBuffered() > 0 && e.read(c, sess) != gnet.None {
		// A refused frame still has to reach the client: the handler queued
		// its answer through Send, so flush before closing.
		_ = e.flush(c, sess)
		return gnet.Close
	}
	if err := e.flush(c, sess); err != nil {
		return gnet.Close
	}
	select {
	case <-sess.done:
		return gnet.Close
	default:
		return gnet.None
	}
}

// read appends the inbound bytes to the connection's partial-frame buffer and
// runs the shared drain over it. Next's slice is only valid until the next read
// call, so the bytes are copied out here.
func (e *events) read(c gnet.Conn, sess *Session) gnet.Action {
	chunk, err := c.Next(c.InboundBuffered())
	if err != nil {
		return gnet.Close
	}
	pending := append(sess.pending, chunk...)
	// The cap applies to bytes not yet forming a complete frame, so legal
	// pipelined frames in the pre-drain buffer must not count against it: the
	// pre-drain bound is only the cap plus the largest legal frame, so a
	// client cannot grow the process buffer without limit while one read
	// event can still carry the cap plus a full frame.
	if limit := e.server.MaxPendingBytes; limit > 0 && len(pending) > limit+protocol.MaxFrameSize {
		e.server.log().Warn("pending buffer overflow", "remote", sess.Remote.String())
		return gnet.Close
	}
	rest, decoded, derr := e.server.drain(sess, pending, e.server.log())
	if derr != nil {
		return gnet.Close
	}
	// Bound the undecoded remainder drain hands back: bytes still waiting to
	// form a frame, never bytes of frames already decoded in this event.
	if limit := e.server.MaxPendingBytes; limit > 0 && len(rest) > limit {
		e.server.log().Warn("pending buffer overflow", "remote", sess.Remote.String())
		return gnet.Close
	}
	if len(rest) == 0 {
		sess.pending = nil
	} else {
		sess.pending = rest
	}
	// The idle stamp moves only on a decoded frame, not on raw bytes: a client
	// dribbling one byte at a time never completes a frame and must still be
	// reaped by IdleTimeout.
	if decoded {
		e.idle.Store(sess, time.Now().UnixNano())
	}
	return gnet.None
}

// flush writes every queued packet from the owning loop, in queue order, so a
// session's bytes leave in the order its handler produced them.
func (e *events) flush(c gnet.Conn, sess *Session) error {
	for {
		select {
		case pkt := <-sess.Out:
			if _, err := c.Write(pkt); err != nil {
				return err
			}
		default:
			return nil
		}
	}
}

// reap closes sessions that went quiet for longer than IdleTimeout. gnet
// cannot set a read deadline (Conn.SetReadDeadline returns ErrUnsupportedOp),
// so idling is enforced from outside the event loop.
func (e *events) reap() {
	timeout := e.server.IdleTimeout
	if timeout <= 0 {
		return
	}
	interval := max(timeout/4, 250*time.Millisecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-e.stopped:
			return
		case <-ticker.C:
		}
		cutoff := time.Now().Add(-timeout).UnixNano()
		e.idle.Range(func(k, v any) bool {
			sess, ok := k.(*Session)
			if !ok {
				return true
			}
			last, ok := v.(int64)
			if !ok {
				return true
			}
			if last < cutoff {
				e.idle.Delete(sess)
				sess.Close()
			}
			return true
		})
	}
}

// stop ends the engine and waits for it. gnet's Stop closes every connection
// and runs its OnClose first, so the handlers' disconnect work completes.
func (e *events) stop() {
	e.stopOnce.Do(func() {
		close(e.stopped)
		e.mu.Lock()
		e.closed = true
		eng := e.eng
		e.mu.Unlock()
		if eng.Validate() != nil {
			// Not booted yet: OnBoot sees closed and answers gnet.Shutdown.
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := eng.Stop(ctx); err != nil {
			e.server.log().Debug("engine stop", "server", e.server.Name, "err", err)
		}
	})
}
