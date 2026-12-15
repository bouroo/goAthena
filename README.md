# goAthena

A Ragnarok Online server in Go, speaking the client protocol of the Thai Classic
fork in `third_party/rathenaThailand` at **PACKETVER 20250604** (pre-renewal).

The server is wire-compatible with that fork: opcode tables, packet layouts,
packed string widths and column names are derived from its source rather than
transcribed by hand, and the legacy database schema is the fork's own
`sql-files/main.sql` so a goAthena database can be shared with a running rAthena.

## Status

Scaffold, protocol kernel, persistence, game-data readers, the login, char and
map roles, the world simulation (AOI, combat, inventory including the item-list
burst and level-up, NPC scripts) and the cross-shard handoff are done. Hardening has landed on the working tree:
OpenTelemetry frame spans and Prometheus metrics, per-connection net limits, a
load generator and Kubernetes manifests. See `.kilo/plans/` and
`docs/handoff.md`.

## Layout

| Path | Contents |
|---|---|
| `cmd/goathena` | The deployable: `serve` (login/char/map roles) and `migrate`. |
| `cmd/healthcheck` | Container/orchestrator probe binary. |
| `cmd/e2e` | Manual login-to-char drive against a running server. |
| `cmd/loadgen` | Load generator: N sessions through login, char and map enter. |
| `internal/protocol` | Opcode tables, frame codec, packet bodies. Pure; no I/O. |
| `internal/net` | gnet event loops, per-role framing, write queue, per-connection limits. |
| `internal/persistence` | Embedded legacy schema, migrator, repositories. |
| `internal/data` | rAthena YAML databases (items, mobs, experience). |
| `internal/mapcache` | Reader for `db/pre-re/map_cache.dat`. |
| `internal/auth` | Login role: credential check, session mint. |
| `internal/char` | Char role: character list, creation, deletion. |
| `internal/world` | Map role: enter, status and item-list bursts, entities, AOI, tick, combat, level-up, NPCs, shard handoff. |
| `internal/session` | The login-to-char handoff, in memory or in Valkey. |
| `internal/zone` | Which map server serves which map. |
| `internal/loadgen` | The load generator's session flow and latency summary. |
| `internal/config` | `config.yaml` plus the `GOATHENA_*` env overrides. |
| `internal/arch` | The dependency rules, as a test. |
| `internal/platform` | Logging, health registry, OpenTelemetry. |
| `deploy/k8s` | Kubernetes manifests: namespace, config, secret, migration Job, role workloads, Services. |

Dependency direction is enforced by `depguard` in `.golangci.yml`: the protocol
kernel imports neither the database nor the game data.

## Running

```sh
docker compose up --build   # migrate + the roles + MariaDB + Valkey
go run ./cmd/goathena serve -config config.yaml
```

Configuration is `config.yaml` plus `GOATHENA_*` environment overrides
(`GOATHENA_DATABASE_DSN`, `GOATHENA_LISTEN_MAP`, …), validated at boot.
`migrate` is the only writer of schema.

The `net:` section sets the per-connection limits every game listener
enforces: `idle_timeout` (1m, a connection that delivers no complete frame is
reaped), `frame_rate` (200) with `frame_burst` (400) as the token-bucket
capacity, `max_pending_bytes` (65536) on bytes received but not yet forming a
complete frame, and `write_queue` (64). Each has a `GOATHENA_NET_*` override.

Control plane on `:8080`: `/healthz` (liveness), `/readyz` (dependency checks),
`/metrics` (Prometheus, including the `goathena.frames`, `goathena.frame.errors`,
`goathena.frame.duration` and `goathena.connections` instruments).

Kubernetes: `kubectl apply -k deploy/k8s` (namespace, config, secret,
migration Job, login/char Deployments, map StatefulSet, Services). See
`deploy/k8s/README.md` for the prerequisites and the advertised-address
overrides (`GOATHENA_ZONE_DEFAULT_IP`, `GOATHENA_AUTH_CHAR_SERVERS`).

## Development

```sh
task check     # gofumpt, golangci-lint, go test -race ./...
task generate  # regenerate the map-role opcode table from the fork
```

The opcode generator (`internal/protocol/gen`) compiles a throwaway C++
translation unit against the fork's own `clif_packetdb.hpp` with the
registration macros redefined to print, so the table is the fork's preprocessor
output, not a reading of it. It requires `clang++` and the submodule.

The login, char and map roles can be driven end to end against a running
server:

```sh
go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -map 127.0.0.1:5121 \
  -map2 127.0.0.1:5122 -user e2e -pass secret
```

The load generator drives N concurrent sessions through the same spine and
prints the held-connection count plus p50/p95/p99 per stage:

```sh
go run ./cmd/loadgen -users 50 -duration 30s -budget-p95 500ms
```

The `-budget-p95` budget judges the login, char and map stage p95s —
the protocol frame latencies — not the session total: the `total` row samples
the whole session including the `-duration` hold, so it is reported but
never judged. It exits 0 when clean, 1 when any session failed or a protocol
stage's p95 exceeded the budget (printing `RESULT: FAIL` or `RESULT: PASS`),
and 2 on a bad flag.

CI gates coverage at 60% on `internal/protocol`, `internal/data` and
`internal/persistence` (`hack/coverage-gate.sh 60`, run by the integration
job with live MariaDB and Valkey).

Repository tests need a live MariaDB:

```sh
GOATHENA_TEST_DSN='root:root@tcp(127.0.0.1:3306)/ragnarok?parseTime=true' \
  go test ./internal/persistence
```

The session store tests need a live Valkey:

```sh
GOATHENA_TEST_VALKEY=127.0.0.1:6379 go test ./internal/session ./internal/zone
```

## Licensing

Server code is original. `third_party/rathenaThailand` is GPLv3 and remains
under its own licence; it is consumed as a data and specification source, not
linked into the binary.
