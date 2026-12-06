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
| **M4** | Map role core: `:5121`, `CZ_ENTER` → `ZC_ACCEPT_ENTER`, init burst, movement | 📋 | not started |
| **M5** | World: entities, AOI, 50 Hz tick, spawns, drops, pickup | 📋 | not started |
| **M6** | Combat: pre-renewal melee, damage, death/respawn, exp | 📋 | not started |
| **M7** | Inventory + equipment: containers, itemdb effects, zeny | 📋 | not started |
| **M8** | NPC script subset: compiler, dialog packets, kafra, warps | 📋 | not started |
| **M9** | Shard redirect + zone directory, cross-shard handoff | 🟡 partial | `internal/zone` resolves map → endpoint and the char role uses it; nothing moves a client *between* shards |
| **M10** | Hardening + cloud: OTel spans, loadgen, k8s manifests, security pass | 📋 | Prometheus `/metrics` and the OTel setup exist; the rest is not started |
| **M11** | PostgreSQL lane (optional, post-v1) | 📋 | out of v1 scope |

M9 is partial because the zone directory is real and the char role hands the
client a map endpoint through it, but the client-facing redirect is not wired.

---

## 2. The tree

```
cmd/goathena        serve + migrate; the composition root
cmd/healthcheck     container/orchestrator probe
cmd/e2e             manual login→char drive against a running server
internal/protocol   opcode tables, frame codec, packet bodies  (pure, no I/O)
internal/net        TCP listeners, per-role framing, write queue
internal/auth       login role
internal/char       char role
internal/session    login↔char handoff (memory or Valkey)
internal/zone       map name → map-server endpoint
internal/persistence  legacy schema, migrator, repositories
internal/data       rAthena YAML databases
internal/mapcache   db/pre-re/map_cache.dat reader
internal/platform   logging, health registry, OpenTelemetry
internal/arch       the dependency rules, as a test
internal/config     config file + GOATHENA_* env overrides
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

go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -user e2e -pass secret
```

Expected output: a salt, `accepted: account … login ids …/… sex 1`, the slot
layout, and the character count.

Service-backed tests need live dependencies:

```sh
GOATHENA_TEST_DSN='…' GOATHENA_TEST_VALKEY='127.0.0.1:6379' go test ./...
```

---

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
| `HC_ACK_CHARINFO_PER_PAGE` | `0x099D` | the paged char list |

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
The write loop now owns the connection and closes it after the last flush
(`internal/net/server.go`). The net package's own tests did not catch this;
the char end-to-end did.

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
| Map role `:5121` (M4) | High | The next milestone. `CZ_ENTER` → `ZC_ACCEPT_ENTER`, the init burst (stats, inventory, equipment, skills), movement, sit/stand. The char role already hands the client a map endpoint, so the map listener is the missing half of that handshake. |
| World, combat, inventory (M5–M7) | High | In plan order. The plan's effort note: the script VM, skills and combat dominate — the protocol work is small. |
| NPC script subset (M8) | Medium | The plan's v1 script subset is deliberately strict: `mes/next/select/input/close/warp`. The fork's `script.cpp` is ~29k LOC; the v1 subset must not grow into it. |
| Cross-shard redirect (M9) | Medium | `internal/zone` resolves map → endpoint and the char role uses it. The client-facing redirect and the session re-handoff are not wired. |
| `CA_LOGIN_PCBANG` / `CA_LOGIN_CHANNEL` | Medium | Both are in the opcode table (`0x0277`, `0x02B0`) but the login role does not handle them. Their bodies are the `CA_LOGIN` shape plus `ip[16]`/`mac[13]` (and `is_gravity` for the channel variant), so the clear-text path can be extended to cover them. |
| The delete trio | Medium | rAthena's char-delete is a three-packet exchange (`0x0827` → `0x0829` → `0x082B`) *and* a single-shot `CH_DELETE_CHAR` (`0x01FB`). The char role implements only the single-shot path; the trio is not handled. |
| Character start items | Medium | rAthena inserts the job's start items into `inventory` on creation (`src/char/char.cpp:1518`). `internal/char` creates the row without them, so a new character starts empty-handed. |
| `HC_ACK_CHARINFO_PER_PAGE` (`0x099D`) | Medium | The paged character list (`CH_CHARLIST_REQ` → `0x099D`) is not implemented; the char role answers with the full `HC_ACCEPT_ENTER` list only. |
| `char_del_option` is not configurable | Low | The char role honours `Server.DeleteOption`, but nothing sets it from the configuration; the fork's `char_athena.conf` value (2, the birthdate) is the default. |
| `HC_NOTIFY_ACCESSIBLE_MAPNAME` | Low | rAthena lets the player pick a map when the character's own map has no server (`src/char/char_clif.cpp:1093`). The char role refuses instead. |
| Rename | Low | `CH_REQ_IS_VALID_CHARNAME` (`0x028D`) and `CH_REQ_CHANGE_CHARNAME` (`0x08FC`) are not implemented. |
| Zone registration | Low | A map shard is meant to register the maps it serves in the shared store (`zone.Directory.Register`). No map role exists yet to call it. |
| GRF→map-cache compile tool | Low | The fork ships `db/pre-re/map_cache.dat` and `internal/mapcache` reads it, so the tool is optional. `third_party/rathenaThailand/src/tool/mapcache.cpp` is the reference if it is ever needed. |
| Coverage gate | Low | The old handoff had a 60% floor. The rebuilt tree has no coverage gate yet. |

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
| this commit | `docs/handoff.md`; fix the character-delete key check |
