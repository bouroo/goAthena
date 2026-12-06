package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

// Valkey keeps sessions in Valkey. Every replica of the login and char roles
// reads the same keys, so a client may log in against one login replica and
// continue on another char replica.
type Valkey struct {
	client valkey.Client
	prefix string
	ttl    time.Duration
}

// NewValkey wraps a Valkey client. A ttl of zero stores the session without
// expiry, which is only useful in tests.
func NewValkey(client valkey.Client, ttl time.Duration) *Valkey {
	return &Valkey{client: client, prefix: "goathena:session:", ttl: ttl}
}

// Put stores or replaces the session of an account.
func (v *Valkey) Put(ctx context.Context, s Session) error {
	body, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("session: encode: %w", err)
	}
	var cmd valkey.Completed
	if v.ttl > 0 {
		cmd = v.client.B().Set().Key(v.key(s.AccountID)).Value(string(body)).Ex(v.ttl).Build()
	} else {
		cmd = v.client.B().Set().Key(v.key(s.AccountID)).Value(string(body)).Build()
	}
	if err := v.client.Do(ctx, cmd).Error(); err != nil {
		return fmt.Errorf("session: store: %w", err)
	}
	return nil
}

// Get returns the session of an account when it exists and has not expired.
func (v *Valkey) Get(ctx context.Context, accountID uint32) (Session, bool, error) {
	raw, err := v.client.Do(ctx, v.client.B().Get().Key(v.key(accountID)).Build()).ToString()
	if errors.Is(err, valkey.Nil) {
		return Session{}, false, nil
	}
	if err != nil {
		return Session{}, false, fmt.Errorf("session: load: %w", err)
	}
	var s Session
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return Session{}, false, fmt.Errorf("session: decode: %w", err)
	}
	if s.Expired(time.Now()) {
		return Session{}, false, nil
	}
	return s, true, nil
}

// Delete drops the session of an account.
func (v *Valkey) Delete(ctx context.Context, accountID uint32) error {
	if err := v.client.Do(ctx, v.client.B().Del().Key(v.key(accountID)).Build()).Error(); err != nil {
		return fmt.Errorf("session: delete: %w", err)
	}
	return nil
}

func (v *Valkey) key(accountID uint32) string {
	return v.prefix + strconv.FormatUint(uint64(accountID), 10)
}
