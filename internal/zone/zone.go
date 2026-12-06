// Package zone resolves the map server that serves a map.
//
// The mapping lives in the shared store, so a map shard registers the maps it
// serves and every char replica resolves them without knowing where the
// shards run. A static table is the fallback: it covers the single node
// deployment and the maps no shard has claimed yet.
package zone

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/valkey-io/valkey-go"
)

// ErrNoStore means the directory has no shared store, so it can only read its
// static table.
var ErrNoStore = errors.New("zone: no shared store configured")

// keyPrefix namespaces the zone entries in the shared store.
const keyPrefix = "goathena:zone:"

// Endpoint is the address of a map server.
type Endpoint struct {
	IP   string `json:"ip"`
	Port uint16 `json:"port"`
}

// Addr is the endpoint as a dial address.
func (e Endpoint) Addr() string {
	return net.JoinHostPort(e.IP, strconv.Itoa(int(e.Port)))
}

// IPv4 is the endpoint's address as the four bytes the client expects.
func (e Endpoint) IPv4() ([4]byte, bool) {
	ip := net.ParseIP(e.IP).To4()
	if ip == nil {
		return [4]byte{}, false
	}
	return [4]byte{ip[0], ip[1], ip[2], ip[3]}, true
}

// Directory resolves a map name to the endpoint that serves it.
type Directory struct {
	client valkey.Client
	static map[string]Endpoint
	// fallback answers for a map that is in neither table.
	fallback    Endpoint
	hasFallback bool
	ttl         time.Duration
}

// New returns a directory backed only by the static table. A fallback
// without a port means the directory knows no fallback at all.
func New(static map[string]Endpoint, fallback Endpoint) *Directory {
	return &Directory{static: static, fallback: fallback, hasFallback: fallback.Port != 0}
}

// WithStore returns a directory that also reads the shared store. A ttl of
// zero keeps the entries until they are removed.
func WithStore(client valkey.Client, static map[string]Endpoint, fallback Endpoint, ttl time.Duration) *Directory {
	return &Directory{
		client:      client,
		static:      static,
		fallback:    fallback,
		hasFallback: fallback.Port != 0,
		ttl:         ttl,
	}
}

// Endpoint returns the endpoint that serves a map. The second result reports
// whether the map is known at all.
func (d *Directory) Endpoint(ctx context.Context, mapName string) (Endpoint, bool, error) {
	if d.client != nil {
		raw, err := d.client.Do(ctx, d.client.B().Get().Key(keyPrefix+mapName).Build()).ToString()
		switch {
		case err == nil:
			var e Endpoint
			if err := json.Unmarshal([]byte(raw), &e); err != nil {
				return Endpoint{}, false, fmt.Errorf("zone: decode %q: %w", mapName, err)
			}
			return e, true, nil
		case errors.Is(err, valkey.Nil):
			// Not registered: fall through to the static table.
		default:
			return Endpoint{}, false, fmt.Errorf("zone: load %q: %w", mapName, err)
		}
	}
	if e, ok := d.static[mapName]; ok {
		return e, true, nil
	}
	if d.hasFallback {
		return d.fallback, true, nil
	}
	return Endpoint{}, false, nil
}

// Register publishes the endpoint of a map shard.
func (d *Directory) Register(ctx context.Context, mapName string, e Endpoint) error {
	if d.client == nil {
		return ErrNoStore
	}
	body, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("zone: encode %q: %w", mapName, err)
	}
	var cmd valkey.Completed
	if d.ttl > 0 {
		cmd = d.client.B().Set().Key(keyPrefix + mapName).Value(string(body)).Ex(d.ttl).Build()
	} else {
		cmd = d.client.B().Set().Key(keyPrefix + mapName).Value(string(body)).Build()
	}
	if err := d.client.Do(ctx, cmd).Error(); err != nil {
		return fmt.Errorf("zone: register %q: %w", mapName, err)
	}
	return nil
}

// Unregister removes a map from the directory.
func (d *Directory) Unregister(ctx context.Context, mapName string) error {
	if d.client == nil {
		return ErrNoStore
	}
	if err := d.client.Do(ctx, d.client.B().Del().Key(keyPrefix+mapName).Build()).Error(); err != nil {
		return fmt.Errorf("zone: unregister %q: %w", mapName, err)
	}
	return nil
}
