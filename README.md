# goAthena

A Ragnarok Online server in Go, speaking the client protocol of the Thai Classic
fork in `third_party/rathenaThailand` at **PACKETVER 20250604** (pre-renewal).

The server is wire-compatible with that fork: opcode tables, packet layouts,
packed string widths and column names are derived from its source rather than
transcribed by hand, and the legacy database schema is the fork's own
`sql-files/main.sql` so a goAthena database can be shared with a running rAthena.

## Status

Pre-release **`v0.1.0-beta.22`** (milestones M0–M10 plus post-M10 gameplay and
production-readiness hardening): protocol kernel, legacy persistence, pre-re
YAML game data, login/char/map roles, world simulation (AOI, combat, inventory
and equipment list bursts, level-up, `IgnoreMelee` plant defence, NPC demo
scripts, kafra storage), cross-shard warps and cross-shard respawn, per-connection
net limits, cross-role OpenTelemetry trace propagation, Prometheus metrics,
`/version` metadata, load generator, and Kubernetes manifests. See
[`docs/handoff.md`](docs/handoff.md) for architecture notes and the full commit
ledger.

## Compatibility with `third_party/rathenaThailand`

### Supported today (PACKETVER 20250604, pre-renewal)
- **Login (`:6900`)**: `CA_LOGIN`, `CA_LOGIN2`–`4`, `CA_LOGIN_PCBANG` (`0x0277`),
  `CA_LOGIN_CHANNEL` (`0x02B0`), `CA_REQ_HASH`, IP ban check, session minting
  (memory or Valkey) with W3C `TraceParent` propagation.
- **Char (`:6121`)**: session handoff, full character list (`0x082D`, `0x006B`,
  `0x09A0`, `0x020D`), paged list reply (`CH_CHARLIST_REQ` `0x09A1` →
  `HC_ACK_CHARINFO_PER_PAGE` `0x0B72`), character creation with `char.start_items`,
  single-shot deletion (`0x01FB`) and 3-step delete trio (`0x0827`/`0x0829`/
  `0x082B` → `0x0828`/`0x082A`/`0x082C`) with configurable `char.delete_option`
  (`1` email / `2` birthdate), character select → `HC_NOTIFY_ZONESVR` (`0x0AC5`).
- **Map (`:5121`)**: `CZ_ENTER` (`0x0888`) → `ZC_ACCEPT_ENTER`, status and
  inventory/equipment list bursts (`0x0B08`, `0x0B09`, `0x0B39`, `0x0B0B`),
  walk validation via `db/pre-re/map_cache.dat`, 50 Hz shard tick, AOI
  (`AREA_SIZE` 14), mob spawns from `npc/pre-re/mobs/`, pre-renewal melee
  combat including `MD_IGNOREMELEE` (`Modes.IgnoreMelee`) 1-damage plant defence,
  drops/pickup with `ADDITEM_OVERWEIGHT` refusal, `itemheal` consumables,
  equip/unequip, base/job level-up with overcarry and max-level clamping,
  subset NPC dialogs/kafra storage/warps, cross-shard redirect
  (`ZC_NPCACK_SERVERMOVE` `0x0AC7`), cross-shard respawn on `CZ_RESTART`, and
  benign client acks (`CZ_BLOCKING_PLAY_CANCEL` `0x0447`,
  `CZ_PC_CASH_POINT_ITEMLIST` `0x08C9`, `CZ_PING_LIVE` `0x0B1C`).

### Known gaps for a full live RO client
- **Char server**: rename packets (`0x028D`, `0x08FC`) and
  `HC_NOTIFY_ACCESSIBLE_MAPNAME`.
- **Maps**: the shipped `db/pre-re/map_cache.dat` contains 8 maps (`alberta`,
  `izlude`, `morocc`, `prontera`, `prt_church`, `prt_fild05`, `prt_fild08`,
  `prt_in`) and omits `new_1-1`; `config.yaml` defaults `char.start_map` to
  `prontera` accordingly.
- **NPCs & scripts**: the script subset supports `mes`, `next`, `select`,
  `input` (numeric), `close`, `warp`, and `storage` (no branching, shops,
  `F_Kafra`, or `npc/pre-re/warps/` loader). `scripts/npc_demo.txt` provides a
  demo Guide and Kafra on `prt_fild08`.
- **Combat & economy**: no skills, status effects, monster chase, element/size/
  card/refine modifiers, party EXP split, death EXP penalty, or zeny transfers.
- **Deploy**: `deploy/k8s/` manifests have been validated with `kubectl kustomize`
  and YAML syntax checks, not yet applied to a live cluster.

## Layout

| Path | Contents |
|---|---|
| `cmd/goathena` | The deployable: `serve` (login/char/map roles) and `migrate`. |
| `cmd/healthcheck` | Container/orchestrator probe binary. |
| `cmd/e2e` | End-to-end login → char → map → combat/inventory/NPC/redirect driver. |
| `cmd/loadgen` | Load generator: N concurrent sessions through login, char, and map enter. |
| `internal/protocol` | Opcode tables, frame codec, packet bodies. Pure; no I/O. |
| `internal/net` | gnet v2 event loops, per-role framing, write queue, per-connection limits. |
| `internal/persistence` | Embedded legacy schema, migrator, repositories. |
| `internal/data` | rAthena YAML databases (items, mobs, jobs, experience, statpoints). |
| `internal/mapcache` | Reader for `db/pre-re/map_cache.dat`. |
| `internal/auth` | Login role: credential check, IP ban, session mint. |
| `internal/char` | Char role: character list (`0x006B` / `0x0B72`), create, delete (`0x01FB` / trio), select. |
| `internal/world` | Map role: enter, status/item bursts, entities, AOI, tick, combat, level-up, NPCs, handoff. |
| `internal/session` | Login-to-char/map session handoff (memory or Valkey) with `TraceParent`. |
| `internal/zone` | Map-to-shard endpoint directory (static or Valkey). |
| `internal/loadgen` | Load generator session flow and latency summary. |
| `internal/config` | `config.yaml` plus `GOATHENA_*` environment overrides. |
| `internal/arch` | Dependency rules enforced as a test. |
| `internal/platform` | Logging, health registry, OpenTelemetry, build version metadata. |
| `scripts` | Demo NPC scripts (`scripts/npc_demo.txt`) for `prt_fild08`. |
| `deploy/k8s` | Kubernetes manifests (see `deploy/k8s/README.md`). |

Dependency direction is enforced by `depguard` in `.golangci.yml` and
`internal/arch`: the protocol kernel imports neither the database nor game data,
and roles never import each other.

## Setup & Running

### 1. Initialize the `rathenaThailand` submodule

`third_party/rathenaThailand` provides `db/pre-re/` (items, mobs, jobs, exp,
statpoints, `map_cache.dat`) and `npc/pre-re/mobs/` spawn files. It is excluded
from the container image build context and mounted read-only by Compose:

```sh
git submodule update --init --depth 1 third_party/rathenaThailand
```

Without the mount, goAthena still boots: walks are unvalidated, no mobs spawn
from files, and packet defaults apply.

### 2. Single-node Docker Compose stack

```sh
docker compose up -d --build   # migrate + login/char/map + MariaDB + Valkey + NATS
```

`compose.yml` starts new characters on `prt_fild08` `(200,200)` with a Knife,
Cotton Shirt, and 10 Red Potions so the end-to-end test runs directly against
the Poring field and demo NPCs. (`config.yaml` keeps `prontera (156,191)` and
the Knife/Cotton Shirt pair as production defaults.)

### 3. Two-shard Docker Compose stack

```sh
docker compose -f compose.yml -f compose.shards.yml up -d --build
```

- `goathena` (shard A, `:5121`, control `:8080`): login, char, and `prt_fild08`
- `goathena-b` (shard B, `:5122`, control `:8081`): `prontera`

Both shards register their served maps in Valkey, so the demo Guide's warp to
`prontera` (or a cross-shard `CZ_RESTART`) redirects the client with
`ZC_NPCACK_SERVERMOVE`.

### 4. Browser play (`roBrowserLegacy` via `rs-wsProxy`)

[`compose.robrowser.yml`](compose.robrowser.yml) runs
[`ghcr.io/bouroo/rs-wsProxy`](https://github.com/bouroo/rs-wsProxy) on `:5999`
to bridge WebSocket traffic to goAthena's login, char, and map TCP ports:

```sh
docker compose -f compose.yml -f compose.shards.yml -f compose.robrowser.yml up -d --build
```

Configure [`roBrowserLegacy`](https://github.com/MrAntares/roBrowserLegacy) with:

```js
servers: [{
  display: 'goAthena',
  desc: 'goAthena Thai Classic (PACKETVER 20250604)',
  address: '127.0.0.1',
  port: 6900,
  version: 55,
  langtype: 1,
  packetver: 20250604,
  socketProxy: 'ws://127.0.0.1:5999'
}]
```

> **Note on `roBrowserLegacy` map opcodes:** `roBrowserLegacy`'s
> `src/Network/PacketVersions.js` currently tops out at `20211103` (sending
> `CZ_ENTER2` `0x0436` and `CZ_REQUEST_TIME2` `0x0360`), whereas
> `third_party/rathenaThailand` at `PACKETVER 20250604` uses Thai Classic's
> shuffled map opcodes (`CZ_ENTER` `0x0888`, `CZ_TICK_SEND` `0x0363`, etc.).
> Login and char flows match directly; map entry in upstream `roBrowserLegacy`
> requires matching `PacketVersions.js` entries for the Thai Classic table.

### 5. Local binary

```sh
go run ./cmd/goathena migrate -config config.yaml
go run ./cmd/goathena serve -config config.yaml
```

### Configuration & Environment Overrides

All keys in `config.yaml` accept `GOATHENA_*` overrides and are validated at
boot (`migrate` is the only writer of schema):

- **Core**: `GOATHENA_ROLE`, `GOATHENA_DATABASE_DSN`, `GOATHENA_VALKEY_ADDR`,
  `GOATHENA_LISTEN_LOGIN`, `GOATHENA_LISTEN_CHAR`, `GOATHENA_LISTEN_MAP`,
  `GOATHENA_HTTP_ADDR`
- **Auth / Char**: `GOATHENA_AUTH_MD5_PASSWORDS`, `GOATHENA_AUTH_IP_BAN`,
  `GOATHENA_AUTH_SESSION_TTL`, `GOATHENA_AUTH_CHAR_SERVERS`,
  `GOATHENA_CHAR_START_MAP`, `GOATHENA_CHAR_START_X`, `GOATHENA_CHAR_START_Y`,
  `GOATHENA_CHAR_START_ITEMS`, `GOATHENA_CHAR_DELETE_OPTION` (`1` = email,
  `2` = birthdate, default `2`)
- **Map / Zone**: `GOATHENA_MAP_MAPS`, `GOATHENA_MAP_CACHE`,
  `GOATHENA_MAP_DATA_DIR`, `GOATHENA_MAP_SPAWN_FILES`, `GOATHENA_MAP_NPC_FILES`,
  `GOATHENA_ZONE_DEFAULT_IP`, `GOATHENA_ZONE_DEFAULT_PORT`
- **Protocol / Multi-client opcodes**: `GOATHENA_PROTOCOL_OPCODE_FILE`
  (`protocol.opcode_file` in `config.yaml`) loads a YAML opcode profile so
  different client `PACKETVER` builds work without editing Go code. Generate a
  standalone profile from any rAthena tree with `clang++`:

  ```sh
  go run ./internal/protocol/gen -packetver 20250604 -format yaml -out config/opcodes/20250604.yml
  go run ./internal/protocol/gen -packetver 20121212 -format yaml -out config/opcodes/20121212.yml
  go run ./internal/protocol/gen -src /path/to/rathena/src -packetver 20211103 -format yaml -out config/opcodes/20211103.yml
  ```

  Minimal overlay files can set `inherit_default: true` and list only changed
  entries under `opcodes:` (canonical name -> wire hex opcode). Sample files ship
  in `config/opcodes/`.
- **Net limits (`net:`)**: `idle_timeout` (`1m`, refreshed only on decoded
  frames), `frame_rate` (`200`), `frame_burst` (`400`), `max_pending_bytes`
  (`65536`, min `32768`), `write_queue` (`64`), each with a `GOATHENA_NET_*`
  override.

### Control Plane (`:8080`)

- `GET /healthz` — liveness (200 while running)
- `GET /readyz` — readiness (checks MariaDB and Valkey)
- `GET /metrics` — Prometheus metrics (`goathena.frames`,
  `goathena.frame.errors`, `goathena.frame.duration`, `goathena.connections`)
- `GET /version` — build metadata JSON (`version`, `commit`, `build_time`),
  stamped via `VERSION`, `COMMIT`, and `BUILD_TIME` build args in `Containerfile`

### Kubernetes

```sh
kubectl apply -k deploy/k8s
```

See [`deploy/k8s/README.md`](deploy/k8s/README.md) for prerequisites, CIDR
notes, optional game-data PVC setup, and advertised-address overrides.

## Verification & Development

```sh
task check     # gofumpt, golangci-lint, go test -race ./...
task generate  # regenerate internal/protocol/lengths_map.go from the fork (requires clang++)
```

### End-to-End Driver (`cmd/e2e`)

Seed a test account and run the full login → char → map → combat/inventory/NPC
flow against the running Compose stack:

```sh
docker compose exec -T mariadb mariadb -ugoathena -pgoathena ragnarok \
  -e "INSERT INTO login (userid, user_pass, sex, email, character_slots) \
      VALUES ('e2e','secret','M','e2e@example.com',15);"

# Single-node stack
go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -map 127.0.0.1:5121 \
  -user e2e -pass secret

# Two-shard stack (proves ZC_NPCACK_SERVERMOVE redirect to shard B)
go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -map 127.0.0.1:5121 \
  -map2 127.0.0.1:5122 -user e2e -pass secret
```

### Load Generator (`cmd/loadgen`)

```sh
go run ./cmd/loadgen -users 50 -duration 30s -budget-p95 500ms
```

`-budget-p95` judges the login, char, and map stage p95 latencies (not the
session `total` wall time including `-duration`). Exits `0` on `RESULT: PASS`,
`1` on any failed session or stage p95 over budget, and `2` on invalid flags.

### Integration Tests & Coverage Gate

CI runs `hack/coverage-gate.sh 60` against live MariaDB 11.4 and Valkey 8:

```sh
GOATHENA_TEST_DSN='goathena:goathena@tcp(127.0.0.1:3306)/ragnarok?parseTime=true&loc=UTC&charset=utf8mb4' \
GOATHENA_TEST_VALKEY=127.0.0.1:6379 \
  ./hack/coverage-gate.sh 60
```

Measured after adding `0x0B72`: `internal/protocol` 73.7%, `internal/data` 85.9%,
`internal/persistence` 77.9%.

## Licensing

Server code is original. `third_party/rathenaThailand` is GPLv3 and remains
under its own licence; it is consumed as a data and specification source, not
linked into the binary.
