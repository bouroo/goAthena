# goAthena — Handoff

> State of play for the greenfield rebuild. Anchored to executable evidence:
> commit refs, file paths, and the commands that pass. Companion to the plan at
> `.kilo/plans/1796504912742-greenfield-rebuild-plan.md`, which is the plan of
> record.

**Repo:** `/Users/ar687138/Documents/personal/bouroo/goAthena`
**Branch:** `develop`
**Target:** Thai Classic client, `PACKETVER 20250604` (pre-renewal), against
`third_party/rathenaThailand`.

---

## 1. Where the rebuild stands

| Milestone | Scope | Status | Evidence |
|---|---|---|---|
| **M0** | Scaffold: wipe, module init, config, platform, CI, compose | ✅ | `go build ./...` green; `/readyz` answers 200 in compose |
| **M1** | Protocol kernel: frame codec, opcode tables, packet structs | ✅ | `internal/protocol`; the map table is generated from the fork's own `clif_packetdb.hpp` |
| **M2** | Persistence + game data: legacy schema, repositories, YAML loaders, map-cache reader | ✅ | `internal/persistence`, `internal/data`, `internal/mapcache` |
| **M3** | Login role: `:6900`, `CA_LOGIN` → `AC_ACCEPT_LOGIN`, session mint, IP ban | ✅ | `internal/auth`; `internal/auth/login_test.go` |
| **M3b** | Char role: `:6121`, char list, create/delete, select → map address | ✅ | `internal/char`; `internal/char/char_test.go` |
| **M4** | Map role core: `:5121`, `CZ_ENTER` → `ZC_ACCEPT_ENTER`, init burst, movement | ✅ | `internal/world`; `go test ./internal/world`; `go run ./cmd/e2e -map 127.0.0.1:5121 …` enters the character's stored map, sends the status burst and the stand entry, and walks |
| **M5** | World: entities, AOI, 50 Hz tick, spawns, drops, pickup | ✅ | `internal/world`; `go test -race ./internal/world` (AOI edge, deterministic tick, spawn parse with file:line rejections, two real TCP clients seeing and walking each other, drop + pickup); e2e prints the mob in the area burst |
| **M6** | Combat: pre-renewal melee, damage, death/respawn, exp | ✅ | `internal/world/combat.go` + `attack.go`, `combat_test.go` + `fight_test.go`; `go test -race ./...`; e2e fights a Poring and prints the damage, the drop and the exp: `combat: you->mob hit …`, `combat: Poring died at swing …`, `combat: drop item 909 x1`, `combat: base exp total 2`. A level-1 Novice walks in with DEX 1 and batk 1, so a swing is 2 and the 40 HP lasts about five of a Poring's 7..9 (a mob has no `batk`); the seeded level-20 row kills in one swing for 50. |
| **M7** | Inventory + equipment: containers, itemdb effects, zeny | ✅ | `internal/world/equip.go`; `internal/protocol` gained `CZ_USE_ITEM` 0x0439, `CZ_REQ_WEAR_EQUIP_V5` 0x0998, `CZ_REQ_TAKEOFF_EQUIP` 0x00AB and their three acks, plus `ZC_STATUS` 0x00BD; `go test -race ./...`; e2e prints `unequip: Knife index 2 flag 0 (0 = ok)`, the bare-hand status `atk 2..2 … aspd 498`, `equip: Knife index 2 location 0x2 result 0 (0 = ok)`, the armed status `atk 19..19 … aspd 647`, `inventory: atk 2 -> 19 with the Knife` and `heal: use item 501 amount 9 result 1` / `heal: HP 34 -> 40 (+6)`. The start kit is `char.start_items` (`1201,1,2:2301,1,16`), seeded by the char role on creation. |
| **M8** | NPC script subset: compiler, dialog packets, kafra, warps | ✅ | `internal/world/npc.go` (parser + compiler), `dialog.go` (state machine, warp), `kafra.go` (storage moves); `internal/protocol/npc.go`; `go test -race ./...`; e2e prints `dialog: Welcome to the Kafra Corporation.`, `kafra in: add item 501 x1 at slot 1`, `kafra out: ack item 501 x8 result 0`, `npc: warp prontera.gat 156,191` |
| **M9** | Shard redirect + zone directory, cross-shard handoff | ✅ | `internal/world/handoff.go`: a script warp to a map this shard does not serve resolves through `internal/zone`, saves the destination cell, detaches the player and sends `ZC_NPCACK_SERVERMOVE`; the client re-enters the other shard with the same login session. `go test -race ./...` (`TestHandoffReentersOnTheTargetShard`: two real listeners, A redirects, the same session gets `ZC_ACCEPT_ENTER` on B at the redirected cell, the player is absent from A); `docker compose -f compose.yml -f compose.shards.yml up -d --build` + `go run ./cmd/e2e … -map2 127.0.0.1:5122` prints `npc: shard move prontera.gat 156,191`, `shard redirect: prontera.gat 156,191 at 127.0.0.1:5122`, `redirect: connected to 127.0.0.1:5122`, `redirect: second CZ_ENTER accepted, E2EHero at 156,191` |
| **M10** | Hardening + cloud: per-connection net limits, OTel frame spans and role db child spans, load generator, k8s manifests, CI coverage gate | ✅ | `internal/net` (`takeToken` token bucket, `MaxPendingBytes` pending cap, frame-only idle stamp; `limits_test.go`), `internal/net/telemetry.go` with the four Prometheus instruments, `cmd/loadgen` + `internal/loadgen`, `deploy/k8s/`, `hack/coverage-gate.sh 60` wired into the CI integration job. Evidence: loadgen 50/50 sessions on the compose stack, `RESULT: PASS` at `-budget-p95 500ms` and `RESULT: FAIL` (exit 1) at 1ms; coverage gate green — `internal/protocol` 74.5%, `internal/data` 81.2%, `internal/persistence` 77.9%. Detail: "M10 facts for the next session" below; the two new loops in §3; §6 open items; §8 ledger. Merged via PR #164 (merge commit `91c236b`) plus the CI fix PR #165 (`872674b`), and released as the pre-release `v0.1.0-beta.21` on 2026-12-14; the container image was not pushed (§6). |
| **M11** | PostgreSQL lane (optional, post-v1) | 📋 | out of v1 scope |

Post-M10 follow-ups landed on `develop` (each its own commit, hashes in §8): the inventory and
equipment lists with the corrected `0x0B39` equip-list opcode, level-up on exp
gain, the pickup weight refusal, and the two clear-text login variants. See §6
for the closed rows and §4 for the layout facts.

M9's two-shard compose shape is an overlay, `compose.yml` + `compose.shards.yml`,
so the single-node stack keeps its one-process, everything-local path; with no
`-map2` the e2e's same-shard warp still answers `ZC_NPCACK_MAPMOVE`.

---

## 2. The tree

```
cmd/goathena        serve + migrate; the composition root
cmd/healthcheck     container/orchestrator probe
cmd/e2e             manual login→char→map drive against a running server
internal/protocol   opcode tables, frame codec, packet bodies  (pure, no I/O)
internal/net        gnet v2 event loops, per-role framing, session write queue
internal/auth       login role
internal/char       char role
internal/world      map role: enter, status burst, shard (entities, AOI, tick, spawns, drops,
                    NPC scripts, dialogs, kafra, warps)
internal/session    login↔char handoff (memory or Valkey)
internal/zone       map name → map-server endpoint
internal/persistence  legacy schema, migrator, repositories
internal/data       rAthena YAML databases
internal/mapcache   db/pre-re/map_cache.dat reader
internal/platform   logging, health registry, OpenTelemetry
internal/arch       the dependency rules, as a test
internal/config     config file + GOATHENA_* env overrides
scripts             the shard's own NPC scripts (M8's demo guide and kafra)
```

**Dependency rules** (`internal/arch/arch_test.go`, plus `depguard` in
`.golangci.yml`):

- The protocol kernel imports neither the database nor the game data.
- Game data is read-only: it never imports a listener or the database.
- A role never imports another role. Cross-role traffic goes through
  `internal/session` and `internal/zone`.

---

## 3. The verification loop

Every change is checked by all five. A milestone is done when all five pass
and the milestone's own end-to-end path runs.

```sh
gofumpt -l .                                    # formatting
go build ./... && go vet ./...                  # build + vet
go test -race ./...                             # unit
golangci-lint run ./...                         # lint
docker compose up -d                            # the stack
```

The stack is `migrate` → the roles, plus MariaDB and Valkey. `migrate` is the
only writer of schema.

End-to-end proof of the login→char spine:

```sh
docker compose exec -T mariadb mariadb -ugoathena -pgoathena ragnarok \
  -e "INSERT INTO login (userid, user_pass, sex, email, character_slots)
      VALUES ('e2e','secret','M','e2e@example.com',15);"

go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -map 127.0.0.1:5121 \
  -user e2e -pass secret
```

Expected output: a salt, `accepted: account … login ids …/… sex 1`, the slot
layout, the character list (the tool creates `E2EHero` on an empty account),
`map handoff: prontera.gat …`, `map enter: E2EHero at 156,191 dir 0`, the status
burst count, the stand entry, `area: 1 units in view` (the town spawn), and a
`walk:` line. Pass `-map ""` to stop after the character list.

The compose stack mounts `third_party/rathenaThailand` at
`/app/third_party/rathenaThailand` and sets `GOATHENA_MAP_DATA_DIR` and
`GOATHENA_MAP_CACHE` to the paths under it that `config.yaml` also names,
because the data tree is not in the image. The same mount carries
`npc/pre-re/mobs/fields/prontera.txt`, which is where the field spawns come
from. A deployment without the mount still boots: walks are unvalidated and
mobs use the packet defaults.

The boot log names the mob count per served map,
`map spawns loaded … mobs {"prontera": 1, "prt_fild08": 140}`, and warns
`no spawn line covers this served map: it stays empty` for any served map the
files do not mention. That is the check for the trap in §4: the fork's spawn
scripts are named after a region, so `fields/prontera.txt` covers
`prt_fild00`..`prt_fild09` and *not* the town map; the town's own line comes
from `npc/pre-re/mobs/citycleaners.txt`.

To see a field's own spawns rather than the town's single Wild Rose:

```sh
docker run --rm --network goathena_default mariadb:11.4 mariadb -h mariadb \
  -ugoathena -pgoathena ragnarok -N -e "UPDATE \`char\` SET \
  last_map='prt_fild08', last_x=200, last_y=200 WHERE char_id=150000;"
go run ./cmd/e2e -map 127.0.0.1:5121 …
```

`prt_fild08` is 400x400 with 140 mobs, so a single 29x29 view usually holds
nothing; `area: 0 units in view` is the normal answer there, and the e2e
prints the count for that reason. The e2e then sweeps a time-bounded spiral of
sample cells until a Poring is in view, walks beside it, and fights. A level-1
Novice in the start kit swings for 19 against the Poring's 50 HP (three hits)
while the Poring answers for 6..9, and that answer is the damage the potion leg
then heals.

M7's expected tail on the compose stack (`compose.yml` starts the character on
`prt_fild08` at 200,200 with the start kit plus a Red Potion stack; a rerun
enters at whatever position the previous run saved, so the M8 NPC leg walks to
200,200 first when no demo NPC is in view):

```
status: atk 19..19 def 2 hit 2 flee 2 cri 1 aspd 647
inventory: 3 rows
stand entry: E2EHero at 200,200 (104 bytes)
area: mob Poring (#...) at ...,...
combat: you->mob hit 19 (sum 19)
combat: mob->you hit 6 (sum 19)
combat: your HP 34
combat: Poring died at swing 4 (57 damage dealt)
combat: drop item 909 x1
unequip: Knife index 2 flag 0 (0 = ok, clif.cpp:4343 inverts it)
status: atk 2..2 def 2 hit 2 flee 2 cri 1 aspd 498
equip: Knife index 2 location 0x2 result 0 (0 = ok)
status: atk 19..19 def 2 hit 2 flee 2 cri 1 aspd 647
inventory: atk 2 -> 19 with the Knife
heal: use item 501 amount 9 result 1
heal: HP 34 -> 40 (+6)
dialog: Welcome to the Kafra Corporation.
dialog: [next]
dialog: How can I help you?
dialog: [menu] Use storage:Cancel
kafra: window "Storage"
kafra: 0 rows
kafra: slots 0/600
kafra in: add item 501 x1 at slot 1
kafra in: inventory slot 4 lost 1 (reason 4)
kafra in: slots 1/600
kafra out: weight 1060
kafra out: ack item 501 x9 result 0
kafra out: weight 1130
kafra out: storage slot 1 lost 1
kafra out: slots 0/600
kafra: window closed (one potion left in the `storage` table)
dialog: Welcome to the Poring field.
dialog: [next]
dialog: Where would you like to go?
dialog: [menu] Prontera:Stay here
dialog: Off to Prontera.
npc: warp prontera.gat 156,191
dialog: [close]
```

The two `kafra in` weight lines are the same SP_WEIGHT sending as a value; the
`out` leg's two come from `pc_additem` and `storage_delitem`, in that order.
The kafra leg runs before the guide's warp because the warp leaves the map.
The `kafra: slots 0/600` at the end is after the move out; the run then puts
one potion back in, so the `storage` table holds a row the operator can read:

```sh
docker compose exec -T mariadb mariadb -ugoathena -pgoathena ragnarok \
  -e "SELECT account_id, nameid, amount FROM storage;"
```

Every run needs a fresh account (the e2e creates `E2EHero` only on an empty
account) and a restarted shard (mob HP lives in the shard, not the database).
Reset recipe — delete the old account's `inventory` rows, its `char` row,
then the `login` row, re-insert it, then `docker compose restart goathena`:

```sh
docker compose exec -T mariadb mariadb -ugoathena -pgoathena ragnarok -e \
  "DELETE FROM inventory WHERE char_id IN (SELECT char_id FROM \`char\` WHERE account_id = (SELECT account_id FROM login WHERE userid = 'e2e'));\
  DELETE FROM \`char\` WHERE account_id = (SELECT account_id FROM login WHERE userid = 'e2e');\
  DELETE FROM login WHERE userid = 'e2e';\
  INSERT INTO login (userid, user_pass, sex, email, character_slots)\
  VALUES ('e2e','secret','M','e2e@example.com',15);"
docker compose restart goathena
```

Hit live: re-inserting only the `login` row is not enough, because the
previous account's `char` row for `E2EHero` outlives its `login` row and the
name stays taken. The char role then refuses creation with code 0
(`refuseMakeNameTaken`, `internal/char/char.go:459`) and the e2e dies
`char server refused the creation with code 0` (`cmd/e2e/main.go`). The reset
must delete the stale `char` row and its `inventory` rows too, as above.

To watch the kill land on the first swing, give the test character a mid-game row:

```sh
docker compose exec -T mariadb mariadb -ugoathena -pgoathena ragnarok -e \
  "UPDATE \`char\` SET base_level=20, str=20, agi=20, vit=20, dex=20, luk=10, \
  max_hp=300, hp=300, last_map='prt_fild08', last_x=200, last_y=200 \
  WHERE account_id=2000000;"
```

M10 adds two loops on top of the five:

```sh
./hack/coverage-gate.sh 60                     # coverage gate, live DSN needed
go run ./cmd/loadgen -users 50 -duration 30s -budget-p95 500ms
```

The coverage gate runs `go test -cover` per gated package (`internal/protocol`,
`internal/data`, `internal/persistence`) and fails below the threshold; CI runs
it in the integration job against live MariaDB and Valkey. Measured against
the compose stack: `internal/protocol` 74.5%, `internal/data` 81.2%,
`internal/persistence` 77.9% — the gate is green.

The load generator drives N concurrent sessions through login→char→map enter
(the e2e's wire sequence, per the package doc), holds each map connection for
`-duration` sending the keepalive at `-rate`, and prints the concurrently held
count plus p50/p95/p99/min/max per stage. `-budget-p95` judges the **login,
char and map** stage p95s only — the frame latency budget — not the session
total: the `total` row samples the whole session, which includes the
`-duration` hold, so it is reported but never judged (any run with
`-duration` over `-budget-p95` would fail by construction otherwise). The run
exits 1 when any session failed or a protocol stage p95 exceeded `-budget-p95`,
and 2 on a bad flag or a failed JSON write; `-json` switches the summary to
machine-readable output.

Service-backed tests need live dependencies:

```sh
GOATHENA_TEST_DSN='…' GOATHENA_TEST_VALKEY='127.0.0.1:6379' go test ./...
```

---

### M10 facts for the next session

- **Net limits and defaults** (`internal/config` `net:` section, `config.yaml`):
  `idle_timeout: 1m`, `frame_rate: 200`, `frame_burst: 400` (bucket capacity;
  `<= 0` means twice `frame_rate`), `max_pending_bytes: 65536` (validated at
  least 32768 — `protocol.MaxFrameSize` is the frame's TOTAL wire length,
  opcode and length prefix included: `Decoder.FrameLength` returns the total
  and `ReadFrame` slices `buf[bodyStart:n]`, so the biggest legal frame is
  32768 bytes and one incomplete maximum-size frame needs at most 32768
  pending bytes; `internal/config`'s `minPendingFrameBytes` is 32768 and its
  comment says so — the earlier 32772 double-counted the prefix),
  `write_queue: 64` (`<= 0` keeps the package default). Env overrides:
  `GOATHENA_NET_IDLE_TIMEOUT`, `GOATHENA_NET_FRAME_RATE`,
  `GOATHENA_NET_FRAME_BURST`, `GOATHENA_NET_MAX_PENDING_BYTES`,
  `GOATHENA_NET_WRITE_QUEUE`. The bucket refills whole seconds only
  (`takeToken`), and the idle stamp moves only on a decoded frame
  (`internal/net/events.go`), so both dribble attacks die.
- **Span and metric names.** One `goathena.frame` span per client frame
  (attributes `server`, `opcode` as `0x%04X`, `peer.address`; the handler
  receives the span's context, so child spans link to it). Role child spans:
  `db.auth.account`, `db.auth.session` (login), `db.char.list`, `db.char.load`,
  `db.char.create` (char), `db.world.char_load`, `db.world.char_save`,
  `db.world.item_write` (map). Four Prometheus instruments on the existing
  `/metrics`: `goathena.frames` (counter), `goathena.frame.errors` (counter),
  `goathena.frame.duration` (histogram, ms), `goathena.connections` (counter,
  up on open, down on close). Tracers resolve lazily from the global provider
  (`telemetry.Tracer`), so a test binary without Setup gets no-op defaults.
  One ordering caveat (§6): the frame span ends when the handler returns
  (`serveFrame`, `internal/net/server.go`), and the map role's `db.world.item_write`
  child span opens on the shard goroutine afterwards — the insert runs through
  `Shard.Post`, not inline — so that child reads as finishing after its parent
  and the frame's duration excludes the database write.
- **Env override formats.** `GOATHENA_AUTH_CHAR_SERVERS` replaces the file's
  `auth.char_servers` with a comma-separated list of `ip:port` or
  `name:ip:port` (a `CharServers` `UnmarshalText`; a malformed entry fails the
  boot naming the variable) — the env walk never descends into slice elements,
  so this is the only override that slice has. `GOATHENA_ZONE_DEFAULT_IP` and
  `GOATHENA_ZONE_DEFAULT_PORT` override `zone.default`, which is what the map
  StatefulSet sets from the downward API (`status.podIP`) so each shard
  advertises its own address in `ZC_NPCACK_SERVERMOVE`.
- **Loadgen flags and exit codes** (`cmd/loadgen`): `-login`, `-char`, `-map`
  (addresses, defaults `127.0.0.1:6900/6121/5121`), `-users` (50), `-duration`
  (30s, the hold time), `-account-prefix` (loadgen; session i logs in as
  `<prefix>i` — each session needs its own account because the session store is
  keyed by account), `-password` (secret), `-budget-p95` (0 disables), `-rate`
  (keepalive frames per second, `CZ_TICK_SEND`), `-stop-after` (`login`,
  `char` or `map`), `-json`. Exit 0 clean, 1 on any failed session or a stage
  p95 over budget, 2 on a bad flag (`-rate` above 1e9 or an unknown
  `-stop-after`) or a failed JSON write. The budget judges the protocol
  stages only — the login, char and map stage p95s: `total` samples the whole
  session wall time including the `-duration` hold, so it is reported in the
  table but never judged.

- **Loadgen seed recipe.** The tool logs in as `loadgen0`..`loadgen(N-1)` for `-users N` (session i is `<account-prefix><i>`, i from 0), so the seed
  must cover exactly 0..N-1 — the earlier recipe seeded 1..N and left
  `loadgen0` missing, failing one session with `login refused (code 0)`.
  For 50 users:

  ```sh
  docker compose exec -T mariadb mariadb -ugoathena -pgoathena ragnarok -e \
    "WITH RECURSIVE seq(n) AS (SELECT 0 UNION ALL SELECT n + 1 FROM seq WHERE n < 49) \
     INSERT INTO login (userid, user_pass, sex, email, character_slots) \
     SELECT CONCAT('loadgen', n), 'secret', 'M', CONCAT('loadgen', n, '@example.com'), 15 FROM seq;"
  ```

- **k8s manifest set** (`deploy/k8s/`, listed by `kustomization.yaml`,
  namespace `goathena`): `namespace`, `secret` (placeholder `CHANGE_ME`
  values), `configmap`, `migration-job` (one-shot, `backoffLimit: 0`; the
  primary mechanism is the per-pod `goathena migrate` init container),
  `service-login`, `service-char` (pinned `clusterIP: 10.96.0.61`),
  `service-map` (headless), `deployment-login`, `deployment-char`,
  `statefulset-map` (`replicas: 1` — the map set is per-StatefulSet, not
  per-pod), `pvc-gamedata` (optional; game-data paths stay empty until the PVC
  is populated). The k8s README records the known limitations: no ingress for
  the game ports, no PDB/NetworkPolicy/metrics Service, shards scale by adding
  one StatefulSet per disjoint map set.

---

### M8: NPC dialog, kafra storage, warps

- **The kafra inbound opcodes the M8 brief lists do not exist at this
  PACKETVER.** `clif_packetdb.hpp` registers `clif_parse_MoveToKafra` and
  `clif_parse_MoveFromKafra` many times and a later block overwrites the early
  ones: 0x00F3 is `clif_parse_GlobalMessage`, 0x00F5 is `clif_parse_TakeItem`
  and 0x00F7 is `clif_parse_MoveFromKafra` here. The live registrations are
  **CZ_MOVE_ITEM_FROM_BODY_TO_STORE 0x08AC** (:1626, 8 bytes),
  **CZ_MOVE_ITEM_FROM_STORE_TO_BODY 0x0874** (:1618, 8 bytes) and
  **CZ_CLOSE_STORE 0x0193** (:503, 2 bytes). The fork has no
  `DEFINE_PACKET_HEADER(CZ_MOVE_ITEM_FROM_*_STORE)`; only the clif.cpp doc
  comments still name the old values. `internal/protocol/protocol_test.go`'s
  `TestM8OpcodesAgainstTheFork` pins all three against `mapInboundLengths`.
- **The dialog opcodes are the classic ones**, not the `>= 20220504` variants:
  20250604 is a *main* number and `PACKETVER_MAIN_NUM` is 20250604, so
  `PACKET_ZC_SAY_DIALOG2`/`WAIT_DIALOG2` are the `#else` branch that keeps
  0x00B4/0x00B5. `clif_scriptmes` sends `sizeof(struct) + strlen + 1` =
  8 + len + 1, so the text starts at wire offset 8 and the declared length
  covers the NUL.
- **`select` stores a 1-based index.** `clif_parse_NpcSelectMenu` rejects
  `select == 0` and `select > sd->npc_menu`, and `buildin_select` accumulates
  `menu_countoptions` from 1 and stores that number in `@menu`
  (src/map/script.cpp:5270-5290). 0xFF is the cancel button. v1 stores the
  client's byte unchanged, so `@menu == 1` is the first entry.
- **`menu_countoptions` counts empty entries** (script.cpp:5061): `"a::b"` is
  three entries, not two. `menuEntries` keeps that accounting, because the
  range check would otherwise refuse a legal pick.
- **An NPC is `objecttype` 6** for a `script` NPC: `clif_bl_type`'s BL_NPC arm
  returns NPC_EVT_TYPE unless the sprite is a player job or a mob_db id
  (src/map/clif.cpp:368-379). A mob sprite would make it 0xC, a player sprite
  0x0.
- **The equip list opcode is 0x0B39 at this PACKETVER, not 0x0B0A.** At `PACKETVER_MAIN_NUM >= 20200916` both `inventorylistequipType` and `storageListEquipType` resolve to 0x0B39 (`packets_struct.hpp:149`, `:175`); 0x0B0A is the 20181002..20200915 arm. `MAX_INVENTORY` is 200 here (`INVENTORY_BASE_SIZE` 100 + `INVENTORY_EXPANSION_SIZE` 100, `mmo.hpp:46-59`). The list rows are `NORMALITEM_INFO` (34 bytes, stackable) and `EQUIPITEM_INFO` (68 bytes, everything `itemdb_isstackable2` rejects: weapon, armor, pet egg, pet armor, shadow gear, charm); inventory client index = server slot + 2, storage = server slot + 1 (`clif.cpp:122-136`). `clif_parse_LoadEndAck` sends the inventory list (`clif_inventorylist`) before the stand entry.
- **Level tables.** `job_basepoints.yml` carries `BaseHp`/`BaseSp` per level for the same job groups as `job_stats.yml`; `db/job_stats.yml` imports it after `job_exp.yml`. `status_calc_maxhp_pc` multiplies the level's base by `1 + VIT*0.01` and truncates (`status.cpp:3511`); `status_calc_maxsp_pc` is the same with INT. `statpoint.yml` is cumulative: a level-up adds `Points[level+1] - Points[level]` (`pc_gets_status_point`, `pc.cpp:8824`). `MAX_EXP` is `INT64_MAX` at `PACKETVER >= 20170830` (`const.hpp:65`); a max-level character's total clamps to `MAX_LEVEL_BASE_EXP` 99999999 / `MAX_LEVEL_JOB_EXP` 999999999 (`const.hpp:73-75`). The fork's `conf/battle/exp.conf` ships `multi_level_up: yes` and `multi_level_up_base: 0` (unlimited), so `pc_checkbaselevelup`/`pc_checkjoblevelup` carry the remainder through every threshold and one grant can raise several levels; the `next-1` overcarry cap only fires when `multi_level_up` is off or the level passes `multi_level_up_base`. The pre-re `job_stats.yml` names no `MaxBaseLevel` (only the doc comment), so the cap comes from `job_exp.yml`'s row for the job — Novice 99 at `job_exp.yml:141` — and the tighter of the two loaders wins.
- **The storage window needs its framing packets even when empty.** Since
  PACKETVER_MAIN_NUM >= 20181002 `clif_storagelist` wraps the rows in
  `ZC_INVENTORY_START` (0x0B08) / `ZC_INVENTORY_END` (0x0B0B) and follows with
  `ZC_NOTIFY_STOREITEM_COUNTINFO` (0x00F2) — `clif_updatestorageamount`
  (src/map/clif.cpp:4888). The start packet's `invType` is `INVTYPE_STORAGE`
  (2), and its name field is what the window's title shows.
- **M7's missing inventory list does not break the kafra.** The window is two
  panes; the burst above fills the storage half, and the inventory half stays
  empty because M7 never sent `ZC_ITEMLIST_NORMAL`/`ZC_ITEMLIST_EQUIP`. That is
  a cosmetic gap in a client this tree does not draw, not a protocol failure,
  so M8 sends the storage half and records the inventory half as still owed
  (§6).
- **Storage rows are account-scoped and the fork takes `MAX_STORAGE` 600
  without VIP** (`MIN_STORAGE = MAX_STORAGE` when `VIP_ENABLE` is off,
  src/config/core.hpp:68). `persistence.Items.Storage`/`InsertStorage` already
  keyed on `account_id`.
- **A storage move is two rows and four packets.** `storage_storageadd` writes
  the kafra row, then `pc_delitem(…, LOG_TYPE_STORAGE)` shrinks the inventory
  row and sends `ZC_DELETE_ITEM_FROM_BODY` (0x07FA) with `deleteType` 4
  (src/map/clif.cpp:2907). `storage_additem` sends `ZC_ADD_ITEM_TO_STORE`
  (0x0B44 at this PACKETVER, 58 bytes) and the count line only when a new slot
  was used. The reverse is `ZC_ITEM_PICKUP_ACK` (0x0B41) from `pc_additem`,
  then `ZC_DELETE_ITEM_FROM_STORE` (0x00F6), then the count.
- **The script subset is seven statements and refuses the rest.** `mes`,
  `next`, `select("a:b")`, `input @n`, `close`, `warp "map",x,y` and `storage`.
  `storage` is this tree's own name for the fork's `openstorage`; the fork's
  real kafra file is `F_Kafra` with five arguments and menus, which is far past
  the subset and is not parsed. Every other statement fails the load with
  `file:line` and the statement text, the same contract `parseSpawns` has.
- **`mes` text is sent as its literal bytes.** The fork rewrites `\n` and the
  colour codes through `script_getstr`'s escape handling; v1 sends the
  compiler's bytes unchanged, so a `\n` in a v1 script reaches the client as a
  literal backslash-n. No demo script uses one.
- **A warp to a map this shard does not serve is a cross-shard handoff.** Same
  shard: `ZC_NPCACK_MAPMOVE` then the stand entry and the area (pc_setpos →
  `clif_changemap`, then `clif_spawn`). Another shard: the zone directory resolves
  the map, the player's row is saved with the destination cell, the player is
  detached from this shard (its area gets `ZC_NOTIFY_VANISH`) and the client
  gets `ZC_NPCACK_SERVERMOVE` (0x0AC7, 156 bytes). An unresolvable map is still a
  refusal, with a log line saying which check failed. The script ends with the
  warp: the client is dialling another process, so nothing else in that block is
  sent to it.
- **`warp` *lines* in `npc/pre-re/warps/` are not parsed.** Those are script
  objects whose second field is a pair of coordinates, a different line shape
  from the `script` NPCs the M8 loader reads; v1's warps are script-issued only.

## 4. Facts established against the fork

Read out of `third_party/rathenaThailand`, not assumed. Re-verify before
relying on them elsewhere. File references are the fork's.

### Protocol

- **No packet obfuscation.** `src/map/clif_obfuscation.hpp` ends the key table
  with `#elif PACKETVER > 20180307 … do not obfuscate packets anymore`, so the
  keys are `0x00000000` ×3. `PACKET_OBFUSCATION` is still `#define`d, with
  zero keys. The codec is an identity transform.
- **`PACKETVER 20250604`** at `src/config/packets.hpp:16`. At that value
  `PACKETVER_RE` is *not* defined (`src/config/packets.hpp:21` — the RE band
  ends at `20211118`), so `PACKETVER_MAIN_NUM` applies and the main-server
  branches of every `#if` in `src/common/packets.hpp` are the live ones.
- **Client packets are fixed-size** and carry no length field. Some server
  packets are self-describing (`packetLength`) and some are not.

### Login opcodes (`src/common/packets.hpp`, registered in
`src/login/loginclif.cpp:484`)

| Opcode | Value | Struct | Handler |
|---|---|---|---|
| `CA_LOGIN` | `0x0064` | `PACKET_CA_LOGIN` | raw password |
| `CA_LOGIN2` | `0x01DD` | `PACKET_CA_LOGIN2` | MD5 digest |
| `CA_LOGIN3` | `0x01FA` | `PACKET_CA_LOGIN3` | MD5 digest |
| `CA_LOGIN4` | `0x027C` | `PACKET_CA_LOGIN4` | MD5 digest |
| `CA_LOGIN_PCBANG` | `0x0277` | `PACKET_CA_LOGIN_PCBANG` | raw password |
| `CA_LOGIN_CHANNEL` | `0x02B0` | `PACKET_CA_LOGIN_CHANNEL` | raw password |
| `CA_SSO_LOGIN_REQ` | `0x0825` | `PACKET_CA_SSO_LOGIN_REQ` | SSO token |
| `CA_REQ_HASH` | `0x01DB` | `PACKET_CA_REQ_HASH` | asks for the salt |
| `CA_CONNECT_INFO_CHANGED` | `0x0200` | | keepalive |
| `CA_EXE_HASHCHECK` | `0x0204` | | client hash |
| `CT_AUTH` | `0x0ACF` | `PACKET_CT_AUTH` | OTP login |

`CA_LOGIN_PCBANG` and `CA_LOGIN_CHANNEL` carry the same clear-text password
shape as `CA_LOGIN`, with extra `ip[16]`/`mac[13]` (and `is_gravity` for the
channel variant) fields.

### Login behaviour

- **`PASSWORDENC` is 3**: a digest login is accepted as either
  `md5(salt+pass)` or `md5(pass+salt)`. `src/login/loginclif.cpp:320` sets
  `sd.passwdenc = PASSWORDENC` and stores the client's digest as hex.
- **`use_MD5_passwords`** (`login_athena.conf`): the table stores
  `md5(pass)`. In that mode a *digest* login is refused outright with code 3
  (`src/login/loginclif.cpp:315`).
- **The session salt is 20 bytes** — `sizeof(login_session_data::md5key)`
  (`src/login/loginclif.cpp:380`).
- **The IP ban is checked once, on connect**, before anything else
  (`src/login/loginclif.cpp:512`); a banned address gets refusal code 3.
- **Refusal codes** (`AC_REFUSE_LOGIN`, `0x083E`): 0 unregistered, 1 wrong
  password, 2 expired, 3 rejected from server, 6 banned (with a 20-byte
  unblock-time string).
- **`web_auth_token`** is minted by the login server
  (`src/login/account.cpp:651`, `SHA2(UUID()+RAND())`) and travels in
  `AC_ACCEPT_LOGIN`. The char server does **not** check it — it authenticates
  on the login ids alone (`src/char/char_clif.cpp:861`).

### Char opcodes (`src/common/packets.hpp`)

| Opcode | Value | Note |
|---|---|---|
| `CH_SELECT_CHAR` | `0x0066` | 3 bytes: slot |
| `CH_MAKE_CHAR` | `0x0A39` | 34-byte body: name, slot, hair colour, hair style, job, sex |
| `CH_DELETE_CHAR` | `0x01FB` | **not `0x0068`** — `0x0068` is the pre-`20040419` form. The body is `CID` + `key[50]` (50 bytes, so 54 body bytes) |
| `CH_CHARLIST_REQ` | `0x09A1` | 2 bytes |
| `CH_DELETE_CHAR3_RESERVED` | `0x0827` | delete-trio step 1 |
| `CH_DELETE_CHAR3` | `0x0829` | delete-trio step 2 |
| `CH_DELETE_CHAR3_CANCEL` | `0x082B` | delete-trio step 3 |
| `CH_REQ_IS_VALID_CHARNAME` | `0x028D` | rename |
| `CH_REQ_CHANGE_CHARNAME` | `0x08FC` | rename |
| `HC_ACCEPT_ENTER` | `0x006B` | the character list |
| `HC_REFUSE_ENTER` | `0x006C` | |
| `HC_ACCEPT_ENTER2` | `0x082D` | the slot layout, sent *before* `0x006B` |
| `HC_ACCEPT_MAKECHAR` | `0x0B6F` | |
| `HC_REFUSE_MAKECHAR` | `0x006E` | |
| `HC_ACCEPT_DELETECHAR` | `0x006F` | 2 bytes |
| `HC_REFUSE_DELETECHAR` | `0x0070` | |
| `HC_NOTIFY_ZONESVR` | `0x0AC5` | the map handoff |
| `HC_CHARLIST_NOTIFY` | `0x09A0` | page count |
| `HC_BLOCK_CHARACTER` | `0x020D` | blocked characters |
| `HC_ACK_CHARINFO_PER_PAGE` | `0x0B72` | the paged char list (`PACKETVER_MAIN_NUM >= 20201007`; pre-20201007 was `0x099D`) |

### Char behaviour

- **The char list is sent in this order** (`src/char/char_clif.cpp:477`):
  `HC_ACCEPT_ENTER2` (`0x082D`), then `HC_ACCEPT_ENTER` (`0x006B`), then
  `HC_CHARLIST_NOTIFY` (`0x09A0`), then `HC_BLOCK_CHARACTER` (`0x020D`).
- **`HC_ACCEPT_ENTER2` fields**: `normal` = `MIN_CHARS`, `premium` =
  `chars_vip`, `billing` = `chars_billing`, `producible` = the account's
  `character_slots`, `total` = `MAX_CHARS`, plus a 20-byte `extension`.
- **`HC_ACCEPT_ENTER` fields**: `total` = `MAX_CHARS`, `premium_start` =
  `MIN_CHARS`, `premium_end` = `MIN_CHARS + chars_vip`, plus a 20-byte
  `extension`, then the `CHARACTER_INFO` array.
- **`HC_CHARLIST_NOTIFY.total`** = `max(char_slots / 3, 1)`.
- **`MIN_CHARS` is 15 and `MAX_CHARS` is 15** at this PACKETVER
  (`src/common/mmo.hpp:67`).
- **`character_slots`** comes from the account row; 0 means `MIN_CHARS`, and
  anything above `MAX_CHARS` is capped (`src/char/char_logif.cpp:344`).
- **`HC_NOTIFY_ZONESVR`**: `CID`, `mapname` (the map name **with a `.gat`
  extension**, `src/common/mapindex.cpp:45`), the IPv4 address, the port
  (**little-endian on the wire** — `src/char/char_clif.cpp:910`), and a
  128-byte `domain` (present from `PACKETVER >= 20170315`).
- **The char server authenticates on the login ids alone** — it looks up the
  auth node by account id and compares `login_id1`/`login_id2`. If the node
  is missing it asks the login server over the inter-server socket
  (`src/char/char_clif.cpp:861`).
- **Deletion key.** `char_del_option` is `CHAR_DEL_BIRTHDATE` (2) when
  `PACKETVER >= 20100803`, else `CHAR_DEL_EMAIL` (1)
  (`src/char/char.cpp:2748`). The fork's `char_athena.conf` sets
  `char_del_option: 2`, so the **birthdate** is the key.
  - The birthdate key is the stored `YYYY-MM-DD` **with the century cut off
    but the dashes kept** — `YY-MM-DD`, 8 characters. rAthena compares
    against `sd->birthdate + 2` (`src/char/char_clif.cpp:685`), and the
    `CH_DELETE_CHAR3` handler reconstructs the same `YY-MM-DD` from the
    client's 6 raw digits (`src/char/char_clif.cpp:706`).
  - The e-mail form compares case-insensitively, and an account whose e-mail
    is the default `a@a.com` is accepted with an empty key.
- **`login.birthdate` is a `DATE` column** (`sql-files/main.sql:783`), so it
  reads back as `YYYY-MM-DD`. The char server learns it over the inter-server
  socket, not from SQL (`src/char/char_logif.cpp:349`).
- **Character names**: `char_name_min_length: 4`, `char_name_option: 2`
  (`char_athena.conf`).
- **Start items.** A new character receives its job's start items
  (`src/char/char.cpp:1518` inserts them into `inventory`); the default for
  the first job is item `1201`, the Knife (`src/char/char.cpp:2795`).

### Map behaviour (M4)

- **`ZC_ACCEPT_ENTER` packs `posDir` with `WBUFPOS`** (`src/map/clif.cpp:175`),
  not with raw x/y bytes: `x>>2`, `(x<<6)|((y>>4)&0x3f)`, `(y<<4)|dir`. The
  pre-M4 encoder wrote raw bytes, which a real client reads as a different
  cell; `internal/protocol.PackPosDir` is now the only writer and
  `TestPackingMatchesClifMacros` pins the bit patterns the C macros produce.
- **`ZC_NOTIFY_PLAYERMOVE` uses `WBUFPOS2`** (`src/map/clif.cpp:182`): source
  cell, destination cell, then two step nibbles. `clif_walkok` always passes
  8/8.
- **The stand entry is `ZC_NOTIFY_STANDENTRY11` (0x09FF)**, `packet_idle_unit`
  at this PACKETVER: `sizeof` 108, `AID@5 GID@9 speed@13 … state@68 clevel@69
  font@71 maxHP@73 HP@77 isBoss@81 body@82 name@84`. `objecttype` is 0
  (`PC_TYPE`). `maxHP` and `HP` are `-1`: `clif_set_unit_idle` fills real
  vitals only for a mob with the HP-bar config on, and `isBoss` is 0
  (`BOSSTYPE_NONE`).
- **Sit/stand is `ZC_NOTIFY_ACT` (0x08C8, 34 bytes) with `type` 2 and 3**
  (`clif_sitting`/`clif_standing`). `div` stays 0; the field layout is
  `srcID@2 targetID@6 serverTick@10 srcSpeed@14 dmgSpeed@18 damage@22
  isSPDamage@26 div@27 type@29 damage2@30`. The fork echoes the state even
  when the client is already in it.
- **Zeny rides `ZC_LONGPAR_CHANGE` (0x00B1)**, not `ZC_PAR_CHANGE`:
  `clif_updatestatus` routes `SP_ZENY` there. `ZC_PAR_CHANGE` (0x00B0) is 8
  bytes: opcode, `varID` u16, `count` i32.
- **Experience rides `ZC_LONGLONGPAR_CHANGE` (0x0ACB)**, 12 bytes: opcode,
  `varID` u16, `amount` i64. It is the *only* status packet wide enough for
  exp (`clif.cpp:3744`); `ZC_LONGPAR_CHANGE` truncates it. The struct has no
  length field at `PACKETVER_MAIN_NUM >= 20170906`, so the opcode is a fixed
  12 bytes in `lengths_out.go`. `SP_BASEEXP`/`SP_JOBEXP` carry the stored
  totals. **M7 corrected this**: `SP_NEXTBASEEXP`/`SP_NEXTJOBEXP` now ride
  `ZC_LONGLONGPAR_CHANGE` too, from `job_exp.yml` via `data.ExpTable`
  (`BaseToNextLevel`/`JobToNextLevel`, `pc.cpp`'s `pc_nextbaseexp`). The tables
  are keyed by level and every claiming row is read, because Novice's JobExp
  lives in a later row than its BaseExp (`db/pre-re/job_exp.yml:564` vs `:88`).
- **The six attributes and the weight pair ride `ZC_COUPLESTATUS` (0x0141)**,
  14 bytes: opcode, `statusType` u32, `defaultStatus` i32, `plusStatus` i32
  (`PACKET_ZC_COUPLESTATUS`, `src/map/packets_struct.hpp:390`). Without it the
  client's status window draws an empty STR..LUK panel, because it only ever
  sees the `ZC_PAR_CHANGE` bare values. The map role sends one per attribute
  (`SP_STR` 13 .. `SP_LUK` 18) with the stored value as `defaultStatus` and 0
  as `plusStatus`, then `SP_WEIGHT` (24) and `SP_MAXWEIGHT` (25).
  `SP_WEIGHT` is the inventory sum (`status.cpp:3665`); `SP_MAXWEIGHT` is the
  job's `MaxWeight` base plus `STR × 300` (`src/map/status.cpp:3663`), with
  `job_stats.yml`'s 20000 default when a row omits it (`pc.cpp:13962`).
  **M7 corrected this**: the base used to be 0.
- **`ZC_STATUS` (0x00BD) is sent as of M7**, before the couple-status burst,
  and the burst stays: `clif_initialstatus` sends one and then the per-stat
  updates, so both are on the wire. `clif_initialstatus`
  (`src/map/clif.cpp:4125`) sends it first, with the six stats, the standard
  cost of one point each, atk/matk/def/mdef, HIT/FLEE/CRIT and ASPD. Every one
  of those beyond the stored stats is a derived formula (`pc_need_status_point`,
  `pc_leftside_atk`, …) that needs the stat tables, so v1 sends the
  `ZC_COUPLESTATUS` burst instead. **M7 closed this**: the map role also sends
  the 44-byte `ZC_STATUS` with the derived column filled from the pre-renewal
  `pc_leftside_*`/`pc_rightside_*` macros (`src/map/pc.hpp:1260-1280`), so the
  burst is now `1 + 8 + 9 + 1 + 4` packets.
- **The char role sends `last_map`, not `save_map`** (`src/char/char_clif.cpp:907`
  sends `last_point`), because the map role places the character on
  `last_point` too (`pc_authok`). Sending the save point while the map server
  placed the character on the last point made the client load one map's tiles
  and stand on another.
- **The character appears on `CZ_NOTIFY_ACTORINIT` (0x007D), not on
  `ZC_ACCEPT_ENTER`.** The fork's dispatcher drops every client packet except
  `0x007D` until the character is on the map (`src/map/clif.cpp:25885`), and
  `clif_parse_LoadEndAck` is where `clif_spawn` runs. The map role sends
  `ZC_ACCEPT_ENTER` and the status burst on `CZ_ENTER`, then
  `ZC_NOTIFY_STANDENTRY11` on `CZ_LOAD_END_ACK`; no reply is needed to
  `0x007D` itself, and any other packet in between is dropped.
- **`ZC_NOTIFY_TIME` (0x007F)** answers `CZ_TICK_SEND` with the server tick.
- **Walk validation and play are M5's.** The destination is checked and a
  straight-line path is planned (rAthena runs a bounded A\*; a blocked cell ends
  the plan), each cell costs the walk speed, a diagonal costs
  `MOVE_DIAGONAL_COST/MOVE_COST` (14/10) times it, and a 20 ms shard tick plays
  the path. A blocked or unreachable destination answers nothing, as
  `clif_parse_WalkToXY` does. The moving actor's own client gets
  `ZC_NOTIFY_PLAYERMOVE` (0x0087); the area gets `ZC_NOTIFY_MOVEENTRY11`
  (0x09FD).

### Network (gnet v2)

- **`internal/net` runs one gnet engine per role listener**, gnet v2.10.0,
  `Multicore: true` (one event loop per core, gnet's default). A connection is
  pinned to one loop for its lifetime and its `OnTraffic` callbacks never run
  concurrently for the same session, which is the guarantee the stdlib
  goroutine-per-connection server gave the roles; different connections run on
  different loops concurrently, exactly as before. `Session.Send` is the only
  cross-goroutine entry (the world shard answers from its own loop): it appends
  to the session's bounded `Out` channel and calls `Conn.Wake`, so the write
  still happens on the owning loop and per-connection byte order is preserved.
  `TestServerManyConnectionsInterleave` drives 16 clients × 40 frames under
  `-race` and asserts every reply carries its own client id and sequence.
- **A blocked handler now blocks its whole event loop**, not just one
  connection. Under the stdlib server a blocked `Handle` stalled one goroutine
  and one client; under gnet it stalls every connection assigned to that loop.
  The roles were already written to do bounded work per frame (the world role
  marshals to the shard with `Call`/`Post` instead of doing the work inline),
  so this is a constraint to keep, not a bug.
- **`Bind` probes the address, `Serve` hands it to gnet.** gnet's `Run`/`Rotate`
  build their own socket from an address string — there is no
  `net.Listener` option — so `Bind` listens and closes only to surface a bind
  error early and to learn the port for `:0`. `Serve` closes that probe and
  gives gnet `tcp://<addr>`. `BoundAddr` therefore waits up to 1 s for OnBoot
  before returning, because between the two the port is momentarily unbound;
  measured wait is ~1 ms. A server closed before or during `Serve` never starts
  an engine (Close is sticky), and `Close` waits for `Serve` to unwind so the
  port is free when it returns.
- **gnet has no per-connection read deadline** (`Conn.SetReadDeadline` returns
  `ErrUnsupportedOp`), so `IdleTimeout` is enforced by a reaper goroutine that
  closes sessions whose last-traffic stamp is older than the timeout.
- **Shutdown**: `Engine.Stop` closes every connection and runs its `OnClose`
  before returning, so `Handler.Closed` (the world role's character save) still
  runs on disconnect, and `Serve` returns nil once the context is cancelled.
  `cmd/goathena` is unchanged: it still calls `Bind`, `Serve(ctx)`, `Close`.

### World (M5)

- **A refused `CZ_ENTER` is 0x006A, not `ZC_REFUSE_ENTER` 0x0074.**
  rAthena hand-builds the refusal in `clif_parse_WantToConnection`
  (`src/map/clif.cpp:10688`): `WFIFOW(fd,0)=0x6a; WFIFOB(fd,2)=err`, 23 bytes
  from `packet(0x006a,23)` (`src/map/clif_packetdb.hpp:16`), zero elsewhere.
  `clif_authrefuse` (`0x0074`, `src/map/clif.cpp:782`) has no call site at all,
  and its codes mean mobile timeouts; M4 sent it, which a real client would
  show as a time-out message. The codes are 2 invalid account, 3 invalid char
  and 6 invalid sex (`clif_parse_WantToConnection_sub`). After the character
  exists but auth fails the fork instead sends `SC_NOTIFY_BAN` 0x0081 and
  closes (`clif_authfail_fd`, `src/map/clif.cpp:825`), which v1 does not reach:
  every check here runs before a character is on the map.
- **One goroutine owns the world.** `internal/world`'s shard (`state.go`) is
  the only writer of entity state, the AOI grid, the timers and the simulation
  clock; every handler post goes through `Shard.Call`/`Post`, and replies leave
  through each session's out queue. There is no mutex in the game logic. The
  guard is `assertOwner`, on under `ShardConfig.Debug`: it panics on any state
  entry from another goroutine, and `TestShardRefusesSecondGoroutine` proves
  it. An assertion beats a deliberate data race here because the race only
  fires when the interleaving is observed, while the assertion is
  deterministic; `-race` still covers the production shape.
- **The tick is 20 ms** (50 Hz), one bucket at a time: due timers fire, then
  every walker whose cell is due steps one cell.
- **AOI is rAthena's `AREA_SIZE` 14** (`src/map/map.hpp:66`,
  `conf/battle/client.conf:39`) over an 8×8 block grid (`BLOCK_SIZE`,
  `src/map/map.cpp:120`). The square is `x ± 14` **inclusive**; the bucket scan
  is a superset and `withinArea` filters it, exactly as `map_foreachinarea`
  filters by `bl->x`/`bl->y`. `TestAOISquareBoundaryAtAreaSize` pins the edge
  and the corner and counts the 29×29 cells.
- **Entities carry the wire id ranges the fork reserves**: player = account id
  (`START_ACCOUNT_NUM` 2000000), mob = NPC id from `START_NPC_NUM` 110000000
  (`src/map/npc.hpp:245`), floor item from `MIN_FLOORITEM` 2
  (`src/map/map.hpp:76`).
- **Object type on the unit entry**: 0 `PC_TYPE` for a player, 5
  `NPC_MOB_TYPE` for a mob (`clif_bl_type`, `src/map/clif.cpp:345`). The mob
  entry is the same `packet_idle_unit` (0x09FF) the player entry is; the
  walking form is `packet_unit_walking` (0x09FD, sizeof 114). Both sizes were
  confirmed with a compiled `sizeof`/`offsetof` probe against the fork.
- **The fork's spawn tree has no `npc/pre-re/mobs/prontera.txt`.** Spawn
  scripts live in `npc/pre-re/mobs/fields/`, `dungeons/` and `citycleaners.txt`,
  named after the *region*; `fields/prontera.txt` covers `prt_fild00`..`prt_fild09`,
  not the town map. `citycleaners.txt` does carry `prontera,0,0 monster Wild
  Rose 1261,1`, so the shipped `config.yaml` serves `prontera` (start map, one
  mob) and `prt_fild08` (140 mobs from the field file), and `loadSpawns` logs a
  warning naming the files and maps when a served map gets nothing.
- **The start map is configured, not hardcoded.** `char.start_map/start_x/
  start_y` (default `prontera,156,191`) is where a new character is created.
  rAthena's own `start_point_pre` is `new_1-1,53,111`, but the shipped
  `db/pre-re/map_cache.dat` holds eight maps and no `new_1-1`, so that start
  lands a character on the one map where neither cell validation nor a spawn
  exists. The default therefore points at a cached, spawn-covered map; a
  deployment that wants the training ground sets the config and ships a cache
  compiled from GRF with `src/tool/mapcache.cpp`.
- **Spawn syntax is `monster` and `boss_monster` only.** The loader refuses
  every other command with `file:line`, because the fork's mob tree mixes spawn
  lines with `script` NPCs (niflheim, thor_v03, lhz_dun02) and a loose parser
  would spawn a partial world silently. `map,x,y` and `map,x,y,xs,ys` are
  accepted, as is `<id>,<count>,<delay1>`; `<delay2>`, the event, size and ai
  are accepted and ignored. `count` is bounded 1..1000 and a `delay1` under
  1000 ms falls back to 5000, both from `npc_parse_mob`
  (`src/map/npc.cpp:5277`, `:5283`).
- **Respawn default is 5000 ms**, `npc_parse_mob`'s own `delay = 5000`
  (`src/map/npc.cpp:5222`). `mob_respawn_time` (1000,
  `conf/battle/monster.conf:333`) is the floor a line's delay is checked
  against, not the default.
- **Drops come from `mob_db.yml`'s `Drops` table as of M6.** Every row rolls
  independently (`rnd() % 10000 >= drop_rate`, `src/map/mob.cpp:3335`), so a
  mob with a 7000/10000 Jellopy row drops one about 70% of the time and a
  second Poring that day drops two items. The table is capped at `MAX_MOB_DROP`
  10 rows and a 10000 rate (`src/map/mob.hpp:27`, `src/map/mob.cpp:2879`), the
  AegisName is resolved to an id at load (`data.Items.ByAegisName`), and
  `mob_getdroprate`'s LUK and renewal level modifiers are not applied. The M5
  `map.drop_item`/`drop_amount` keys survive as the fallback for a mob
  `mob_db.yml` does not know. The floor item expires after `flooritem_lifetime`
  (60000 ms, `conf/battle/drops.conf:14`).
- **Pickup is `CZ_ITEM_PICKUP` 0x0933 at this PACKETVER**, not the classic
  0x009F: that value is `clif_parse_UseItem`'s last registration here
  (`src/map/clif_packetdb.hpp:1205`), and 0x0933 is the last
  `clif_parse_TakeItem` (`:1631`). The distance check is
  `check_distance_bl(fitem, sd, 2)` (`pc_takeitem`), the answer is
  `ZC_ITEM_PICKUP_ACK` 0x0B41, and a refusal is result 6 — the value
  `clif_additem(sd,0,0,6)` uses because "the client REQUIRES a fail packet or
  you can no longer pick items" (`src/map/clif.cpp:12054`).
- **The inventory write goes through `persistence.Items.InsertInventory`**,
  injected as a closure: the shard holds no database handle. A failed insert
  leaves the item on the floor and answers the refusal.
- **The map role arrives at the character through the database**, where
  rAthena asks the char server over the inter-server socket. `CZ_ENTER` gives
  account id, char id, `login_id1` and sex; the role checks a live session in
  `internal/session` for `login_id1` and requires the character row's
  `account_id` to match, then saves the position and clears `online` on
  disconnect.
- **`Characters.Create` had one value too many** for its 31-column list, so
  every character creation failed with `Error 1136`. Found by the M4 e2e; the
  repository tests skipped because they need a live DSN.

### Combat (M6)

- **The fork's default build is RENEWAL; v1 implements the pre-renewal
  branches.** `src/config/renewal.hpp:24` does `#define RENEWAL` unless `PRERE`
  is defined, and `configure.ac:136` defaults `enable_prere="no"`, so a stock
  build of `third_party/rathenaThailand` is renewal. The plan of record and the
  Thai Classic target are pre-renewal, so every formula below takes the
  `#ifndef RENEWAL` branch and says so at the site. This is a **deliberate
  divergence from the fork's default build**, not an oversight: where the two
  differ the pre-re branch is the one that ships, and a reader comparing code to
  `battle.cpp` must read the `#else`/`#ifndef` side.
- **HIT and FLEE are `level+DEX` and `level+AGI`.** The familiar `+175`/`+100`
  constants live in `status_calc_misc`'s `#ifdef RENEWAL` block
  (`src/map/status.cpp:2640`); the `#else` branch is `stat += level + dex` and
  `stat += level + agi` (`:2704`, `:2708`). `internal/world/combat.go`'s
  `playerStats`/`mobStats` port the `#else` branch.
- **The hit roll starts at 80%.** `hitrate = 80` is the `#else` of
  `#ifdef RENEWAL` in `is_attack_hitting` (`src/map/battle.cpp:3236`), plus
  HIT − FLEE, clamped to `min_hitrate` 5 / `max_hitrate` 100
  (`battle.cpp:3312`, `conf/battle/battle.conf:78-79`). A renewal server starts
  at 0.
- **DEF reduction is the pre-renewal `#else` branch of
  `battle_calc_defense_reduction`** (`src/map/battle.cpp:4885`): `def1` capped
  at 100, damage × (100−def1)/100, minus the vitality defence, floored at 1 by
  `battle_min_damage` (`:3578`). The vitality defence is the player formula
  `[VIT*0.3] + rnd(0, [VIT²/150] − [VIT*0.3] − 1) + [VIT*0.5]`
  (`:4805`, `#ifndef RENEWAL`) or the mob formula
  `def2 + rnd(0, [def2/20]² − 1)` (`:4827`). The renewal branch is the
  `def1*4000/(4000+10*def1)` curve and is not implemented.
- **A pre-renewal critical ignores DEF and soft DEF, and carries no 1.4×
  factor.** `attack_ignores_def` returns true for a critical in its
  `#ifndef RENEWAL` head (`src/map/battle.cpp:3335`), so the defence reduction
  is skipped. The `*14/10` at `battle.cpp:2629-2632` and the `1.4f` block at
  `:5636-5650` are both `#ifdef RENEWAL`; pre-renewal a critical is
  `atkmax + batk` with no multiplier, and the only reason the number moves is
  that DEF is skipped. `resolveMelee` encodes exactly that.
- **A mob has no `batk` and no `cri`.** `battle.conf:13` sets
  `enable_baseatk: 0x9` = `BL_PC|BL_HOM` and `battle.conf:21` sets
  `enable_critical: 17` = `0x11` = `BL_PC|BL_MER` (`src/map/map.hpp:299-303`).
  `status_base_atk` returns 0 outside the mask (`src/map/status.cpp:2432`) and
  `status_calc_misc` zeroes `cri` outside it (`:2724`, `:2734`), so a `BL_MOB`
  attacker rolls `rnd(atkmin, atkmax)` alone and never crits;
  `mob_critical_rate: 100` (`battle.conf:24`) only scales a nonzero cri, so it
  never applies to a mob. A player keeps both (`BL_PC` is in both masks).
- **The weapon roll is `rnd(atkmin, atkmax) + batk`** (`src/map/battle.cpp:2515`,
  `:2625`). With no equipment a player's `atkmin = atkmax = DEX` (`:2569`) and
  `batk = STR + (STR/10)² + DEX/5 + LUK/5` (`src/map/status.cpp:2479`, the
  `BL_PC` arm of `status_base_atk`'s pre-re switch). **M7 fills the weapon half**
  with the equipped row's `Attack`: `atkMin = atkMax = DEX + weapon.Attack`,
  which is this tree's own choice — the fork's pre-re PC branch
  (`battle.cpp:2545-2557`) leaves atkmin at DEX and atkmax at the weapon's
  attack with no STR term.
- **Attack speed is `amotion`, and a player's is the fist's 500 ms minus
  `aspd_base*(4*AGI+DEX)/1000`** (`src/map/status.cpp:2404`, the `#ifndef
  RENEWAL_ASPD` branch; the fist base comes from `job_aspd.yml`). A mob's is
  `max(AttackDelay, AttackMotion)` (`src/map/mob.cpp:5441`, `:5617`), so a
  Poring's cadence is its 1872 ms AttackDelay, not its 672 ms motion. The
  shard gates the next attack on that value (`ud->attackabletime`,
  `src/map/unit.cpp:3005`). **M7 wires the player's real value**: the equipped
  weapon's `job_aspd.yml` base replaces the fist's 500 (`baseASPD`), and
  `ZC_STATUS`'s ASPD field is `2000 - amotion`.
- **Damage and death ride the existing packets.** `ZC_NOTIFY_ACT` 0x08C8
  carries the hit (type 0 damage, 10 critical, damage 0 for a miss), and
  `clif_damage` sends it with AREA, so both clients in the square see it. A
  death is `ZC_NOTIFY_VANISH` 0x0080 with type 1 (CLR_DEAD) — to the dying
  player's own client too, because `clif_clearunit_area` uses AREA for
  CLR_DEAD and AREA_WOS otherwise (`src/map/clif.cpp:977`). A mob's death then
  drops its loot and grants exp.
- **Experience is the mob's own `BaseExp`/`JobExp` for a single killer.**
  `mob_dead`'s share is `per = dmg/max_hp` clamped to 1
  (`src/map/mob.cpp:3180`), so one attacker gets the row's value:
  `apply_rate2(base_exp, 1, 1)` = `base_exp`. It arrives on
  `ZC_LONGLONGPAR_CHANGE` (`SP_BASEEXP` 1 / `SP_JOBEXP` 2). Party split,
  `SC_RICHMANKIM`, the first-attacker bonus and `RENEWAL_EXP`'s level penalty
  are not applied. **No level-up**: `job_exp.yml`'s next-level curve is loaded
  and sent as `SP_NEXTBASEEXP`/`SP_NEXTJOBEXP`, but crossing it does not raise
  the level yet — that is `pc_gainexp`'s reset block and a `job_stats.yml` HP
  re-read, which M8 takes with the script compiler.
- **A dead player stays dead until `CZ_RESTART` (0x00B2) type 0.**
  `clif_parse_Restart` (`src/map/clif.cpp:11859`) calls `pc_respawn`
  (`src/map/pc.cpp:9722`), which stands the character, restores its HP and
  warps it to the save point. v1 respawns it in place on the current map with
  full HP, answers `ZC_NPCACK_MAPMOVE` (0x0091) plus the stand entry, and
  and **respawns in place even when the save point is on another shard** (§6:
  the cross-shard redirect exists, but the restart path does not call it). A
  restart on a living character is refused, as the fork's `if (!pc_isdead)`
  does.
- **A mob fights back but does not chase.** `retaliate` re-arms a swing at the
  mob's `adelay` while the attacker stays in range, which is
  `mob_ai_sub_hard` → `unit_attack` → `unit_attack_timer` (`src/map/mob.cpp:2141`,
  `src/map/unit.cpp:3005`). A mob whose target steps out of range simply stops:
  the chase (`unit_walktobl`, `mob_ai_sub_hard`'s move branch) is not ported.
- **`runTimers` detaches its list before firing.** A timer callback that
  schedules another timer (a respawn, or a mob's re-armed attack) appended into
  the slice the compactor was rewriting, and the new timer was silently
  dropped. The fight test caught it; the fix is a two-list swap.
- **Not ported, deliberately.** Size modifiers (a player's
  `right_weapon.atkmods`, `src/map/status.cpp:4240`: no equipment in v1, so all
  100), the element table (`attr_fix.yml` is not loaded, and a neutral attacker
  against a neutral target is 100% anyway), race/class card bonuses, refine
  bonuses, masteries, the agi and vit penalties for being mobbed
  (`battle.cpp:3265`, `:4780`: they need a live attacker count), lucky dodge is
  ported (`flee2`, `battle.cpp:5427`), skills, statuses, chase, mob skills and
  the death penalty (`death_penalty_type: 1` in `conf/battle/exp.conf`).
- **The e2e's fight is one command.** `cmd/e2e` walks to the nearest mob, swings
  until it dies, and prints each damage packet, both sides' HP, the respawn, the
  drop and the exp. A level-1 Novice cannot beat a Poring before dying, so the
  loop also demonstrates death → `CZ_RESTART` → respawn live; the shipped run
  seeds the character so the kill lands on the first swing.

### Data

- **`db/pre-re/` is authoritative.** Thai Classic is non-renewal, so the
  pre-renewal formulas and data apply.
- **EXP rides `ZC_LONGLONGPAR_CHANGE`** (int64, `0x0ACB`), never the 32-bit
  `0x00B1`.
- **Reserved-word columns.** `int`, `rename` and `key` need back-quoting in
  MySQL.

---

## 5. Defects found and fixed

All three were real bugs in code that had tests, and all three are worth
remembering.

**1. Queued packets were dropped on close.** `internal/net`'s `Session.Close`
closed the connection while the write loop still owned it, so a refusal never
reached the client — the connection died with the packet still in the queue.
Under the stdlib server the write loop owned the connection and closed it after
the last flush; under gnet the same guarantee comes from the engine, which
flushes a connection's outbound buffer before it closes the socket
(`eventloop.close` in gnet), and from `OnTraffic` flushing the session queue
before it answers `gnet.Close`. The net package's own tests did not catch the
original bug; the char end-to-end did.

**2. The e2e tool wrote a length prefix on a fixed-size packet.** `CA_LOGIN`
is 55 bytes with no length field; adding one made the server close the
connection. The rule is in §4 above: client packets are fixed-size.

**3. The character-delete key was checked against the wrong thing.** The
check accepted the e-mail *or* any of three birthdate shapes, so it did not
follow the fork's `char_del_option`. Worse, an account with no birthdate
formatted to `0001-01-01`, and the `000101` shape was accepted — any account
could be deleted by typing a zero-ish key. The check now follows
`char_del_option` (the fork selects the birthdate), accepts only the
`YY-MM-DD` shape rAthena compares against, and refuses when the account has
no birthdate at all. The tests cover both modes
(`internal/char/char_test.go`).

---

## 6. Open items

| Item | Priority | Notes |
|---|---|---|
| Inventory + equipment leftovers (M7 closed) | Medium | Done: equip/unequip, `CZ_USE_ITEM` with `itemheal`, real weapon ATK, armour DEF1, `job_stats.yml` max weight, `job_exp.yml` next-level values, the full `ZC_STATUS`, the inventory/equipment list burst (`ZC_INVENTORY_START` + `0x0B09` stackable rows + `0x0B39` equippable rows + `ZC_INVENTORY_END`, sent before the stand entry, shared with the kafra window; `internal/world/itemlist.go`), and the pickup weight refusal (`ADDITEM_OVERWEIGHT` 2, `overWeight` in `internal/world/drops.go`). Open: `Item.Script` implements `itemheal` alone (`data.ParseHeal`) — every other usable effect waits for M8's script compiler and is marked `ponytail:` in `internal/data/data.go`; no zeny (`SP_ZENY`) movement. |
| Combat leftovers | Medium | Done: pre-renewal `attr_fix.yml` and `size_fix.yml` loaded in `internal/data/modifiers.go` and applied in `internal/world/attack.go` (`applyCombatModifiers`), plus `conf/battle/exp.conf` death EXP penalty (`death_penalty_type: 1`, `300`/10000 = 3% base/job, floored at 0) in `applyDeathExpPenalty`. Open: chase, card/race/refine bonuses, the mobbed agi/vit penalties, party exp split. |
| Level-up on exp gain | ✅ | `gainBaseExp`/`gainJobExp` in `internal/world/attack.go` run `pc_checkbaselevelup`/`pc_checkjoblevelup`: consume `job_exp.yml`'s requirement (looping across several levels per grant — the fork ships `multi_level_up: yes` with `multi_level_up_base: 0`, so the `next-1` overcarry cap never fires; `conf/battle/exp.conf:19-25`), add `statpoint.yml`'s delta, re-read `job_basepoints.yml`'s `BaseHp`/`BaseSp` via `status_calc_maxhp_pc`/`status_calc_maxsp_pc` (base × (1 + VIT/INT × 0.01), truncated), clamp current HP/SP, clamp a max-level total to `MAX_LEVEL_BASE_EXP` 99999999 / `MAX_LEVEL_JOB_EXP` 999999999 (`const.hpp:73-75`, `pc.cpp:8552/:8558`), send the fork's packet order (SP_STATUSPOINT, SP_BASELEVEL, SP_BASEEXP, SP_NEXTBASEEXP, recalculation diff, ZC_STATUS, full heal, `ZC_NOTIFY_EFFECT` 0 to the area; job level gets one skill point and effect 1). `MAX_EXP` is INT64_MAX at this PACKETVER. `LoadJobs` merges `job_basepoints.yml` the way `db/job_stats.yml` imports it; `LoadStatPoints` reads `statpoint.yml`. Open: no `BonusStats` job-level stat bonuses, no trait points, no `pc_baselevelchanged` unequip of over-level gear. |
| NPC script subset leftovers (M8) | Medium | Done: `mes/next/select/input/close/warp/storage`, the dialog state machine, the kafra window (open, move in, move out, close, count), same-shard warps, and the map-role gate that drops walk/attack/pickup/use/equip while a dialog is open (`pc_cant_act`). Open: no `if`/`switch`/labels, so a `select` cannot branch — the 1-based index is stored in `@menu` and the script continues linearly; `input` only takes a number (`ZC_OPEN_EDITDLG`), not a string (0x01D4); no `cutin`, `set`, `while`, shops, or `F_Kafra`; the inventory pane of the kafra window stays empty (M7's missing list packets); `warp` lines from `npc/pre-re/warps/` are not parsed; cross-shard warps are M9's and are wired (§1). |
| Cross-shard warp | ✅ | `internal/world/handoff.go`; see the M9 row in §1 and `TestHandoffReentersOnTheTargetShard` / `TestDialogWarpToAnotherShardRedirects` / `TestCrossShardRestartRedirectsAndRevives`. `CZ_RESTART` type 0 now redirects across shards with `Revive: true` (saving full HP at `SaveMap`), and respawns directly on `SaveMap` when on the same shard. Open: no inter-server socket, so the redirect is a straight handoff to the client rather than the fork's chrif round trip. |
| Kafra demo NPC | Low | The fork's own kafra (`npc/pre-re/kafras/kafras.txt` → `F_Kafra`, five arguments, menus) is past the M8 subset and is not parsed. `scripts/npc_demo.txt` carries a Guide and a Kafra in the shard's script form at `prt_fild08` 197..203,200, beside the compose stack's start cell, and `map.npc_files` names it. |
| Cross-shard redirect (M9) | ✅ | Done: `ZC_NPCACK_SERVERMOVE` 0x0AC7 (156 bytes, ip big-endian per `htonl`, port little-endian per `ntows(htons(…))`), resolved through `internal/zone`, driven by the script warp, proven by the two-shard compose e2e. The re-handoff credential is the login session record the login role already minted: `world.authenticate` accepts `CZ_ENTER` when `record.LoginID1 == enter.AuthCode`, which is true on every shard. No second ticket scheme. |
| `CA_LOGIN_PCBANG` / `CA_LOGIN_CHANNEL` | ✅ | Handled on the clear-text path (`handleLogin`/`loginRequest`): `CA_LOGIN_PCBANG` (0x0277, 84 bytes) is CA_LOGIN plus `ip[16]`/`mac[13]`, `CA_LOGIN_CHANNEL` (0x02B0, 85 bytes) adds `is_gravity`; the decoders validate each width and the tails travel unread, as `logclif_parse_reqauth_raw` does. |
| The delete trio | ✅ | `handleDeleteReserve` (`0x0827` → `0x0828`), `handleDeleteAccept` (`0x0829` → `0x082A`, re-sending the char list on success), and `handleDeleteCancel` (`0x082B` → `0x082C`) implemented in `internal/char/char.go` matching `src/char/char_clif.cpp:588-778` (with `PACKETVER_CHAR_DELETEDATE` relative delay seconds). Verified by `TestCharDeleteTrio`. |
| Character start items | ✅ | `char.start_items` (`1201,1,2:2301,1,16`, the fork's `char_athena.conf:125` pair) is seeded by `internal/char` on creation (`src/char/char.cpp:1518`), with the equip mask applied so the weapon is worn on entry. |
| `HC_ACK_CHARINFO_PER_PAGE` (`0x0B72`) | ✅ | `sendCharListPerPage` answers `CH_CHARLIST_REQ` (`0x09A1`) with `0x0B72` (the `PACKETVER_MAIN_NUM >= 20201007` opcode; pre-20201007 was `0x099D`), including the empty follow-up packet when `len(chars) == 3` (`chclif_mmo_send099d`, `src/char/char_clif.cpp:454-472`). Verified by `TestCharListReqAnswersPerPage`. |
| `char_del_option` is not configurable | ✅ | `char.delete_option` (`GOATHENA_CHAR_DELETE_OPTION`, 1 = email, 2 = birthdate, default 2) is validated in `internal/config` and wired to `char.Server.DeleteOption`. |
| `HC_NOTIFY_ACCESSIBLE_MAPNAME` / `CH_SELECT_ACCESSIBLE_MAPNAME` | ✅ | `0x0840` codec added and `0x0841` wired in `internal/char/char.go` (`handleSelectAccessibleMap`); refuses cleanly when no fallback map list is configured (`src/char/char_clif.cpp:992-995`). Verified by `TestSelectAccessibleMapRefused`. |
| Rename & slot move | ✅ | `CH_REQ_IS_VALID_CHARNAME` (`0x028D` → `0x028E`), `CH_REQ_CHANGE_CHARNAME` (`0x08FC` → `0x08FD`, resending the char list on success), and `CH_REQ_CHANGE_CHARACTER_SLOT` (`0x08D4` → `0x0B70`, transactional swap via `persistence.Characters.MoveSlot`, resending the char list on success) wired in `internal/char/char.go`. Verified by `TestCharRenameFlow` and `TestCharMoveSlot`. |
| GRF→map-cache compile tool | Medium | `db/pre-re/map_cache.dat` holds eight maps (alberta, izlude, morocc, prontera, prt_church, prt_fild05, prt_fild08, prt_in) and no training ground, so `new_1-1` (rAthena's `start_point_pre`) is unplayable until a cache is compiled from GRF with `third_party/rathenaThailand/src/tool/mapcache.cpp`. The default start is `prontera` for that reason; compile the cache before pointing `char.start_map` back at `new_1-1`. |
| Coverage gate | Low | Done in M10: `hack/coverage-gate.sh 60` over `internal/protocol`, `internal/data`, `internal/persistence`, wired into the CI integration job (`.github/workflows/ci.yml`). Green against the live stack: `internal/protocol` 74.5%, `internal/data` 81.2% and `internal/persistence` 77.9% all pass the 60% floor. |
| Map item-write child span opens after the frame span | ✅ | `startAsyncItemSpan` in `internal/world/world.go` opens `db.world.item_write` as a new root span on `context.WithoutCancel(ctx)` with a span link back to the originating `goathena.frame` span, so it never outlives its parent. |
| Plant / infinite defence | ✅ | `mobStats` reads `Modes["IgnoreMelee"]` (`MD_IGNOREMELEE`, `battle.cpp:2901`), and `resolveMelee` returns 1 damage on connecting hits (`battle_calc_attack_plant`, `battle.cpp:4951`), preserving misses and lucky dodges (`TestIgnoreMeleeTakesOneDamage`). |
| Cross-role trace propagation | ✅ | `session.Session.TraceParent` carries the W3C `traceparent` injected on login (`internal/auth/login.go`); `internal/char` (`db.char.list`, `db.char.load`) and `internal/world` (`db.world.char_load`) link their spans back to the login trace (`internal/platform/telemetry`). |
| k8s manifests never applied against a live API server | Low | Only an offline render (`kubectl kustomize deploy/k8s`) and a YAML syntax parse have run (`.github/workflows/ci.yml`), so server-side schema correctness — and the init-container/migration path — is unverified. The char Service also pins `clusterIP: 10.96.0.61`, which requires the cluster's service CIDR to contain the address; `deploy/k8s/README.md` documents the prerequisite and the two places to change (the Service's `clusterIP:` and login's `GOATHENA_AUTH_CHAR_SERVERS`). |
| beta.21 container image unpublished | Medium | `v0.1.0-beta.21` lacked a ghcr.io image because the token lacked `write:packages`. `Containerfile` now accepts `VERSION`, `COMMIT` and `BUILD_TIME` build args stamped into `internal/platform/telemetry` and exposed on `GET /version`. Previous betas' images carry tags `latest` and `0.1.0-beta.N` (no `v` prefix). |

---

## 7. Notes for the next session

- **The plan file is the source of truth**, not this document. Read it first.
- **The fork is the specification.** `third_party/rathenaThailand` is checked
  out and readable offline. Do not transcribe a wire value from memory — read
  it out of the source, and where the source is a table, generate from it the
  way `internal/protocol/gen` already does for the map opcode table.
- **Check the `#if` guards.** `src/common/packets.hpp` has version-conditional
  packet definitions, and `PACKETVER_RE` is *not* defined at 20250604, so
  the main-server branch is the live one. A packet's opcode value and body
  both change across those guards.
- **Three failed verify cycles on one issue → stop and hand back.** Do not
  keep retrying.
- **The sandbox denies compound shell commands** (`;`, `&&`, `|`), output
  redirection and command substitution. Run single commands.
- **`git push` needs the user's explicit go-ahead.** `git log`, `git show`,
  `git diff` and `git ls-files` are fine.
- The v1 history archive (`docs/history/2026-12-v1/`) was removed in
  `3e0010b` — it described the deleted prior tree and was not carried into
  this rebuild.

---

## 8. Commit ledger

| Commit | What |
|---|---|
| `c69ce95` | The rebuild: protocol kernel, persistence, game data, login role, char role, shared stores, arch rules |
| `55bf98f` | Ignore the e2e binary |
| `3e0010b` | Remove the v1 history archive |
| `a921c31` | Ignore `third_party/` |
| `f32ead9` | `docs/handoff.md`; fix the character-delete key check |
| this commit | M4: the map role (`internal/world`), the map wire packets, the config `map:` section, zone claims, and the `Characters.Create` column fix |
| `2854227` | M5: World: the shard goroutine, AOI grid, 20 ms tick, spawn parser, mob spawn/respawn, hardcoded drop, pickup into the inventory, and the map packets they need |
| this commit | M6: pre-renewal melee (`internal/world/combat.go`), the attack/cooldown/death/exp path (`attack.go`), `mob_db.yml` drops with real per-row rates, `CZ_RESTART` + `ZC_NPCACK_MAPMOVE` respawn, `ZC_NOTIFY_ACT` damage; evidence `go test -race ./...` and the e2e's `combat: you->mob hit 50` / `Poring died` / `drop item 909` / `base exp total 2` |
| this commit | M8: the `script` NPC parser and the seven-statement compiler (`internal/world/npc.go`), the dialog state machine and same-shard warp (`dialog.go`), the kafra window (`kafra.go`), the dialog/kafra wire packets (`internal/protocol/npc.go`), `map.npc_files`, the `pc_cant_act` gate, and `scripts/npc_demo.txt`; evidence `go test -race ./...` and the e2e's kafra and dialog legs |
| this commit | M9: the cross-shard handoff (`internal/world/handoff.go`), `ZC_NPCACK_SERVERMOVE` 0x0AC7 (`internal/protocol`), `Server.Zones` wired from `cmd/goathena/main.go`'s stores, `GOATHENA_MAP_MAPS`/`MAP_SPAWN_FILES`/`MAP_NPC_FILES` list overrides, and the `compose.shards.yml` two-shard overlay; evidence `go test -race ./...` and the e2e's `npc: shard move prontera.gat 156,191` → `redirect: second CZ_ENTER accepted, E2EHero at 156,191` |
| this commit | M5 follow-up, three M4 fixes: refuse `CZ_ENTER` with the fork's 0x006A instead of the uncalled 0x0074, fill the status window with `ZC_COUPLESTATUS` (and record the `ZC_STATUS` deferral), and spawn from the fork's region-named field scripts with an explicit empty-map warning; the AOI corner test now goes through the announce path |
| `b999d06` | M10: the per-connection net limits (`internal/net`: token-bucket flood control, pending-bytes cap, frame-only idle stamp; `net:` config section with `GOATHENA_NET_*` overrides), the `goathena.frame` span and the four Prometheus instruments (`internal/net/telemetry.go`) with role database child spans, the load generator (`cmd/loadgen`, `internal/loadgen`), the Kubernetes manifest set (`deploy/k8s/`), the `GOATHENA_ZONE_DEFAULT_IP`/`GOATHENA_ZONE_DEFAULT_PORT`/`GOATHENA_AUTH_CHAR_SERVERS` overrides, and the CI coverage gate (`hack/coverage-gate.sh 60`) plus offline manifest check; evidence `go test -race ./...`, `./hack/coverage-gate.sh 60` green — measured `internal/protocol` 74.5%, `internal/data` 81.2%, `internal/persistence` 77.9% — and loadgen on the compose stack: 50/50 sessions OK, login p95 65.071ms / char p95 10.122ms / map p95 17.522ms, `RESULT: PASS` exit 0 at `-budget-p95 500ms`, `RESULT: FAIL` exit 1 at 1ms |
| `a191d45` | CI fix after the M10 merge (PR #165): the two red jobs on `main` — the workflow's Ruby manifest check (`YAML.load_stream` takes one argument) and the lint job, where the action resolved golangci-lint v1.64.8 built with go1.24 and could not load the repo's v2 config under Go 1.27.4 (now `golangci/golangci-lint-action@v9.3.0` with `version: v2.15.0`) |
| `6cb57da` | Inventory and equipment lists: `ZC_INVENTORY_START` + `0x0B09` stackable rows + `0x0B39` equippable rows + `ZC_INVENTORY_END` before the stand entry, the kafra window on the same builder (`internal/world/itemlist.go`); corrected the equip-list opcode (0x0B39, not 0x0B0A) and `MAX_INVENTORY` (200); evidence `go test -race ./internal/protocol ./internal/world ./internal/loadgen`, `TestInventoryListOverTCP`, `TestItemListRowLayouts` |
| `1d6209d` | Level-up on exp gain: `gainBaseExp`/`gainJobExp` run `pc_checkbaselevelup`/`pc_checkjoblevelup` with the HP/SP re-read, stat points and the fork's packet order; `job_basepoints.yml` and `statpoint.yml` loaders; `MAX_EXP` is INT64_MAX; evidence `go test -race ./...`, `TestBaseLevelUpRereadsHPAndSP`, `TestJobLevelUpGrantsASkillPoint` |
| `22e375a` | Pickup weight refusal: `overWeight` answers `ADDITEM_OVERWEIGHT` 2 and leaves the item on the floor; evidence `TestPickupRefusedOverWeight` |
| `5d2d6db` | `CA_LOGIN_PCBANG` (0x0277) and `CA_LOGIN_CHANNEL` (0x02B0) on the clear-text path; evidence `TestLoginAcceptsPCBangAndChannel`, `TestDecodeRawLoginVariants` |
| `5140aed` | Level-up keeps overcarry exp (`multi_level_up: yes` is the shipped default, so the `next-1` cap never fires and one grant can raise several levels) and clamps a max-level total to `MAX_LEVEL_BASE_EXP` 99999999 / `MAX_LEVEL_JOB_EXP` 999999999; `maxBaseLevel` takes the tighter of `job_stats.yml` and `job_exp.yml` so Novice caps at 99 (`job_exp.yml:141`); evidence `TestBaseLevelUpKeepsOvercarryAcrossLevels`, `TestJobLevelUpKeepsOvercarryAcrossLevels`, `TestMaxLevelClampsExp` |
| `5324fd7` | `maxBaseLevel` takes the tighter of `job_stats.yml` (names no cap in pre-re) and `job_exp.yml`, so Novice caps at 99 and the max-level clamp is reachable; evidence `TestMaxLevelClampsExp` |
| `v0.1.0-beta.21` | Pre-release published 2026-12-14 from `main` at `872674b` (the M10 release, PR #164 + the CI fix PR #165), following the train `v0.1.0-beta.1`..`v0.1.0-beta.21`; annotated tag, tag message is the release note: https://github.com/bouroo/goAthena/releases/tag/v0.1.0-beta.21. The container image was NOT published — the build compiled cleanly linux/amd64 + linux/arm64 but the ghcr.io push was refused because the `gh` token's scopes are `admin:public_key, gist, read:org, repo` without `write:packages` (open item in §6) |
| this commit | Production-readiness hardening: fix `net` token-bucket refill (`whole*rate`) and decoded-frame-only idle stamp + clear empty pending buffer; link async `db.world.item_write` spans from new root via `startAsyncItemSpan`; propagate W3C `TraceParent` across login→char→map via `session.Session`; stamp `VERSION`/`COMMIT`/`BUILD_TIME` in `Containerfile` and expose `GET /version`; add `char.delete_option` (`GOATHENA_CHAR_DELETE_OPTION`); route cross-shard `CZ_RESTART` via `Handoff{Revive: true}` and same-shard cross-map respawn directly; enforce `MD_IGNOREMELEE` (`Modes.IgnoreMelee`) 1-damage plant defence rule. |
| this commit | Revise `README.md` (status, `rathenaThailand` compatibility & gaps, submodule/compose/two-shard setup, `/version`, `GOATHENA_CHAR_DELETE_OPTION`) and answer `CH_CHARLIST_REQ` (`0x09A1`) with `HC_ACK_CHARINFO_PER_PAGE` (`0x0B72`, fixing the stale `0x099D` reference in §4/§6, including the empty follow-up packet when `len(chars) == 3`). Verified live on the two-shard Compose stack with `third_party/rathenaThailand` checked out (`cmd/e2e -map2 127.0.0.1:5122` passed through cross-shard redirect; coverage gate `internal/protocol` 73.7%, `internal/data` 85.9%, `internal/persistence` 77.9%). |
| this commit | `roBrowserLegacy` + `rs-wsProxy` compatibility: implement the 3-step char delete trio (`0x0827`/`0x0829`/`0x082B` → `0x0828`/`0x082A`/`0x082C`), add map no-op handlers for `CZ_BLOCKING_PLAY_CANCEL` (`0x0447`), `CZ_PC_CASH_POINT_ITEMLIST` (`0x08C9`), and `CZ_PING_LIVE` (`0x0B1C`), add `compose.robrowser.yml` (`ghcr.io/bouroo/rs-wsProxy:latest` with allow-list and loopback-to-service redirects), and document the `ROConfig` + `PacketVersions.js` (`20211103` vs Thai Classic `20250604`) note in `README.md`. |
