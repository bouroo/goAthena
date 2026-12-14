package zone

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/valkey-io/valkey-go"
)

func TestDirectoryStaticTable(t *testing.T) {
	ctx := context.Background()
	dir := New(map[string]Endpoint{
		"prontera": {IP: "10.0.0.7", Port: 5121},
	}, Endpoint{IP: "127.0.0.1", Port: 5199})

	got, found, err := dir.Endpoint(ctx, "prontera")
	if err != nil || !found {
		t.Fatalf("Endpoint: %v, found %v", err, found)
	}
	if got.IP != "10.0.0.7" || got.Port != 5121 {
		t.Fatalf("Endpoint = %+v", got)
	}

	// An unknown map falls back to the default endpoint.
	got, found, err = dir.Endpoint(ctx, "unknown")
	if err != nil || !found {
		t.Fatalf("Endpoint: %v, found %v", err, found)
	}
	if got.Port != 5199 {
		t.Fatalf("fallback = %+v", got)
	}
}

func TestDirectoryWithoutFallbackReportsUnknown(t *testing.T) {
	dir := New(nil, Endpoint{})
	if _, found, err := dir.Endpoint(context.Background(), "prontera"); err != nil || found {
		t.Fatalf("Endpoint: %v, found %v, want an unknown map", err, found)
	}
}

func TestEndpointIPv4(t *testing.T) {
	e := Endpoint{IP: "10.0.0.7", Port: 5121}
	ip, ok := e.IPv4()
	if !ok {
		t.Fatal("10.0.0.7 must be a valid ipv4 address")
	}
	if ip != [4]byte{10, 0, 0, 7} {
		t.Fatalf("ip = %v", ip)
	}
	if _, ok := (Endpoint{IP: "::1"}).IPv4(); ok {
		t.Fatal("an ipv6 address has no ipv4 form")
	}
	if got := e.Addr(); got != "10.0.0.7:5121" {
		t.Fatalf("Addr = %q", got)
	}
}

// testValkey is a live Valkey the directory tests may write to. Set
// GOATHENA_TEST_VALKEY to run them.
//
//	GOATHENA_TEST_VALKEY=127.0.0.1:6379 go test ./internal/zone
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

func TestDirectoryRegistersAndResolves(t *testing.T) {
	ctx := context.Background()
	dir := WithStore(testValkey(t), map[string]Endpoint{
		"prontera": {IP: "10.0.0.7", Port: 5121},
	}, Endpoint{IP: "127.0.0.1", Port: 5199}, time.Minute)

	want := Endpoint{IP: "10.0.0.9", Port: 5200}
	if err := dir.Register(ctx, "geffen", want); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(func() { _ = dir.Unregister(ctx, "geffen") })

	got, found, err := dir.Endpoint(ctx, "geffen")
	if err != nil || !found {
		t.Fatalf("Endpoint: %v, found %v", err, found)
	}
	if got != want {
		t.Fatalf("Endpoint = %+v, want %+v", got, want)
	}
}
