// Package session carries the login-to-char handoff. After a successful
// authentication the login role mints a session record; the char role claims
// it when the client connects there with the login ids the login server
// handed out.
//
// rAthena keeps the same record in the login server's memory and asks it over
// an inter-server socket. The record is short-lived and shared by every
// replica, so it lives in Valkey here: no role needs to know where the others
// run.
package session

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrNotFound is returned when no live session matches the account.
var ErrNotFound = errors.New("session: not found")

// Session is one authenticated login waiting to be claimed by a char server.
type Session struct {
	AccountID   uint32    `json:"account_id"`
	LoginID1    uint32    `json:"login_id1"`
	LoginID2    uint32    `json:"login_id2"`
	Sex         uint8     `json:"sex"`
	IP          string    `json:"ip"`
	ExpiresAt   time.Time `json:"expires_at"`
	TraceParent string    `json:"trace_parent,omitempty"`
}

// Expired reports whether the session is past its expiry.
func (s Session) Expired(now time.Time) bool {
	return !s.ExpiresAt.IsZero() && !s.ExpiresAt.After(now)
}

// Store holds login sessions. Implementations must be safe for concurrent use.
type Store interface {
	// Put stores or replaces the session of an account.
	Put(ctx context.Context, s Session) error
	// Get returns the session of an account. The second result reports
	// whether a live (unexpired) session was found.
	Get(ctx context.Context, accountID uint32) (Session, bool, error)
	// Delete drops the session of an account.
	Delete(ctx context.Context, accountID uint32) error
}

// Memory is an in-process store. It serves a single-node deployment and the
// tests; a multi-replica deployment needs the Valkey store instead, because
// the login and char roles then run in different processes.
type Memory struct {
	mu       sync.Mutex
	sessions map[uint32]Session
	now      func() time.Time
}

// NewMemory returns an empty in-process store.
func NewMemory() *Memory {
	return &Memory{sessions: make(map[uint32]Session), now: time.Now}
}

// Put stores or replaces the session of an account.
func (m *Memory) Put(_ context.Context, s Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.AccountID] = s
	return nil
}

// Get returns the session of an account when it exists and has not expired.
func (m *Memory) Get(_ context.Context, accountID uint32) (Session, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[accountID]
	if !ok {
		return Session{}, false, nil
	}
	if s.Expired(m.now()) {
		delete(m.sessions, accountID)
		return Session{}, false, nil
	}
	return s, true, nil
}

// Delete drops the session of an account.
func (m *Memory) Delete(_ context.Context, accountID uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, accountID)
	return nil
}
