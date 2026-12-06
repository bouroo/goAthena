# goAthena

A Ragnarok Online server in Go, speaking the client protocol of the Thai Classic
fork in `third_party/rathenaThailand` at **PACKETVER 20250604** (pre-renewal).

The server is wire-compatible with that fork: opcode tables, packet layouts,
packed string widths and column names are derived from its source rather than
transcribed by hand, and the legacy database schema is the fork's own
`sql-files/main.sql` so a goAthena database can be shared with a running rAthena.

## Status

Scaffold, protocol kernel, persistence, game-data readers, the login role and
the char role are done. The map role and the world simulation are next; see
`.kilo/plans/`.

## Layout

| Path | Contents |
|---|---|
| `cmd/goathena` | The deployable: `serve` (login/char/map roles) and `migrate`. |
| `cmd/healthcheck` | Container/orchestrator probe binary. |
| `cmd/e2e` | Manual login-to-char drive against a running server. |
| `internal/protocol` | Opcode tables, frame codec, packet bodies. Pure; no I/O. |
| `internal/net` | TCP accept loop, per-role framing, write queue. |
| `internal/persistence` | Embedded legacy schema, migrator, repositories. |
| `internal/data` | rAthena YAML databases (items, mobs, experience). |
| `internal/mapcache` | Reader for `db/pre-re/map_cache.dat`. |
| `internal/auth` | Login role: credential check, session mint. |
| `internal/char` | Char role: character list, creation, deletion. |
| `internal/session` | The login-to-char handoff, in memory or in Valkey. |
| `internal/zone` | Which map server serves which map. |
| `internal/platform` | Logging, health registry, OpenTelemetry. |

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

Control plane on `:8080`: `/healthz` (liveness), `/readyz` (dependency checks),
`/metrics` (Prometheus).

## Development

```sh
task check     # gofumpt, golangci-lint, go test -race ./...
task generate  # regenerate the map-role opcode table from the fork
```

The opcode generator (`internal/protocol/gen`) compiles a throwaway C++
translation unit against the fork's own `clif_packetdb.hpp` with the
registration macros redefined to print, so the table is the fork's preprocessor
output, not a reading of it. It requires `clang++` and the submodule.

The login and char roles can be driven end to end against a running server:

```sh
go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -user e2e -pass secret
```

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
