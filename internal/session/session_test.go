package session

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/valkey-io/valkey-go"
)

func TestMemoryStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()

	if _, ok, err := store.Get(ctx, 42); err != nil || ok {
		t.Fatalf("Get on an empty store: %v, found %v", err, ok)
	}

	want := Session{
		AccountID: 42,
		LoginID1:  0x11223344,
		LoginID2:  0x55667788,
		Sex:       1,
		IP:        "10.0.0.1",
		ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := store.Put(ctx, want); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, ok, err := store.Get(ctx, 42)
	if err != nil || !ok {
		t.Fatalf("Get: %v, found %v", err, ok)
	}
	if got != want {
		t.Fatalf("Get = %+v, want %+v", got, want)
	}

	if err := store.Delete(ctx, 42); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok, err := store.Get(ctx, 42); err != nil || ok {
		t.Fatalf("Get after Delete: %v, found %v", err, ok)
	}
}

func TestMemoryStoreDropsExpiredSessions(t *testing.T) {
	ctx := context.Background()
	store := NewMemory()

	if err := store.Put(ctx, Session{AccountID: 7, ExpiresAt: time.Now().Add(-time.Second)}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if _, ok, err := store.Get(ctx, 7); err != nil || ok {
		t.Fatalf("Get: %v, found %v, want an expired session to be gone", err, ok)
	}
}

// testValkey is a live Valkey the store tests may write to. Set
// GOATHENA_TEST_VALKEY to run them.
//
//	GOATHENA_TEST_VALKEY=127.0.0.1:6379 go test ./internal/session
const testValkeyEnv = "GOATHENA_TEST_VALKEY"

func testValkey(t *testing.T) valkey.Client {
	t.Helper()
	addr := os.Getenv(testValkeyEnv)
	if addr == "" {
		t.Skipf("%s not set", testValkeyEnv)
	}
	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{addr}})
	if err != nil {
		t.Fatalf("valkey.NewClient: %v", err)
	}
	if err := client.Do(context.Background(), client.B().Ping().Build()).Error(); err != nil {
		client.Close()
		t.Fatalf("valkey ping: %v", err)
	}
	t.Cleanup(client.Close)
	return client
}

func TestValkeyStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	store := NewValkey(testValkey(t), time.Minute)

	want := Session{
		AccountID: 4242,
		LoginID1:  1,
		LoginID2:  2,
		Sex:       0,
		IP:        "10.0.0.2",
		ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := store.Put(ctx, want); err != nil {
		t.Fatalf("Put: %v", err)
	}
	t.Cleanup(func() { _ = store.Delete(ctx, want.AccountID) })

	got, ok, err := store.Get(ctx, want.AccountID)
	if err != nil || !ok {
		t.Fatalf("Get: %v, found %v", err, ok)
	}
	if got.AccountID != want.AccountID || got.LoginID1 != want.LoginID1 ||
		got.LoginID2 != want.LoginID2 || got.Sex != want.Sex || got.IP != want.IP {
		t.Fatalf("Get = %+v, want %+v", got, want)
	}

	if err := store.Delete(ctx, want.AccountID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok, err := store.Get(ctx, want.AccountID); err != nil || ok {
		t.Fatalf("Get after Delete: %v, found %v", err, ok)
	}
}
