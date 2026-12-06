# goAthena — Handoff Ledger

> Living project ledger, anchored to executable evidence (commit refs, file paths,
> gate exit codes). Companion to `docs/roadmap.md`: the roadmap is the plan of
> record; this file is the state of play and the work queue.

## 0. Conventions

- **Status:** ✅ done — verified end-to-end, L1 + L2 + (where applicable) L3 green, pushed; 🟡 partial — first slice landed, remainder listed; 📋 planned — not started.
- **M-prefix** = milestone scope (roadmap §5); **P-prefix** = phase (P0, P-scale, P-hard).
- **Push cadence** — each milestone ships on its own commit series on `develop`, rebased onto `origin/develop`, then `git push origin develop`.
- **Release cadence** — publish (CD: image build + trivy gate) fires only for `v*` tags whose commit is reachable from `origin/main`; the cd.yml guard job refuses anything else. To release: merge `develop` → `main`, then tag there.
- **Hard stop** — three failed verify cycles on the same item → stop and escalate.

## 1. Verifier gates (every phase)
| Gate | Tool | Pass criterion |
|---|---|---|
| L1 static | `task fmt-check` (gofumpt + goimports) + `task lint` (golangci-lint v2, pinned to the Go toolchain — see ci.yml) | 0 issues |
| L1 vet | `task vet` (`go vet ./...`) across tagless + `-tags=unit` + `-tags=integration` | clean |
| L1 scan-vuln | `task scan-vuln` (govulncheck — reachable call paths only) | 0 reachable |
| L1 scan-sec | `task scan-sec` (gosec minus the golangci-adjudicated rule classes — see the Taskfile target) | 0 findings |
| L2 runtime | `task test-unit` (`go test -race -tags=unit ./internal/... ./pkg/...`) | all green; ≥60% coverage |
| L3 integration | `task test-integration` (`go test -race -tags=integration ./...`) — testcontainers MariaDB/Postgres + live gnet gateway TCP suites | all green |
| L3 architecture | `arch_test.go` walks | intra-module direction enforced |

All of L1 + L2 + L3 run in the pre-push hook (`.githook`, `GATE_SKIP=<names>` to override) and in CI; the same `task` targets back both so they cannot drift.

## 2. Milestone ledger

### M0 — Scaffold
| Item | Evidence | Status |
|---|---|---|
| Binary `cmd/goathena` boots | `go build ./...` green | ✅ |
| `/healthz` + `/readyz` | `internal/app/app.go` route handlers | ✅ |
| Migrations apply | `internal/infrastructure/db/migrations` | ✅ |
| Arch boundaries enforced | `internal/app/arch_test.go` + depguard | ✅ |
| `compose.yml` runs full stack | compose + Containerfile live | ✅ |

**Gaps:** none observed. Audit walk on first pass.

### M1 — Account / Login
| Item | Evidence | Status |
|---|---|---|
| `:6900` login listener | `gateway/app/login.go` (221 LOC) | ✅ |
| Old-login handshake v55 | `gateway/app/login_integration_test.go` (132 LOC) | ✅ |
| Account auth + session keys | `modules/account/app/service.go` | ✅ |
| gnet TCP listener wired | `cmd/goathena/...` | ✅ |
| Panic-recovery hardened | `gateway/app/recover.go` + `shared/safe` (00af9aa) | ✅ |

**Gaps:** `account/app/md5.go` only 10 LOC — confirm auth math matches rAthena.

### M2 — Character
| Item | Evidence | Status |
|---|---|---|
| Char CRUD | `character/app/service.go` (186 LOC) | ✅ |
| Char-select handshake | `gateway/app/char.go` (568 LOC) | ✅ |
| Session handoff via Valkey | `character/infra/valkey_session.go` | ✅ |
| Char TCP `:6121` | `gateway/app/char.go` | ✅ |
| Char deletion trio | commit `943373c` | ✅ |
| Reserve/accept/cancel e2e | `char_integration_test.go` | ✅ |
| GORM reserved-word handling | `gorm_integration_test.go` (commit `1e59f43`) | ✅ |

**Gaps:** none observed.

### M3 — World core
| Item | Evidence | Status |
|---|---|---|
| Entity lifecycle | `world/app/world.go` (1097 LOC) | ✅ |
| AOI grid | `pkg/ro/aoi` | ✅ |
| 50 Hz tick loop | `world/app/world.go` + `app.go` tick | ✅ |
| Map-enter handshake | `gateway/app/map.go` + `world.go` EnterMap | ✅ |
| Map TCP `:5121` | `gateway/app/map.go` (964 LOC) | ✅ |
| Vital regen on tick | commit `ab2c0ae` | ✅ |
| Periodic checkpoint | commit `b2136a4` + `StartCheckpoint` | ✅ |
| Checkpoint panic-recovery | 00af9aa | ✅ |

**Gaps:** none observed.

### M4 — Gateway ingress
| Item | Evidence | Status |
|---|---|---|
| Table-driven dispatch | `gateway/app/dispatch.go` (1812 LOC) | ✅ |
| CZ_ENTER / LoadEndAck | dispatch + map.go | ✅ |
| Movement | `gateway/app/dispatch.go` + `world.go` Move | ✅ |
| Variable-length dispatch | commit `d257fd5` | ✅ |
| Reactor panic-recovery | 00af9aa | ✅ |

**Gaps:** walk `dispatch.go` for verbs not yet implemented.

### M5 — Inventory
| Item | Evidence | Status |
|---|---|---|
| Item-container aggregate | `inventory/domain/item.go` + `app/service.go` (55 LOC) | ✅ |
| LoadEndAck init burst | commit `c03a781` (init burst populated) | ✅ |
| Inventory GORM persistence | `inventory/infra/gorm.go` | ✅ |
| Inventory GORM e2e | `gorm_integration_test.go` | ✅ |
| Bag-grid re-sync after shop | commit `f14f435` | ✅ |
| Equipment system | commit `ea8c61f` + `world/app/equip.go` (157 LOC) | ✅ |

**Gaps:** storage/warehouse **not yet wired** — tracked under M9.

### M6 — Spawn / drops
| Item | Evidence | Status |
|---|---|---|
| Mob spawn | `world/app/spawn.go` (278 LOC) | ✅ |
| Floor items | `world/domain/flooritem.go` | ✅ |
| Drops on death | `world/app/combat.go` | ✅ |
| CZ_ITEM_PICKUP | `gateway/app/dispatch.go` | ✅ |
| Pickup vanish + loot sweep + respawn appear | commit `6969495` | ✅ |
| Mob respawn timer | `spawn.go` scheduleRespawn | ✅ |
| Mob respawn panic-recovery | 00af9aa | ✅ |

**Gaps:** none observed.

### M7 — Combat
| Item | Evidence | Status |
|---|---|---|
| CombatService | `world/app/combat.go` (295 LOC) | ✅ |
| Melee NormalMelee pre-re | `pkg/ro/combat` | ✅ |
| CZ_ACTION_REQUEST | dispatch + combat.go | ✅ |
| HP reduction | combat service | ✅ |
| Element/size/crit/miss modifiers | commit `881f61e` + `pkg/ro/combat` | ✅ |
| Combat depth GORM isolation | commit `881f61e` | ✅ |
| Mob AI / mob→player combat | commit `cd8d09d` + `mobai.go` (356 LOC) | ✅ |
| Player death + respawn at save point | commit `26d82b8` | ✅ |
| Vital-state persistence | commit `33cf878` | ✅ |
| CZ_RESTART respawn button | commit `e0d326f` | ✅ |
| EXP-on-kill reward | commit `75d0971` | ✅ |
| Leveling | commit `f465d49` + `leveling.go` (156 LOC) | ✅ |
| Stat-point allocation | commit `5d09740` | ✅ |
| Skill-point spend | commit `eb3217b` | ✅ |

**Gaps:** range/magic skills (M10 future).

### M8 — Economy
| Item | Evidence | Status |
|---|---|---|
| Zeny value object | `economy/domain/zeny.go` (51 LOC) | ✅ |
| EconomyService | `economy/app/service.go` (101 LOC) | ✅ |
| DeductZeny / CreditZeny | service.go | ✅ |
| GetZeny read-only path | service.go | ✅ |
| L1+L2 unit tests | service_test.go (115 LOC) + zeny_test.go (57 LOC) | ✅ |

**Remaining:** none — the **transaction log + audit ledger** is done in commit `8c87e57`: `economy_domain.ZenyTransaction` (account, amount, reason, peer_char, map, ts) appended on every deduct/credit (one row per movement); `LedgerRepository` port + GORM impl over a `zeny_ledger` table (migration `000005_zeny_ledger`); ops query ports (`ListByChar`, `SumByChar`); shop and trade wired with reason-tagged variants (`ReasonShopBuy`, `ReasonShopSell`, `ReasonTrade` + peer char).

### M9 — Commerce
| Item | Evidence | Status |
|---|---|---|
| Shop service (Buy/Sell) | `commerce/shop/app/service.go` (95 LOC) | ✅ |
| Shop catalog registry | `commerce/shop/domain/shop.go` | ✅ |
| Dev seed catalog | `commerce/shop/seed.go` | ✅ |
| Catalog populates from NPC shop scripts | commit `1403e6a` | ✅ |
| Shop + zeny + inventory integration | L1+L2 green | ✅ |
| Trade (P2P) state machine | commit `0bca8d3` + `world/app/trade.go` (495 LOC) | ✅ |
| Trade opcodes wired | `gateway/app/dispatch.go` | ✅ |
| Trade e2e | `world/app/trade_test.go` (565 LOC) | ✅ |
| Bag-grid re-sync after shop | commit `f14f435` | ✅ |

**Remaining:**

- **Vending** — player-owned vending machines: open shop, list items, browse, buy. rAthena opcodes: `CZ_OPEN_VENDING`, `CZ_VENDOR_*`, `ZC_PC_PURCHASE_ITEMLIST*`. Needs a `vending` bounded sub-context with a `VendingService`, a `VendingRepository` (ephemeral listings), and stock/inventory binding. Substantial.
- **Storage (warehouse)** — done: first slice `1a2b848`, gateway wiring `c33c242`. Guild storage remains deferred to M11.

**Storage first slice** — commit `1a2b848`:

- `commerce/storage/domain.StorageItem` + `StorageRepository` port (account-keyed, `MAX_STORAGE` ceiling at rAthena floor of 600).
- `commerce/storage/infra/{memory,gorm}.go` — stackables merge into an existing same-NameID row, equipment always inserts, merge-or-insert inside one transaction.
- Migration `000006_storage.{up,down}.sql` for MariaDB and Postgres (rAthena schema verbatim); `app.StorageService` + memory-repo unit tests (Add/Remove/Stacking/Equipment/StorageFull/Insufficient/InvalidAmount) + GORM integration test over the shared testdb harness.
- composition.go registers the module; the storage service resolves from the DI injector at boot.

**Storage second slice (gateway wiring)** — commit `c33c242`:

- `pkg/ro/packet/storage.go` — codecs for `CZ_REQ_OPENSTORE2` (0x07e4), `CZ_CLOSE_STORE` (0x07e5), `CZ_MOVE_ITEM_TO_STORE2` (0x07e6), `CZ_MOVE_ITEM_TO_BODY2` (0x07e7), `ZC_STORE_NORMALITEMLIST` (0x07e9), `ZC_STORE_EQUIPMENTITEMLIST` (0x07ea), `ZC_STOREITEMLISTRESULT` (0x07eb). `ZC_ACCEPT_ENTER2` (0x07e3) header is defined but not emitted — the init lists carry everything the client needs.
- `world/app/storage.go` — cross-context orchestrator: bag↔warehouse moves with distinct sentinels (ErrStorageIndexOutOfRange / ErrStorageEquipped / ErrStorageInsufficient / ErrStorageRowMissing / ErrStorageFull) mapped to a ZC_STOREITEMLISTRESULT byte without string parsing; `world/app/storage_test.go` adds 9 orchestrator tests.
- `gateway/app/dispatch.go` — 4 handlers (handleReqOpenStore2, handleCloseStore, handleMoveItemToStore2, handleMoveItemToBody2) + writeStorageLists + writeStorageItemListResult; dispatch table registers the four CZ opcodes at their fixed sizes.
- `gateway/app/map.go` SetStorage setter is nil-tolerant; `gateway/di.go` wires it via the optional-resolve helper; `world/di.go` registers StorageService alongside TradeService. L1+L2 green.

### M10 — Content (script VM)
| Item | Evidence | Status |
|---|---|---|
| Script kernel (lexer/parser/compiler/VM) | `pkg/ro/script` (6,075 LOC across 19 files) | ✅ |
| Dialog builtins (mes/next/close/menu/input) | `pkg/ro/script/builtins.go` (232 LOC) | ✅ |
| Dialog bridge to gateway | `content/app/engine.go` (285 LOC) | ✅ |
| NPC click → ZC_SAY_DIALOG2 etc. | `gateway/app/map.go` + content engine | ✅ |
| L1+L2 + L3 dialog e2e | engine_test.go (251 LOC) + integration | ✅ |
| Item-use script verbs | commit `de38b74` (usable-item verb) | ✅ partial — flat heal + consume, no item-script exec |
| NPC script corpus seeding | commit `117a191` + `world/app/seed.go` (186 LOC) | ✅ |
| Shops from NPC scripts | commit `1403e6a` | ✅ |
| Warp portals from corpus | commit `8923241` | ✅ |
| Script-VM panic-recovery | 00af9aa | ✅ |
| Rung B quest engine | commit `b7f8ab7` (persistent NPC vars) | ✅ |
| Rung C misc verbs | `heal`/`announce`/`mapannounce`/`getiteminfo` + `script/constants.go` (this commit) | ✅ |

**Remaining (the bulk):** full rAthena `script.cpp` coverage — the 29k LOC C++ VM carries roughly 600 builtins; 21 are implemented: `mes`, `next`, `close`, `close2`, `end`, `set`, `warp`, `percentheal`, `select`, `prompt`, `menu`, `input`, `getitem`, `getitem2`, `delitem`, `countitem`, `equip`, `unequip`, `getvariableofnpc`, `setquestvar`, plus Rung C's `heal`, `announce`, `mapannounce`, `getiteminfo`. Item-script Rung A landed in commit `556a8ee`. Rungs D (monster/event scripts) and E (operator primitives) are deferred, one commit each. `bonus`/`sc_start`/`sc_end` were dropped from Rung C: both need subsystems that do not exist yet (a persistent stat-bonus aggregate over equipped items, and a status-effect registry with tick/expiry), so they are their own rungs.

**Scope ladder** (each rung is a commit; shipped as far as time + L2 permits):

1. **Rung A — Item scripts** (`getitem`, `delitem`, `countitem`, `equip`, `unequip`, `getitem2`): bridge the inventory port into the script VM. Ships a usable corpus subset.
2. **Rung B — Quest engine** (`set`, `if`, `getvariableofnpc`, quest-state storage): persistent NPC variables per player, kills counter, reward scripts.
3. **Rung C — Misc verbs** (`announce`, `mapannounce`, `getiteminfo`, `bonus`, `sc_start`, `sc_end`, `heal`).
4. **Rung D — Monster/Account scripts**: NPC event blocks (`OnMyMobDead`, `OnInit`, `OnTouch`, `OnWhisperGlobal`); structural.
5. **Rung E — Operator primitives** (`getgmlevel`, `warp` variants, `pvpon`/`pvpoff`, `setmapflag`, `removemapflag`).

**Rung B — Quest engine — done in commit `b7f8ab7`:**

- `internal/modules/content/quest/{domain,app,infra}` new bounded context. `QuestVar` mirrors the rAthena `quest` table (sql-files/main.sql quest.sql), keyed `(char_id, npc_name, var_name)`. `QuestService` exposes `GetVar / SetVar / GetVarOfNPC / ListByChar`, validating name length against the migration VARCHAR bounds (24 / 32 bytes) and coercing decimal↔int64 at the boundary.
- Migration `000007_quest_vars.{up,down}.sql` for MariaDB and Postgres; GORM upsert via `clause.OnConflict` (ON CONFLICT DO UPDATE / ON DUPLICATE KEY UPDATE), last-writer-wins as rAthena's quest table.
- `pkg/ro/script/builtins.go` — `getvariableofnpc(npcName, varName)` reads another NPC's persistent variable for the dialog's player (rAthena script.cpp `buildin_getvariableofnpc`); `setquestvar(npcName, varName, value)` persists with explicit NPC scope (rAthena's `set` has implicit mirrors; this exposes persistence so the author is never surprised by a DB write).
- `script.Host` gains `GetQuestVar / SetQuestVar`, implemented by `ScriptHost` over the content-domain `ScriptQuest` port (DI-resolved, nil-tolerant). `pkg/ro/script/vm_test.go` FakeHost gains `questVars` + `questSetErr`; 3 new VM tests cover the two builtins and short-arg safety. L1+L2 green.

**Rung C (this commit)** — the verbs content authors use outside dialogs: `heal`, `announce`, `mapannounce`, `getiteminfo`, plus the script-constant table they and every future builtin need.

- `pkg/ro/script/constants.go` — compile-time constant table resolved by the compiler (rAthena resolves constants while parsing, script.cpp:2315 `script_get_constant`; names match case-insensitively like rAthena's `add_str`/`strcasecmp` table). Without it `bc_map`/`ITEMINFO_TYPE` compiled to a variable read answering 0. Scoped to the constants implemented builtins take (`BC_*`, `ITEMINFO_*`, `IT_*`, `FW_*`); upstream-shaped when breadth matters.
- `heal(hp, sp)` — absolute restore via `world.AddVitals`, clamped to [0, max] (rAthena `status_heal`, script.cpp:6007); the int64 saturates to int32 (rAthena `cap_value(hhp, INT_MIN, INT_MAX)`), so an overflow cannot wrap into damage.
- `announce(text, flag)` / `mapannounce(map, text, flag)` — audience resolved in `world` (it owns the entity registry and AOI grids) over the `BC_*` target bits `BC_SELF`/`BC_MAP`/`BC_AREA`/`BC_ALL`, with `BC_NPC` choosing the NPC as source instead of the dialog's player (rAthena script.cpp:11957 / :12028). `world.OnAnnounce` hands recipient char ids to the gateway, which encodes one `ZC_BROADCAST` per live connection — content never touches connections.
- `ZC_BROADCAST` (0x009a) codec `[2:cmd][2:packetLength][prefix+text+NUL]`; the colour has no wire field — `clif_broadcast` (clif.cpp:6725) prefixes `blue` (BC_BLUE) or `ssss` (BC_WOE), which the encoder reproduces, and an empty message writes no frame (clif.cpp:6728). Packet DB 149 → **150**.
- `getiteminfo(item, code)` — `item` is a numeric name id or an AegisName (rAthena dispatches on the argument type, script.cpp:14766). Columns come from the new `itemdb.ItemEntry.Info` (+ `Info*` codes), answering the YAML scalars and rAthena's load-time defaults: Sell = Buy/2 (itemdb.cpp:1188), EquipLevelMax = MAX_LEVEL, Gender = SEX_BOTH, and the W_*/AMMO_*/CARD_* subtype resolution (itemdb.cpp:165-190). Unknown item or column answers -1; `ITEMINFO_AEGISNAME` is the one string column.
- Evidence: kernel builtin tests in `pkg/ro/script/vm_test.go`, itemdb column tests, content-adapter tests, world audience tests (`announce_test.go`: self/map/area/all + non-PC anchor + unknown map + flat heal clamp), and L3 over real TCP (`TestMap_AnnounceReachesClient`, `..._BluePrefixReachesClient`, `..._AnnounceMapReachesMapOnly`). L1 (fmt/lint/vet/scans) + L2 (race) green.---

### M11 — Social
| Item | Evidence | Status |
|---|---|---|
| ChatService (whisper + public) | `social/app/chat.go` + `gateway/app/chat.go` (323 LOC) | ✅ |
| PlayerDirectory port | `social/domain/chat.go` | ✅ |
| CZ_GLOBAL_MESSAGE / ZC_NOTIFY_CHAT | commit `e3e46fc` | ✅ |
| CZ_WHISPER routing | commit `159e483` | ✅ |
| CZ_GETCHARNAMEREQUEST | commit `70f336b` | ✅ |
| Whisper ignore list | commit `1337f89` | ✅ |
| Friend list (add/reply/remove + online toggles) | `social/friend/*` + `gateway/app/friend.go` + migration `000009_friend` | ✅ |
| Party | `social/party/*` + `gateway/app/party.go` + migration `000008_party` | ✅ |
| Guild (create/invite/reply/leave/ban/break/chat + menuinterface, LoadEndAck burst) | `pkg/ro/packet/guild.go` + `social/guild/*` + `gateway/app/guild.go` + migration `000010_guild` | ✅ |
| Mail (RODEX: send with zeny/item attachments, inbox, read, delete, collect, recipient check) | `pkg/ro/packet/mail.go` + `social/mail/*` + `gateway/app/mail.go` + migration `000011_mail` | ✅ |

**Remaining:** none for the M11 core.

**Plan in this session:** ✅ shipped — party end-to-end (`51e26f8`), friend list end-to-end (`06fb692`), guild first slice (`767c283`), mail end-to-end (`375aa87`). Guild deferred: alliances, positions/skills, exp donation, emblem, storage (needs M9 guild storage). Mail deferred: account/returned inbox tabs + expiry cron, random options/enchantgrade on attachment rows (upgrades with the inventory row-preserving insert).

### M12 — Transit
| Item | Evidence | Status |
|---|---|---|
| Warp in-zone (SetPosition + LeaveMap) | `transit/app/service.go` (42 LOC) | ✅ |
| Warp portals from corpus | commit `8923241` | ✅ |
| ZC_NPCACK_MAPMOVE wire | gateway dispatch | ✅ |

**Remaining:** **remote cross-zone handshake**. v0 slice landed (`67b4979`): a `transit/domain.MapDirectory` port (`Resolve` map → `Zone{IPv4, Port}`) with the single-zone `LocalDirectory` in production wiring (`transit.RegisterMapDirectory`); a `ZC_NPCACK_SERVERMOVE` (0x0ac7, 156B, `PACKET_ZC_NPCACK_SERVERMOVE` at PACKETVER ≥ 20170315 — the earlier "ZC_NOTIFY_TRANSFER" guess has no rAthena counterpart) codec + packet-DB entry; gateway/content warp paths branch local-vs-remote on the resolved zone: remote persists the destination, `WorldService.LeaveRemoteZone` tears the player out of this zone (offline row stamped at the destination cell so the remote zone's `EnterMap` loads it), and the client is redirected to the zone ip:port. A separate `Handoff` token port adds no security over the shared Valkey session already checked by CZ_ENTER (`GetSession`+`LoginID1`); M13 drops in a fleet directory and keeps the client-side seam unchanged.

1. ~~A `MapDirectory` port (name → instance addr).~~ ✅ v0 this commit
2. ~~A `Handoff` port~~ — skipped: the shared Valkey session is the cross-zone client credential (same check as same-zone CZ_ENTER).
3. ~~Wire the CZ_ENTER/warp path to resolve map → (zone, addr).~~ ✅ gateway `relocateThroughPortal` + content `ScriptHost.Warp`.
4. `Agones` fleet directory providing remote addresses — M13.

### M13 — Scale-out (NATS + Agones)
| Item | Evidence | Status |
|---|---|---|
| NATS in compose | `compose.yml` sidecar | ✅ partial — sidecar present; binary dials on demand (`natsinfra.New`) |
| Subject naming convention | `economy/remote` (`goathena.<module>.v<wire>.<verb>`) | ✅ v0 taxonomy |
| Versioned schema for events | subject `v0` suffix = wire-version contract (add field = compatible; remove/retype = bump verb) | ✅ |
| One module extracted as NATS service | economy: `economy.Service` interface + `remote.Proxy`/`remote.Server` + `goathena serve-economy` host | ✅ first extraction |
| Agones Fleet manifests | `deploy/k3s/base/zone-fleet.yaml` + `deploy/k3s/base/single/gameserver.yaml` + `transit/agones/fleet_manifest_test.go` | ✅ — two-Fleet manifest (prontera/geffen map sets) + single-shard GameServer; `Dynamic` port policy (Agones picks an open host port and the shard advertises it; `Static` pinned the host port to one shard per node); `self_name` from the pod label `agones.dev/gameserver` via the downward API; probes on `/healthz`+`/readyz`. The test decodes each document with the Agones API's own YAML decoder and runs `Validate` + `ApplyDefaults`, asserting the `game` port name, port policy and `goathena.dev/maps` annotation (it caught the missing `spec.strategy.type` and the policy regression). Manifests live under `deploy/k3s/`, the tree actually applied; the older `deploy/agones/` tree was removed rather than left to drift. |
| Fleet `MapDirectory` | `transit/agones` + `transit/static` | ✅ — `zone.directory.mode` `local\|agones\|static`; agones resolves Ready GameServers (maps CSV annotation `goathena.dev/maps` or `goathena.dev/map-<name>` labels, `game` port) via in-cluster creds or KUBECONFIG (Swarm path); static parses the `routes` map→host:port; fatal boot error on non-local dial failure |
| Fleet cross-node admission | ✅ done | The shard advertises the address Agones assigned. `internal/infrastructure/agones/allocation.go` reads the allocation from the sidecar (`GetGameServer`) at boot — node address and assigned host port — and `gateway.MapEndpointResolver` carries it into the char server's handshake. `Dynamic` policy lets a node carry several shards. The advertised address is runtime state: the pod IP is assigned after the manifest is written, so no env var can express it. |
| Tier 2 — small self-hosted fleet | `deploy/tier2/compose.yml` + `scripts/verify-tier2.sh` + `cmd/charselect` | ✅ — two goathena nodes over one shared Postgres/Valkey/NATS, each serving a disjoint map set, finding each other through a static route table (`zone.directory.mode=static`: each node names the maps served by *another* node; a map with no route is local, so no node redirects a client to itself). The route table reaches the client through the per-map address handoff — the char server resolves the endpoint for the character's *own* map. `task verify-tier2` proves both nodes carry this tree's commit stamp, both are healthy, a login is accepted through the shared session store, and **a character on a remote map is handed the other node's address** (the real handshake, driven by `cmd/charselect`). |
| Tier 3 K8s deployment | `deploy/k3s/` + `scripts/verify-k3s.sh` + `scripts/crdschema/` | ✅ — namespace, Secret, ConfigMap, client-facing and control-plane Services, Postgres (with volume), Valkey, NATS, OTel collector, per-map-set Fleets, `FleetAutoscaler`s, TCP ingress; dev, prod and single overlays. Every resource validated against the real API schema (`kubeconform -strict`), with Agones CRD schemas extracted from the Agones release manifest. Overlays: dev 21, prod 24, single 17 — all valid on Linux and macOS. |
| Tier 1 compose verification | `task verify-tier1` + `task stack-up` | ✅ — proves the running container carries *this tree's* commit stamp, that `/healthz` `/readyz` `/version` `/metrics` answer 200, and that a login is accepted. Exists because `docker compose up` reuses the last image: a stale image served an older commit whose `/metrics` 404'd and refused every login while `/healthz` stayed green. `task stack-up` rebuilds with `--no-cache`. |
| The autoscaler scales on the players | `internal/infrastructure/agones/counter.go` + `internal/app/counter.go` + `WorldService.OnlinePlayerCount` | ✅ — the shard publishes its connected-player count to the sidecar every 10s (the beta SDK's `UpdateCounter`); Agones aggregates it across the fleet; the `FleetAutoscaler`'s **Counter** policy sizes the fleet by it (aggregate capacity covers aggregate players, 10% spare). It counts player characters only — a mob is not a player. `Buffer` and `Schedule` policies stay: a shard that is up but not yet loaded still has to exist before its first player arrives. The counter name is a contract between three places (the Fleet's `spec.template.spec.counters.players`, the name the shard publishes, the policy's `key`), and the manifest test asserts all three agree. |

**Plan in this session:** wire `nats.Connect` in `composition.go`; define the subject taxonomy (`economy.zeny.*`, `social.party.*`, `transit.handoff.*`, `world.entity.*`); extract **economy** as the first NATS-backed remote (small port surface, hot path already validates the architecture); add an env-driven local-vs-remote switch so CI stays green. Agones adapter is a follow-up.

**Open (the advertised address landed; these remain):**

1. ~~**Advertised map address from the Agones allocation.**~~ ✅ closed — the shard reads the allocation at boot (`GetGameServer`) and advertises node address + assigned port; `Dynamic` policy lets a node carry several shards.
2. **Sharding keys** — NATS subjects are not partitioned by zone yet.
3. **Further module extractions** over NATS (social/mail are the next-largest port surfaces after economy).
4. ~~**A player-count signal for the autoscaler.**~~ ✅ closed — 10s `UpdateCounter` publish (`internal/infrastructure/agones/counter.go`), fleet aggregation, **Counter** autoscaler policy (10% spare), count from the world's live player registry (`WorldService.OnlinePlayerCount`) counting player characters only. Buffer and Schedule policies stay for load the counter cannot see (a cold start outlasts a report interval).
5. **The advertised address for a public deployment.** The shard advertises the node's address — reachable inside the cluster, from the internet only if the node address is publicly routable. The prod overlay still sets `GATEWAY_CHAR_HOST`/`GATEWAY_MAP_HOST` to a placeholder the operator must replace with the ingress external address. Item 1 seen from the deployment side: the handshake carries IPv4, so a cluster-internal address cannot be what a public client is handed.
6. ~~**The released image carries no build stamp.**~~ ✅ closed in `v0.1.0-beta.20` — `cd.yml`'s build step passes `build-args` (`VERSION`/`COMMIT`/`BUILD_TIME`), so a published image reports its commit at `/version`. `VERSION` is the tag without its `v` (`0.1.0-beta.20`), matching the metadata-action's semver `{{version}}`.
7. ~~**The published image is amd64 only.**~~ ✅ closed in `v0.1.0-beta.20` — the build gained `platforms: linux/amd64,linux/arm64` and `docker/setup-qemu-action`, so arm64 is built under emulation; the publish job's timeout went from 10 to 25 minutes.

### M14 — Hardening
| Item | Evidence | Status |
|---|---|---|
| Prometheus `/metrics` | commit `7d64573` | ✅ |
| Docker compose e2e | compose + Containerfile | ✅ |
| 36MB distroless image | Containerfile | ✅ |
| OTel tracing SDK | commit `4fcb6c4` | ✅ — SDK + OTLP exporter wired; the global W3C propagator is set too (without it the injected traceparent is silently dropped) |
| OTel span coverage | `internal/shared/traces`, gateway dispatch, `economy/remote` | ✅ — instrumented at process boundaries only: one span per decoded client frame (map + char, labelled with the rAthena packet name from the packet DB), one per login attempt, and a producer/consumer span pair around each NATS request in `economy/remote` (traceparent rides the message headers, so a zone's frame trace continues into the economy host's DB work). |
| OTel abuse signal (F-08 item 3) | `internal/shared/metrics` | ✅ — `goathena_gateway_unknown_opcodes_total{listener,known}`; `known="false"` is the probe/fuzz signal, `known="true"` the unwired-verb coverage signal (drop/trade/skill today). |
| Login-load baseline | `cmd/loadgen` + `task loadtest`, `docs/loadtest-baseline.md` (`28af5c3`) | ✅ — ≈1000 logins/s zero-error; limiter shape verified |
| Security review | F-01..F-07 closed | ✅ — see `docs/security-audit.md` |

**Landed this session:** span instrumentation (`internal/shared/traces`), W3C propagator registration, unknown-opcode counter. Remaining M14 items are closed or tracked elsewhere; the module coverage matrix is the table above.

**Deliberately NOT instrumented:** the 50 Hz world tick, the AOI broadcast fan-out, and individual entity mutations. A span per loop step costs more than the loop it measures, and the frame span already brackets them — a slow tick surfaces as a slow frame. Do not add them without a measurement motivating it.

**Regression watch-list** (folded from the 2026-09-28 session note at `9e39563`, atop `31a48b6` M13 Agones manifests and `c13ed11` M10 Rung C; `internal/app/otel.go` registers the composite propagator): `internal/shared/traces` — 5 tests incl. a lowercased-header round-trip that fails if the case-insensitive carrier is replaced with the stdlib one; `economy/remote` `TestProxyCallEmitsLinkedTrace` (producer and consumer share a trace ID, consumer parent is the producer); gateway integration tests exercise the `fctx context.Context` handler signature over real TCP (a signature change is a compile break, not a silent regression); `transit/agones` `TestGameServerManifest_*` decodes `deploy/k3s/base/zone-fleet.yaml` and `deploy/k3s/base/single/gameserver.yaml`; and `TestNewMapServerDB_Size` — 150 (bump with the next packet-DB registration).

### M15 — The Thai fork as the primary target
| Item | Evidence | Status |
|---|---|---|
| Source pack as the protocol authority | `pkg/ro/protocol`, `pkg/ro/packet/resolve.go`, [ADR 0004](adr/0004-source-pack-is-the-protocol-authority.md) | ✅ — every opcode and wire length resolves from the installed source pack at boot; nothing is a fork-dependent constant. The port found ≈15 wire values the branch had hand-derived wrongly (frame lengths, field offsets, opcodes), all corrected against the source's own tables. |
| Source-aware generator | `cmd/protocolgen` (`-source thailand\|upstream`), `pkg/ro/protocol/generated/{thailand,upstream}/` | ✅ — compiles the source's registration headers and emits the resolved table and registration order, per source pack. |
| Operator-selected source pack | `client_source` / `client_variant` in `config.yaml` + `ZONE_CLIENT_SOURCE` / `ZONE_CLIENT_VARIANT` | ✅ — boot installs the set the configuration names (`cmd/goathena`'s `installProtocol`). |
| Reference data follows the source pack | `internal/config`'s `resolveSourcePackPaths` | ✅ — an unset `db_path` / `script_path` points at the selected source pack's `db/` and `npc/`; an explicit path wins. |
| Thai-only schema | `internal/infrastructure/db/migrations/*/000012_vip_storage.*.sql` | ✅ — the fork's `vip_storage` table, for both drivers. |
| Both script corpora compile | `internal/modules/content/corpus_integration_test.go` | ✅ — the fork's 1209 scripts and upstream's 1138 both compile (77/72 dialog scripts, 9308/9304 spawns). |
| The warehouse speaks the source's protocol | `pkg/ro/packet/storage.go`, `internal/modules/gateway/app/dispatch.go` | ✅ — the source's kafra moves (0x0364 / 0x0365) and close (0x0193), item-list packets (0xb09 / 0xb39 with the invType byte), and delete/count notices. The branch had invented a 0x07e3-0x07eb range the source does not have. |

**Plan in this session:** roBrowserLegacy (a second client family over WebSocket) is scoped in `docs/plans/robrowser-legacy.md`; no code has been written, and the plan's step 1 is the conformance script (plan §5).

## 3. Commit / push cadence
| Stage | Action |
|---|---|
| Per milestone rung | `git add -p` → `git commit -m "feat(<module>): <rung>"` |
| After L1+L2+L3 | `git push origin develop` |
| Handoff update | update §2 of this file in the same commit as the work |

## 4. Open follow-up tickets (deferred beyond this session)
| Ticket | Priority | Notes |
|---|---|---|
| M8: full transaction log + audit | ✅ done | `economy_domain.ZenyTransaction` + `LedgerRepository` + `zeny_ledger` (migration `000005_zeny_ledger`) + query ports; shop and trade carry reason-tagged movements (`8c87e57`). |
| M9: vending | L | Substantial. |
| M9: storage/warehouse | ✅ done | Service+schema `1a2b848` + gateway wiring `c33c242`. Guild storage deferred to M11. |
| M10: Rung D-E | L | Rung A `556a8ee`; Rung B `b7f8ab7`; Rung C (this commit: `heal`/`announce`/`mapannounce`/`getiteminfo` + constant table). Rungs D-E queued. |
| M10: `bonus`/`sc_start`/`sc_end` | L | Not builtin-sized: needs a persistent stat-bonus aggregate over equips and a status-effect registry (tick/expiry). Own rungs. |
| M11: friend list | ✅ done | Wire codecs + dispatch + `friends` table + online toggles (`gateway/app/friend.go`, migration `000009_friend`). |
| M11: guild | ✅ done | First slice e2e: codecs + service + gateway + `000010_guild`; alliances/positions/skills/exp/emblem deferred. |
| M11: mail | ✅ done | RODEX e2e: codecs + service + gateway + `000011_mail` (`375aa87`); account/returned tabs + expiry cron deferred. |
| M12: Agones fleet directory | ✅ done | `transit/agones` + `transit/static` + `zone.directory.mode` switch (this session); fleet YAML manifests remain M13. |
| M12: cross-zone redirect v0 | ✅ done | Directory port + SERVERMOVE framing + warp-path branch (`67b4979`); Agones fleet directory = M13 prereq. |
| M13: Agones SDK | ✅ done | Sidecar lifecycle (`internal/infrastructure/agones`) + fleet directory (`transit/agones`) + fleet/GameServer manifests (`deploy/k3s/`) + the advertised allocation + the player-count counter. `deploy/agones/` deleted; `deploy/k3s/` is the one tree. |
| M13: release image carries no build stamp | ✅ done | `cd.yml` passes `build-args`; a published image reports its commit at `/version` (from `v0.1.0-beta.20`). |
| M13: release image is amd64 only | ✅ done | The build gained `platforms: linux/amd64,linux/arm64` + QEMU (from `v0.1.0-beta.20`). |
| M14: threat model | M | One-shot. |
| M14: load test harness | ✅ done | `cmd/loadgen` (wire-correct at 20250604) + `task loadtest` + recorded baseline (`28af5c3`). |
| M14 F-07 frame cap | ✅ done | Packet DB `MaxLength` + gateway close-on-oversize (this commit). |
| M13 Agones adapter | ✅ done | Sidecar lifecycle + fleet directory + manifests + advertised map address from the allocation (SDK `GetGameServer`) + player-count counter + per-map address handoff. Sharding keys (which NATS subject a zone's traffic belongs on) remain — see § M13 Open. |
| M13 economy over NATS | ✅ done | `economy.Service` seam + `remote.Proxy`/`Server` + `serve-economy` host; sharding keys remain. |
| roBrowser / WebSocket | — | Planned, not started — scoped in `docs/plans/robrowser-legacy.md`; no code written; step 1 is the conformance script. |
| Release pipeline hardening | ✅ done | Deps cleared the trivy HIGH gate (`v0.1.0-beta.6`+); gosec/govulncheck in hook+CI (`5503b26`); tags gated main (`6a93c9c`); auto GitHub Release (`8af706e`); live-verified through `v0.1.0-beta.8`. **The gate fired for real**: `v0.1.0-beta.9`'s scan failed on 5 HIGH advisories the local govulncheck gate cannot see (it reports only reachable vulnerabilities; the release scan reads the whole shipped binary). Fixed in `500fcf6` (golang:1.27.3, x/net v0.62.0, module Go directive 1.27.3), released as `v0.1.0-beta.10`. **`latest` was dead**: cd.yml gates it on `is_default_branch`, but cd.yml fires on tag pushes and a tag push is never on the default branch — so `latest` never published and stayed pinned to a stale image with 16 HIGH advisories. Fixed in `f8cfe80` (tracks the newest release unconditionally) plus a manual prune workflow (`.github/workflows/prune-image.yml`), because deleting a package version needs `packages: delete`, which only a workflow's own `GITHUB_TOKEN` has. Registry pruned to `latest`, `0.1.0-beta.10` and `0.1.0-beta.11`, all scanning clean. **Released**: `v0.1.0-beta.11`, all jobs green, prerelease live. **The Go bump broke CI's lint job**: golangci-lint embeds its own type-checker, so v2.13.2 (built with go1.27.0) fails on Go 1.27.3 with `export data version 5 is greater than maximum supported version 4`, naming no project file. Fixed in `f1a4b18` (pin v2.15.0). |

## 5. Session log
| Date | Author | Commit | Note |
|---|---|---|---|
| 2026-09-20 | goAthena agent | `00af9aa` | WIP: panic-recovery hardening (safe pkg + gateway reactor guards) — committed, L1+L2 green |
| 2026-09-20 | goAthena agent | `d25d14c` | docs: add handoff ledger |
| 2026-09-20 | goAthena agent | `8c87e57` | M8: zeny ledger (transaction log + audit + reason-tagged movement) |
| 2026-09-20 | goAthena agent | `556a8ee` | M10 Rung A: item-script builtins (getitem/delitem/countitem/equip/unequip) + world-side adapter |
| 2026-09-20 | goAthena agent | `0e8a104` | M14: security audit pass — login rate limiter + cmd/loadgen + audit doc |
| 2026-09-20 | goAthena agent | `1a2b848` | M9 storage first slice — warehouse aggregate + rAthena `storage` schema + GORM repo + service tests (gateway next) |
| 2026-09-20 | goAthena agent | `c33c242` | M9 storage second slice — gateway wiring (packet codecs + dispatch handlers + world orchestrator), storage e2e |
| 2026-09-20 | goAthena agent | `b7f8ab7` | M10 Rung B — quest engine (persistent NPC vars + `getvariableofnpc` / `setquestvar`) |
| 2026-09-20 | goAthena agent | `f1d96a8` | test: LoadEndAck burst drained by frame not byte count — fixes CI TestMap_SeededShopClickOpensDealType (0x02c9 leftover) |
| 2026-09-20 | goAthena agent | `cfd8cb1` | build: CI job ordering (integration after lint+unit, build last); pre-push gate gains L3 `test-integration` (runtime-gated, GATE_SKIP override); fix `.` sentinel silently skipping new-branch pushes; fix `set -e` exempting gate_run in && list (L3 red exited 0) |
| 2026-09-20 | goAthena agent | `06fb692` | M11 friend list e2e — `CZ_ADD_FRIENDS`/`CZ_DELETE_FRIENDS`/`CZ_ACK_REQ_ADD_FRIENDS` codecs + dispatch, `friends` table (rAthena shape, one row per direction) + GORM repo, bidirectional accept/remove in one tx, online/offline `ZC_FRIENDS_STATE` both directions, `ZC_FRIENDS_LIST` in LoadEndAck burst; unit + GORM integration + gateway e2e (two conns, add→accept→remove) |
| 2026-09-20 | goAthena agent | `767c283` | M11 guild first slice e2e — create/invite/reply/leave/ban/break/chat/menuinterface codecs + 9 dispatch entries, `guild` table + `char.guild_id` (`000010_guild`), memory+GORM repos (guild dies with last member out), invite acks 0/1/2/3, LoadEndAck belong/info/roster tail, master-only invite/expel, break=master+key+empty; ZC_UPDATE_GDID 0x02f7/47B (>=20220216), ZC_GUILD_INFO 0x0b7b/118B |
| 2026-09-21 | goAthena agent | `375aa87` | M11 mail (RODEX) e2e — 18 C→S + 9 S→C codecs (DB 121→148), `social/mail` module, gateway `mail.go` + 19 dispatch entries + per-char staging & op mutex, `mail`+`mail_attachments` (`000011_mail`), fee math (2% + 2500/item) with ledger reasons, saga compensation on failed send, claim-first collect; wire fixes: attachment sub 60B / add-item ack 64B, MAIL_TYPE bits 0x2/0x4/0x8, newest-first inbox; L3 caught GORM `mails` pluralization + reserved-word `Order("index")` |
| 2026-09-21 | goAthena agent | `300fe5e` | deps refresh: otel 1.46, valkey-go 1.0.78, gorm postgres 1.6.3, x/crypto 0.57.0, grpc 1.84.0 + stdlib-modernized call sites (maps/slices); supersedes the two open dependabot PRs |
| 2026-09-21 | goAthena agent | `37ccb62` `75648e7` | release-scan fixes — beta.4's trivy gate failed on 3 HIGH CVEs; x/crypto/grpc bumps cleared two; grpc needed the CVE-2026-84445 fix pseudo-version (v1.85.0-dev.0.20260825072537); testdb literal restored to the nested ContainerRequest form (the flat form is a Go 1.27 promoted-field literal older typecheckers reject) |
| 2026-09-21 | goAthena agent | `5503b26` | gosec + govulncheck gates in the pre-push hook and a parallel CI security job (gosec v2.29.0 / govulncheck v1.7.0, shared Taskfile targets); gosec excludes only golangci-adjudicated classes, no severity floor (a floor drops real LOW classes); timeout-minutes on every CI/CD job |
| 2026-09-21 | goAthena agent | `6a93c9c` `ff21f34` | CD hardening — publish only for tags reachable from main (ancestry guard; negative live-verified in 8s with publish+scan skipped); release cadence documented in §0 |
| 2026-09-21 | goAthena agent | `8af706e` | CD release job — a green scan cuts the GitHub Release from the annotated tag's message (prerelease for beta/rc/alpha/dev, full for stable, re-run safe); Releases retro-filled beta.4 to beta.7; live-verified with v0.1.0-beta.8 after merging develop→main (`16791bd`, `577c968`) |
| 2026-09-21 | goAthena agent | this commit | M14 F-07 closed + M13 first slice — variable-length frames capped per packet DB (`MaxLength`/`InboundCap()`, default 8KB): an over-cap declared length closes the connection (`TestMap_OversizeVariableFrameCloses`); Agones SDK sidecar lifecycle (`internal/infrastructure/agones`: Ready/health-stream/Shutdown on `AGONES_SDK_GRPC_PORT` auto-detect, Noop otherwise) driven from `App.Run`; agones unit tests — M13 🟡 partial, M14 F-07 ✅ |
| 2026-09-21 | goAthena agent | `0155ada` | M13 economy extraction over NATS — `economy.Service` interface seam (7 zeny verbs), `nats.economy: local\|remote` switch + scheme validation + optional NATS_USER/PASSWORD, request/reply Proxy+Server (`goathena.economy.v0.zeny.{get,credit,deduct}`, error codes↔sentinels incl. zeny overflow, queue group, bounded-drain `natsinfra.Close`), `goathena serve-economy` host; review 11 findings → 6 fixed; F-09 partial; unit round-trips + L3 MariaDB/postgres — M13 🟡 (sharding keys open) |
| 2026-09-21 | goAthena agent | `28af5c3` | M14 login-load baseline — `cmd/loadgen` was never wire-correct at 20250604: double cmd header (57B on a 55B frame → empty username + 0x0000 garbage), stale refuse opcode (0x006a vs the server's 0x083e), partial-frame reads misaligning reply N+1, silent limiter drop classified throttle via errors.As; `task loadtest` target; compose goathena repaired (DB_* unset → config fatal); `.gitignore` loadgen root-anchored; baseline ≈1000 logins/s zero-error (29900/29900), limiter 5-burst/1s verified — docs/loadtest-baseline.md |
| 2026-09-27 | goAthena agent | `67b4979` | M12 cross-zone redirect v0 — `transit/domain.MapDirectory` port + single-zone `LocalDirectory`; `ZC_NPCACK_SERVERMOVE` (0x0ac7, 156B, `PACKET_ZC_NPCACK_SERVERMOVE` ≥20170315) + packet-DB entry (148→149); `relocateThroughPortal` + `ScriptHost.Warp` branch: remote persists the destination, `WorldService.LeaveRemoteZone` stamps the offline row at the destination cell so the remote zone's `EnterMap` loads it, client redirected to zone ip:port; Handoff token port skipped (shared Valkey session is the credential); L3 `TestMap_CrossZonePortalRedirects` green; Agones directory = M13 |
| 2026-09-27 | goAthena agent | this commit | M13 fleet `MapDirectory` — `zone.directory.mode` `local\|agones\|static` (fatal `Validate` on static-without-routes; fatal boot error when a non-local directory fails to build); `transit/agones` resolves Ready GameServers via the K8s API (in-cluster creds, kubeconfig fallback = Swarm path), maps by CSV annotation `goathena.dev/maps` or `goathena.dev/map-<name>` labels, `game` status port → `Zone` (the swap cancels on the value, pinned by e2e bytes), `self_name` marks this pod local; `transit/static` parses the `routes` map→host:port table (IPv4 literal only, malformed = config error); provider switch in `transit.RegisterMapDirectory`; L1 + L2 race units green, crosszone e2e green; fleet YAML remaining |
| 2026-09-28 | goAthena agent | this commit | M10 Rung C — misc script verbs. `pkg/ro/script/constants.go` compile-time constant table (`BC_*`/`ITEMINFO_*`/`IT_*`/`FW_*`, case-insensitive like rAthena's `strcasecmp` table) folded in `compileExpr`, without which `bc_map`/`ITEMINFO_TYPE` answered 0; `heal(hp,sp)` (int64→int32 saturating like `cap_value`, over `world.AddVitals`), `announce`/`mapannounce` (audience resolved in `world` over the `BC_*` bits, `BC_NPC` source selection → `world.OnAnnounce` → gateway encodes one `ZC_BROADCAST` per recipient; content never touches connections), `getiteminfo` (numeric id or AegisName; `itemdb.ItemEntry.Info` answers the YAML scalars and rAthena defaults — Sell=Buy/2, EquipLevelMax=MAX_LEVEL, Gender=SEX_BOTH, W_/AMMO_/CARD_ subtypes; -1 unknown); `ZC_BROADCAST` (0x009a) codec reproduces clif_broadcast's prefix-marker colour (`blue`/`ssss`) and empty-message drop, packet DB 149→150; evidence — kernel builtin tests, itemdb column tests, content adapter tests, world audience tests (`announce_test.go`), L3 over real TCP; `bonus`/`sc_start` deferred |
| 2026-09-28 | goAthena agent | this commit | M13 Agones fleet manifests — `deploy/agones/fleet.yaml` (prontera + geffen map sets) and `deploy/agones/gameserver.yaml` (single shard), plus `config.yaml` directory-mode notes. `Static` port policy was deliberate then: the process binds `GATEWAY_MAP_PORT` at boot and nothing tells it a dynamic host port; the cost (one shard per node) and the fix (SDK `GetGameServer` at boot → advertise `Status.Address`) were recorded as M13 Open. `self_name` from the pod label `agones.dev/gameserver` via the downward API. `transit/agones/fleet_manifest_test.go` decodes each document with the Agones API's own YAML decoder and runs `ApplyDefaults`+`Validate`, asserting the `game` port name and `goathena.dev/maps` annotation — it caught both fleets missing `spec.strategy.type`. L1 + L2 green. |
| 2026-09-28 | goAthena agent | this commit | M14 OTel span audit — the SDK was wired but emitted nothing (zero `StartSpan` calls). Added `internal/shared/traces`: `Frame` (per decoded client frame), `InjectPublish`/`ExtractSubscribe` (producer/consumer around a NATS request, traceparent in message headers), a nil-tolerant `Span`, and a case-insensitive `carrier`. Instrumented: one span per decoded frame on map and char listeners (`packet.opcode`/`packet.name`), one per login attempt, the `economy/remote` request pair; **the handler signature gained a leading `fctx context.Context` and the 69 in-handler `context.Background()` calls now use it** (25 handlers name it `_` for revive). Registered `propagation.TraceContext`+`Baggage` in `initOTel` — without it injection is a silent no-op. Added `internal/shared/metrics.UnknownOpcodes{listener,known}` at both skip sites (F-08 item 3). **The propagation test caught a real bug**: NATS lowercases header keys while OTel's shipped `propagation.HeaderCarrier` canonicalizes on Get, silently splitting every cross-process trace; the case-insensitive carrier fixes it. Deliberately NOT instrumented: the 50 Hz tick, the AOI broadcast fan-out, entity mutations. Tests: `internal/shared/traces` (5, incl. a lowercased-header round-trip), `economy/remote` `TestProxyCallEmitsLinkedTrace`. Evidence: L1 green, L2 `-race` green, coverage 87.7%, L3 green. |
| 2026-11-08 | goAthena agent | `6e7a981` | M15 the source pack is the protocol authority — the Thai fork becomes the primary protocol target, upstream the compatibility set; every opcode and length resolves from the installed source pack at boot out of the source's runtime packet table. `packetdb_addpacket` OVERWRITES the opcode's whole entry (clif.cpp:25899-25906), and the registration headers list the same opcodes under different handlers across client versions — so the runtime table is not the first block of `clif_packetdb.hpp`. The resolution walks the source's registration order, keeps the last registration whose shape the server parses, and the server accepts every opcode bound to that handler; verified against a C++ probe reproducing the source's runtime table (clif.cpp:25929-25935). The port found ≈15 wire values hand-derived wrongly — CZ_REQ_LEAVE_GUILD 52→54, ZC_FRIENDS_LIST_sub 8→32, ZC_ITEM_FALL_ENTRY 24→22, ZC_SKILLINFO_LIST 37→15, ZC_USE_SKILL_TOPOS 11→10, ZC_GUILD_INFO name 17→46, CZ_ACTION_REQUEST 0x0089→0x0437, kafra moves 0x00f3→0x0364 and 0x00f5→0x0365, CZ_CLOSE_STORE 0x07e5→0x0193. Two were not merely off: 0x00f3 is CZ_GLOBAL_MESSAGE in the source's table, and 0x008b (registered as ZC_ACTION_RESPONSE) is a two-byte packet with no handler. The warehouse now speaks the source's kafra protocol instead of the invented 0x07e3-0x07eb range, opened by the source's own `openstorage` script command (no client request opens a warehouse) through a content-module port. Operator config selects the pack/client family (`client_source`/`client_variant`); reference data and the NPC corpus follow the pack; the fork's `vip_storage` is a migration for both drivers. Deps bumped for advisories: echo v5.4.4, compress v1.20.2, x/net v0.60.0. Gates: fmt-check, lint 0 issues, vet, scan-sec, scan-vuln 0 reachable, unit + integration green, kernel coverage 78.2%; live: login succeeds with zero refusals/errors on all four (pack × family) combinations. ADR 0004 records why the source's runtime table is the authority. |
| 2026-11-08 | goAthena agent | `6e7a981` `f1ffde1` | M15 released — the port landed on `feat/thai-fork-on-develop` (122 files, +26280/-3982) off `origin/develop`, merged `develop` → `main`, shipped as `v0.1.0-beta.11` (prerelease, guard/publish/scan/release green). Three fixes the pipeline demanded, each caught by its own gate: (1) beta.9's scan failed on 5 HIGH advisories govulncheck cannot see (it reports only REACHABLE vulns; the release scan reads the whole binary) — the image's own toolchain was the finding (golang 1.27.1 → 1.27.3, x/net v0.60.0 → v0.62.0, module Go directive → 1.27.3); (2) `latest` was never published — cd.yml gates it on `is_default_branch`, but cd.yml fires on tag pushes, so it stayed pinned to a stale image with 16 HIGH advisories; (3) the registry had no way to delete a version (ghcr.io answers manifest DELETE with 405; a local `gh` token lacks `packages: delete`) — the prune workflow goes through the GitHub Packages API with the workflow's own token. Registry now `latest`, `0.1.0-beta.10`, `0.1.0-beta.11`, all clean. Gates: fmt-check, lint 0 issues, vet, scan-sec, scan-vuln 0 reachable, unit + integration green, kernel coverage 78.2%; live: login succeeds with zero refusals/errors on all four (pack × family) combinations, thailand/re 14, thailand/main 12, upstream/re 12 |
| 2026-11-08 | goAthena agent | `f1a4b18` `4697748` | modernize to the Go 1.27 baseline — `go fix` + the modernize analyzer across all three build tags: ~30 counted loops → `for i := range n`, 5 map copies → `maps.Copy`, 8 split loops → `strings.SplitSeq`, 2 membership loops → `slices.Contains`, a `sort.Slice` → `slices.Sort`, `interface{}` → `any`, `atomic.AddInt64` → `atomic.Int64`, testcontainers' embedded `ContainerRequest` → promoted fields. Two rewrites reversed earlier decisions (now stale): the `tc := tc` AOI-test copies and the nested `ContainerRequest` from `37ccb62`. `reflect.TypeAssert` panics on a zero Value, so the `min_duration` rule gained a boundary test (exactly 1s passes, below fails). The Go 1.27.3 bump had broken CI lint since (v2.13.2 cannot decode the newer export data); pin moves to v2.15.0, CI green on all six jobs. |
| 2026-11-08 | goAthena agent | `d2992cd` `0335e82` `5f8448f` `13a3a9d` `899f53b` | refactor pass on `cmd/protocolgen` — the compiler invocation was restated in four places, the include-path list three times (two byte-identical). The cost was drift: an edit fixes one copy and the generator silently resolves the wrong thing. `cmd/protocolgen/compiler.go` now owns the compiler invocation, probe workspace and header include shape; `resolveRegistrations` owns the preamble `resolveTable` and `registrationOrderFor` both ran; the dead `srcDir` parameter (threaded through 20 sites, read in 2) is gone. Duplication: include paths 3→1, PACKETVER defines 3→1, temp dirs 5→1, `packets_struct.hpp` 2→1, `srcDir` 27→0. The output was pinned first: `scripts/verify-protocolgen.sh` regenerates each source pack's tables and compares committed values — 10 files OK, before and after every step; it caught an argument-ordering bug (mode flags must precede the input). Gates green. |
| 2026-11-08 | goAthena agent | `777f333` `a7624ed` | release fixes the release itself demanded — (1) the NATS trace-propagation test raced: the host ends its consumer span AFTER publishing the reply, so the assertion can run before the span is exported. It now waits for both spans with a deadline. Pre-existing, not a regression; widening the window (delaying `span.End` by 50ms) fails 3/3 on both trees and passes 5/5 against the fixed test, and breaking traceparent propagation still fails the trace-ID/parent assertions. (2) `v0.1.0-beta.13`'s scan failed twice with no findings — the trivy-action installs its scanner by downloading a release tarball and that route answered 504. The scanner now runs from the `aquasec/trivy` container; the gate is unchanged (HIGH+CRITICAL fail, unfixed ignored). Verified locally: the published image scans clean, `nginx:1.14` reports 27 CRITICAL + 50 HIGH and exit 1. |
| 2026-11-08 | goAthena agent | `d073c90` | Tier 3 (k3s) and Tier 1 (compose) deployment, both verified — the k3s base carries namespace, Secret, ConfigMap, Postgres (with volume), Valkey, NATS, OTel collector, client-facing and control-plane Services, per-map-set Fleets, FleetAutoscalers, a TCP ingress; prod overlay pins image, resources, budgets and the handed address. Every resource validated against the real API schema by `scripts/verify-k3s.sh` (kubeconform -strict), with Agones CRD schemas extracted by `scripts/crdschema` — the built-in catalog has none for agones.dev, so the Fleets would be skipped silently. Overlays dev 21 / prod 24 all valid; the check fails on a string `replicas` and passes once restored. Three bugs from reading rendered manifests: a strategic merge on a Fleet REPLACES the whole `containers` list (no merge key for a CRD), so shards would start with no args/env/config — Fleet patches are JSON patches now; a multi-document patch file applies all documents to every listed target; a PDB over a single replica blocks node drains permanently, so budgets live in the prod overlay. Tier 1 `task verify-tier1` proves the running container is this tree (commit stamp in /version matches HEAD, four endpoints 200, real login accepted). |
| 2026-11-08 | goAthena agent | `4619cda` | the deployment tiers shipped — v0.1.0-beta.15 (`v0.1.0-beta.16` carries the image-tag fix) — the k3s base carries the whole Tier 3 with dev and prod overlays, every resource validated by `scripts/verify-k3s.sh` (kubeconform -strict), Agones CRD schemas extracted by `scripts/crdschema` (the built-in catalog carries 616 groups and none for agones.dev). Tier 1 `task verify-tier1` proves the running container is this tree. Three bugs surfaced by reading rendered manifests rather than sources: a strategic merge on a Fleet REPLACES the whole `containers` list, so the Fleet patches are JSON patches now; a multi-document patch file applies all documents to every target; a PDB over a single replica blocks node drains, so budgets live in the prod overlay. Two more CI caught, both in the verification tooling and both meaning the check had never actually run against the Agones schema on Linux: kubeconform expands `{{.ResourceKind}}` in LOWERCASE, so the schema file must be `fleet_v1.json` — macOS's case-insensitive filesystem found `Fleet_v1.json` anyway and passed, Linux did not; and the local schema location must come BEFORE the remote catalog, because a failed fetch aborts a resource instead of falling through. One found by pulling the published image: the prod overlay pinned `ghcr.io/bouroo/goathena:v0.1.0-beta.15`, but the publish workflow tags with `type=semver`, so the image is `0.1.0-beta.15` — the `v` belongs to the git tag. The pinned tag has never existed for ANY release, so every shard on a real cluster would have failed to pull; a schema check cannot see that an image tag resolves. |
| 2026-11-08 | goAthena agent | this commit | M13 closes the advertised-address ticket — the shard advertises the address Agones assigned it. `internal/infrastructure/agones/allocation.go` adds the `Alloctor` surface: reads the allocation from the sidecar (`GetGameServer`) at boot and returns the node address and assigned host port. `gateway.MapEndpointResolver` carries it into the char server's handshake (`NotifyZoneServerResponse`); the composition root provides it — the allocation inside a fleet, the configured `gateway.map_host` otherwise. The address is runtime state: the pod IP is assigned after the manifest is written, so no env var can express it. The Fleets' port policy moves `Static` → `Dynamic`, so a node can carry several shards. The manifests move under `deploy/k3s/`, the tree the overlays apply; `deploy/agones/` is removed. The manifest test reads the deployed files and asserts the port policy (it catches a flip back to `Static`). A third overlay, `deploy/k3s/overlays/single/`, deploys one GameServer instead of the Fleets (alternative, not addition: it removes the Fleets and their autoscalers). |
| 2026-11-08 | goAthena agent | this commit | M13 closes the player-count ticket — the fleet sizes on the players. The shard publishes its connected-player count to the sidecar every 10s (`internal/infrastructure/agones/counter.go`, the beta SDK's `UpdateCounter`); Agones aggregates it; the `FleetAutoscaler`'s **Counter** policy sizes the fleet (aggregate capacity covers aggregate players, 10% spare). The count is the world's live player registry (`WorldService.OnlinePlayerCount`), counting player characters only — a mob is not a player, or the autoscaler would scale for players who are not there. Buffer and Schedule policies stay for load the counter cannot see (a cold start outlasts a report interval). The counter name is a contract between the Fleet's `spec.template.spec.counters.players`, the published name, and the policy's `key`; the manifest test asserts all three agree. Two defects Agones' validator surfaced: buffer policies' `minReplicas` below `bufferSize` (floor is now the buffer size), and the counter needs the `CountsAndLists` feature gate (the chart enables it, but the test process must apply it itself). |
| 2026-11-09 | goAthena agent | this commit | **A P0 protocol defect and the Tier 2 tier.** Every packet carrying a server address wrote the IPv4 and port in the wrong byte order: the packets parsed, the client connected, and it connected to the **wrong host** — 127.0.0.1 went on the wire as 7f 00 00 01, read as 1.0.0.127. rAthena writes `p.ip = htonl(ip); p.port = ntows(htons(port));` (char_clif.cpp:909-910, loginclif.cpp:137-138, clif.cpp:2178-2179); the structs are packed and socket_send memcpy's them. Compiled from the source's structs: HC_NOTIFY_ZONESVR ip@22 = 01 00 00 7f, port@26 = 01 14; AC_ACCEPT_LOGIN_sub ip@0 = 01 00 00 7f, port@4 = e9 17; ZC_NPCACK_SERVERMOVE ip@30 = 01 00 00 7f, port@34 = 01 14. One convention now: the Go field holds the source's field value, the encoder writes the little-endian memory image. Why it survived: loadgen only exercises the login port and no test followed the address the handshake carried. A second, quieter bug: the Agones map endpoint and zone directory were registered **after** compose built the listeners, so the char server never saw them — the allocation was dead code. Both registrations moved before the listeners; the directory's failure stays fatal. Two data races fixed: SetMapEndpoints and SetZoneDirectory write fields the gnet event loop reads. The second: **Tier 2** — `deploy/tier2/compose.yml` runs two goathena nodes over one shared Postgres/Valkey/NATS, each serving a disjoint map set, finding each other through a static route table. `ZONE_DIRECTORY_ROUTES` could not be set from the environment at all (the env overlay had no map case, so boot failed with 'unsupported kind map'), which made the static directory unreachable from a container deployment. `task verify-tier2` proves both nodes carry this tree's commit stamp, both are healthy, a login is accepted through the shared session store, and **a character on a remote map is handed the other node's address** — the real handshake, driven by `cmd/charselect` (login → char-enter → char-select → the map address out of HC_NOTIFY_ZONESVR). Gates: fmt-check, lint 0 issues, vet, scan-sec, scan-vuln exit 0; unit + integration green under -race; coverage 78.2%; verify-tier1 exit 0; verify-tier2 exit 0; verify-k3s dev 23 / prod 26 / single 17 all valid. |
| 2026-11-09 | Kawin.V | `1a5282a` | docs compaction + roBrowserLegacy plan + docs anchor checker |
