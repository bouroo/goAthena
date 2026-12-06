// Package net owns the game client TCP endpoints: accept loop, per-connection
// framing over the protocol codec, and graceful shutdown.
package net

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

// Handler serves one decoded frame. Returning an error closes the connection.
// Implementations are called from the connection's own goroutine, never
// concurrently for the same session.
type Handler interface {
	// Handle processes one client frame.
	Handle(*Session, protocol.Frame) error
	// Closed runs once after the session ends.
	Closed(*Session)
}

// Session is one client connection.
type Session struct {
	Conn net.Conn
	// Remote is the client's address, resolving IPv6 forms.
	Remote net.Addr

	// Out queues a packet for the write loop. It never blocks: a client that
	// cannot keep up is dropped rather than allowed to stall its server.
	Out chan []byte

	// State is per-connection application state, owned by the handler.
	State any

	closeOnce sync.Once
	done      chan struct{}
}

// Send queues a packet, dropping the connection when the client is too slow.
func (s *Session) Send(packet []byte) error {
	select {
	case s.Out <- packet:
		return nil
	default:
		s.Close()
		return errors.New("net: client write queue full")
	}
}

// Close shuts the connection down once. The queued packets are still
// delivered: the write loop owns the connection and closes it after the last
// packet is flushed.
func (s *Session) Close() {
	s.closeOnce.Do(func() {
		close(s.done)
	})
}

// Done reports when the session is closed.
func (s *Session) Done() <-chan struct{} { return s.done }

// Server accepts client connections on one address and drives them with a
// Handler.
type Server struct {
	// Addr is the address to bind, e.g. ":6900".
	Addr    string
	Name    string
	Table   protocol.Table
	Handler Handler
	Log     *slog.Logger

	// ReadTimeout bounds a single read; IdleTimeout bounds an idle session.
	IdleTimeout time.Duration
	// WriteQueue is the per-session outbound buffer depth.
	WriteQueue int

	ln net.Listener
	wg sync.WaitGroup
}

// Bind binds the address so a bind failure surfaces before serving.
func (s *Server) Bind() error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return fmt.Errorf("net: listen %s: %w", s.Addr, err)
	}
	s.ln = ln
	return nil
}

// BoundAddr returns the bound address (useful when the config asked for :0).
func (s *Server) BoundAddr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

// Serve accepts connections until ctx is cancelled, then closes the listener.
func (s *Server) Serve(ctx context.Context) error {
	if s.ln == nil {
		if err := s.Bind(); err != nil {
			return err
		}
	}
	if s.WriteQueue <= 0 {
		s.WriteQueue = 64
	}

	go func() {
		<-ctx.Done()
		_ = s.ln.Close()
	}()

	for {
		conn, err := s.ln.Accept()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return fmt.Errorf("net: accept: %w", err)
		}
		s.wg.Add(1)
		go s.serveConn(conn)
	}
}

// Close stops the listener and waits for every session goroutine to finish.
func (s *Server) Close() {
	if s.ln != nil {
		_ = s.ln.Close()
	}
	s.wg.Wait()
}

func (s *Server) serveConn(conn net.Conn) {
	defer s.wg.Done()

	sess := &Session{
		Conn:   conn,
		Remote: conn.RemoteAddr(),
		Out:    make(chan []byte, s.WriteQueue),
		done:   make(chan struct{}),
	}
	log := s.Log.With("server", s.Name, "remote", sess.Remote.String())
	log.Debug("session opened")

	defer func() {
		sess.Close()
		s.Handler.Closed(sess)
		log.Debug("session closed")
	}()

	writeErr := make(chan error, 1)
	go writeLoop(sess, writeErr)

	if err := s.readLoop(sess, log); err != nil {
		log.Debug("session ended", "err", err)
	}
	sess.Close()
	if err := <-writeErr; err != nil {
		log.Debug("write loop ended", "err", err)
	}
}

// readLoop frames client packets and hands each to the handler. It returns nil
// on a clean client close.
func (s *Server) readLoop(sess *Session, log *slog.Logger) error {
	dec := protocol.DecoderFor(s.Table)
	buf := make([]byte, 0, 4096)
	chunk := make([]byte, 8192)

	for {
		if s.IdleTimeout > 0 {
			if err := sess.Conn.SetReadDeadline(time.Now().Add(s.IdleTimeout)); err != nil {
				return err
			}
		}
		n, err := sess.Conn.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			var ferr error
			buf, ferr = s.drain(sess, dec, buf, log)
			if ferr != nil {
				return ferr
			}
		}
		if err != nil {
			if isCleanClose(err) {
				return nil
			}
			return err
		}
	}
}

// drain decodes every whole frame in buf and returns what is left over.
func (s *Server) drain(sess *Session, dec protocol.Decoder, buf []byte, log *slog.Logger) ([]byte, error) {
	for {
		frame, rest, err := dec.ReadFrame(buf)
		if errors.Is(err, protocol.ErrShortFrame) {
			return buf, nil
		}
		if err != nil {
			return nil, err
		}
		if len(rest) == len(buf) {
			return buf, nil // nothing consumed
		}
		buf = rest
		if err := s.Handler.Handle(sess, frame); err != nil {
			log.Debug("frame rejected", "opcode", fmt.Sprintf("0x%04X", frame.Opcode), "err", err)
			return nil, err
		}
		if len(buf) == 0 {
			return buf, nil
		}
	}
}

func writeLoop(sess *Session, errc chan<- error) {
	var err error
	defer func() {
		// The write loop owns the connection: it closes it once the last
		// queued packet has been flushed, so a refusal still reaches the
		// client.
		_ = sess.Conn.Close()
		errc <- err
	}()
	for {
		select {
		case pkt := <-sess.Out:
			if _, werr := sess.Conn.Write(pkt); werr != nil {
				err = werr
				return
			}
		case <-sess.done:
			// Flush anything already queued before leaving.
			for {
				select {
				case pkt := <-sess.Out:
					if _, werr := sess.Conn.Write(pkt); werr != nil {
						err = werr
						return
					}
				default:
					return
				}
			}
		}
	}
}

func isCleanClose(err error) bool {
	return errors.Is(err, net.ErrClosed) ||
		errors.Is(err, context.Canceled) ||
		// A client that disconnects mid-read surfaces as EOF.
		err.Error() == "EOF"
}
