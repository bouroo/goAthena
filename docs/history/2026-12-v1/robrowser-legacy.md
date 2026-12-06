# Plan — roBrowserLegacy as a second client family over WebSocket

**Status: NOT STARTED.** No code has been written. The adapter, listeners,
conformance script, and acceptance harness described here do not exist.

## GOAL

Serve `MrAntares/roBrowserLegacy` beside the native TCP client over the same RO
wire protocol, without forking handlers or vendoring client code.

## CONTEXT

- The gateway already speaks the RO wire protocol: two-byte command, then a
  fixed frame or a length-prefixed variable frame (length at offset 2), capped
  by the packet DB. Listeners are gnet TCP in `gateway/app/login.go`,
  `char.go`, `map.go`, dispatched by `dispatch.go`.
- Ports live in `internal/config/config.go:152-156`, mirrored in
  `config.yaml:40-44` (`login_port` 6900, `char_port` 6121, `map_port` 5121).
- Per-connection auth is cached on the event loop via `c.Context()`
  (ADR `0002-conn-context-auth-on-eventloop.md`).
- Opcodes and lengths resolve from the installed source pack at boot
  (ADR `0004-source-pack-is-the-protocol-authority.md`): `third_party/rathenaThailand`
  (PACKETVER 20250604) or `third_party/rathena`, selected by `client_source`
  and `client_variant` (`internal/config/config.go:179-182`).
- The browser client is a separate GPL-3.0 program (ES modules, Vite, WebGL)
  that speaks RO frames over a WebSocket; it is not a new wire protocol.

## CONSTRAINTS

- **Not a second PACKETVER.** The client reads its own `clientinfo.xml`; the
  server reads the source pack. Both must be configured to `20250604`. No
  negotiation exists on the wire.
- **Not a GRF or data-server change.** This plan covers the RO wire protocol
  only; serving GRF, WASM, and rendering assets is out of scope.
- **No vendoring.** The client checkout is operator-supplied; fixtures are
  generated at check time, never committed, so the GPL boundary stays intact.
- **Least mechanism.** Reuse the existing handlers through one small connection
  interface. No second dispatcher, protocol layer, or packet database.
- **One canonical owner per fact.** The source pack owns opcodes and lengths;
  the client's tables are the conformance oracle, not a second server input.
- **No behavior change on the TCP path.** Existing gateway tests stay green.

## DONE_WHEN

- `scripts/verify-robrowser.sh <client-checkout> --require` exits 0 at the
  20250604 target with zero opcode, length, or offset disagreements.
- `scripts/accept-robrowser.sh` completes the WebSocket sequence in section 4
  with the client's own frame shapes, no browser required.
- `task fmt-check`, `task lint`, `task vet`, unit tests, and the gateway
  integration suite pass.
- The TCP path is unchanged: no existing test changes behavior.

## 1. Transport — one frame stream, two adapters

`WebSocket.js` opens `ws://<host>:<port>/` with `binaryType = 'arraybuffer'`
and sends the packet buffer unchanged. The receive path is a ring buffer keyed
on the two-byte opcode and the offset-2 length, not on message boundaries. One
message may carry one frame (the client sends one per packet); the server may
write one frame per message. **Add no wrapper, length prefix, or per-message
header.**

### Recommendation: in-process adapter

Add a WebSocket listener that reuses the existing `OnTraffic` handlers through
a narrow connection interface. Do not run `wsproxy.js` or a loopback TCP bridge
in production.

The connection methods the gateway uses are `AsyncWrite`, `Write`,
`InboundBuffered`, `SetDeadline`, `Peek`, `Context`, `SetReadDeadline`, `Next`,
`Discard`, `Close`, `SetWriteDeadline`, `SetContext`, `RemoteAddr`. Introduce
`type Conn interface` (`gateway/app/conn.go`), implement it over `gnet.Conn`
and over the WebSocket stream, and change the `gnet.Conn` parameters at:

| File | Lines | Site |
|---|---|---|
| `gateway/app/login.go` | 78 | `OnTraffic` |
| `gateway/app/char.go` | 176, 228 | `OnTraffic`, `unhandledSkip` |
| `gateway/app/map.go` | 608, 684, 1116 | `OnTraffic`, `unhandledSkip`, `Start` |
| `gateway/app/dispatch.go` | 55, 237, handler table | `frameLen`, `variableFrameLen`, every handler |
| `gateway/app/recover.go` | 34, 45 | `closeOnPanic`, `closeOnPanicAction` |
| `internal/app/app.go` | 94-102 | three `Start` calls |
| `internal/app/composition.go` | 231-247 | listener construction |

The gnet adapter keeps `gnet.Conn`; the WebSocket adapter owns the socket and
buffers until a full frame exists. `RemoteAddr` returns the HTTP peer so the
login limiter (`login.go:78-95`) still keys per IP; trust `X-Forwarded-For`
only behind a configured proxy.

Lazy alternative, rejected for production: a loopback bridge that dials the
TCP listener per WebSocket connection. It is a few hundred lines and no
handler churn, but hides the peer IP (the limiter sees `127.0.0.1`), cannot
enforce origin, and adds a hop. Use it only as a spike.

**Library.** `coder/websocket` v1.8.x: named already (`README.md:68`,
`docs/roadmap.md:99`), zero dependencies (`go.mod` declares only the module and
`go 1.26`), repo targets Go 1.27. Hand-rolling handshake, masking, ping/pong,
and close is roughly 600 lines of security-sensitive code; not worth it. This
is the only new dependency.

### Material finding — the advertised address byte order is wrong (confirmed)

The lead's research said the repo's fixed encoders write the bytes the browser
reads correctly, so no change was needed. Opening the client, the source pack,
and the repository history refutes that; the finding is now confirmed, not a
suspicion. The repo's current bytes are the exact reverse of the source pack's
bytes.

- The source pack is the anchor. `char_server.ip = htonl(host_order)`
  (`third_party/rathenaThailand/src/login/loginclif.cpp:137`), with the port
  set through `ntows(htons(port))`. Compiled from the fork's own
  `PACKET_AC_ACCEPT_LOGIN_sub` for 127.0.0.1 / port 6121, the bytes are ip
  `7f 00 00 01`, port `e9 17`. The source's server and the native client are
  known to interoperate with exactly those bytes.
- The repo writes the reverse: `127.0.0.1` becomes `01 00 00 7f`. `ipToWire`
  (`internal/modules/gateway/app/login.go:194`) returns
  `binary.BigEndian.Uint32` = `0x7f000001`, and the encoders write that value
  with `binary.LittleEndian.PutUint32` (`pkg/ro/packet/encode.go:168`,
  `pkg/ro/packet/char_encode.go:177`) — the little-endian image of a
  host-order integer, i.e. the source's octets reversed. The port bytes
  `e9 17` already match and must not change.
- The browser reads the field little-endian (`readULong` is
  `getUint32(offset, true)`, `utils/BinaryReader.js:127`) and renders it by
  writing the integer back through a `Uint32Array` and joining the bytes
  (`Network/NetworkManager.js:684`). Run that exact pair on the two candidate
  orders: source bytes `7f 00 00 01` dial `127.0.0.1`; repo bytes
  `01 00 00 7f` dial `1.0.0.127`.
- Commit `83d71df` ("the address bytes were reversed — the client dialed the
  wrong host") introduced the current order and moved the wire bytes AWAY from
  the source pack's order. Its parent already used the little-endian encoders
  and returned `binary.LittleEndian.Uint32(ip4)`, so the wire bytes were
  `7f 00 00 01` — identical to the source pack. `83d71df` changed `ipToWire`
  to `binary.BigEndian.Uint32`, producing the reversed `01 00 00 7f`.
- `pkg/ro/packet/address_bytes_test.go` was added by that commit and pins the
  reversed bytes: `pkg/ro/packet/address_bytes_test.go:38` asserts
  `01 00 00 7f`, and the decode model at
  `pkg/ro/packet/address_bytes_test.go:114` reads the 4 bytes as a
  little-endian uint32, then emits the octets most-significant-first. That
  model is internally self-consistent, but no verified client implements it:
  roBrowser reads the opposite pair, and the source pack produces the opposite
  bytes. The previous "fix" and its test model are both suspect.

The fix is to write the address octets in network octet order — the octets of
the IPv4 address, in order — not as the little-endian image of a host-order
integer; the port stays exactly as it is. Concretely, for `127.0.0.1` the field
must be `7f 00 00 01` with port `e9 17`. Change all three address encoders and
the test model together; the unit test must decode the field the way the
browser does (little-endian uint32, then octets most-significant-first) and
assert `127.0.0.1`. Land it after step 1, so the conformance script can see the
disagreement.

**Open question, sharpened.** No check in this repository establishes the
native client's read model for these 4 bytes. The source pack's bytes are the
anchor and roBrowser's reader is measured, but before merging the change must
be reproduced against a live native client. If that client reads the field the
way `pkg/ro/packet/address_bytes_test.go` models it, then the native client's
dial is currently wrong too — a separate defect this plan does not fix.

The client's 128-byte `unknown[128]` is an override: if it contains `:`,
`ip:port` is split from it (`Network/PacketStructure.js:13948`). The fork
memsets it zero (`loginclif.cpp:144`) and the repo writes zeros
(`pkg/ro/packet/encode.go:180`), so the client falls back to the numeric field.
That is why the numeric order matters. The string path accepts only a dotted
IPv4, not a hostname, so it is not a general fix.

## 2. PACKETVER, variant, and charset

**PACKETVER.** No negotiation. `GameEngine.js:297-305` reads `packetver` from
`clientinfo.xml`; `LoginEngine.js:91-100` assigns it to `PACKETVER.value`. The
server resolves the same value from its source pack. A mismatch is silent
stream desynchronization, not a handshake error. Document one value:
`20250604`, source `thailand`.

**Variant.** The browser's tables are `packets<year>_len_main.js`, i.e. MAIN.
Reuse `client_variant: main`; add no new variant value. Note: the repo defaults
to `re` (`internal/config/config.go:322`, `config.yaml:64`) while ADR
`0001-single-packetver-thai-classic.md` describes the MAIN path. That
disagreement is out of this unit's scope; the browser deployment must set
`main` explicitly, and the owning unit must reconcile it.

**Charset.** The client is charset-aware per server entry. `CA_LOGIN` carries
`clienttype`, which the client sets to the server's `langtype`
(`LoginEngine.js:335,346`); `0x05` maps to `windows-874`
(`Utils/CodepageManager.js:135-137`), and `smartDecode` tries UTF-8 first with
that legacy fallback (`CodepageManager.js:14-24`). The native Thai client uses
CP874. So the codepage is a **per-connection property derived from the login
frame**, not a global config. Capture `CALoginRequest.ClientType`
(`pkg/ro/packet/login_parse.go:42,60`), store it on the connection auth context
(ADR `0002-conn-context-auth-on-eventloop.md`), and pass it to the codec at
text boundaries. `pkg/ro/textenc/textenc.go:24-30` is the single owner and has
no production call sites today. Blast radius: chat, character and guild names,
party and mail titles, NPC dialog. One seam in the gateway codec.

## 3. The protocol conformance problem

The server encodes with the source pack's tables. The client decodes with its
own: structure offsets from `Network/PacketVersions.js` through
`PacketVerManager`, lengths from `Packets/packets<year>_len_main.js` through
`PacketLength`. If they disagree on any opcode the server sends, the client
loses frame boundaries and desynchronizes. Correct bytes for one packet are not
enough. The check must be executable and compare the set the server actually
emits, not the whole database.

`scripts/verify-robrowser.sh [checkout] [--require]`:

1. Resolve the structure version as the client does: `PacketVerManager` returns
   the last registered version at or below the target. The last entry is
   `20211103`, so `20250604` resolves to `20211103` for structures
   (`Network/PacketVerManager.js:24-38`, `PacketVersions.js:5923`).
2. Resolve the length table by the client's year bucket
   `packetver >= year * 10000`; `20250604` selects `packets2025_len_main.js`
   (`Network/PacketLength.js:80-101`).
3. Parse the client's structure and year length tables.
4. Compare against `pkg/ro/protocol/generated/thailand/` for every
   server-to-client opcode the gateway can emit.
5. Fail on: an emitted opcode missing from the client; a fixed-length
   disagreement; a fixed/variable disagreement; an offset disagreement for a
   structure the server encodes and the client parses.
6. When the checkout is absent, print `SKIP robrowser: <path> not checked out`
   and continue, mirroring `scripts/verify-protocolgen.sh:43-46`. `--require`
   turns the skip into a failure so CI cannot silently pass.

## 4. Acceptance harness

A Go test that acts as the browser using the client's exact frame shapes. It
needs no browser or rendering. Command:
`go test -tags integration ./internal/modules/gateway/app -run TestRobrowserEndToEnd`,
wrapped as `scripts/accept-robrowser.sh` and a Task target.

| Leg | Client sends | Server replies |
|---|---|---|
| login | `CA_LOGIN` `0x0064`, 55 | `AC_ACCEPT_LOGIN` `0x0ac4`, 64 + 160·N |
| char | `CH_ENTER` `0x0065`, 17 | char list |
| char | `CH_SELECT_CHAR` `0x0066`, 3 | `HC_NOTIFY_ZONESVR` `0x0ac5`, 156 |
| map | `CZ_ENTER` `0x0072`, 19 | map enter and self spawn |
| map | `CZ_NOTIFY_ACTORINIT` `0x007d`, 2 | `ZC_MAPPROPERTY_R2` and post-load burst |

The test asserts: every frame parses with the client's year length table; the
sequence completes within a timeout; the advertised address decodes, by the
client's own algorithm, to the WebSocket host and port; the char and map
connections dial the advertised address, not a configured one.

## 5. Steps

Each step is independently committable and green.

| # | Change | Proves | DONE |
|---|---|---|---|
| 1 | `scripts/verify-robrowser.sh`, no runtime change | Emitted set against the client tables | Exits 0; per-opcode agreement |
| 2 | Fix the IP encoders (`encode.go`, `char_encode.go`) and the test model in `address_bytes_test.go` together | Browser dials the advertised host | Unit test decodes via the client algorithm; step 1 reports the disagreement; TCP green |
| 3 | `gateway/app/conn.go`; handlers take `Conn` | Seam with zero behavior change | Existing suites pass |
| 4 | WebSocket login listener (`gateway/app/ws.go`), origin, read limit, limiter | `CA_LOGIN` over WS | `TestRobrowserLogin` |
| 5 | Char over WS; advertise WS char port per transport | `CH_ENTER`, list, `CH_SELECT_CHAR`, `HC_NOTIFY_ZONESVR` | `TestRobrowserChar` |
| 6 | Map over WS; advertise WS map port | `CZ_ENTER`, `LoadEndAck` | `TestRobrowserMap` |
| 7 | Per-connection codepage from `clienttype`, wired through `textenc` | CP874 and UTF-8 text round-trip | `TestCodepagePerConnection` |
| 8 | `wss`/TLS config, origin allowlist, document `socketProxy` | CSWSH closed; mixed content avoided | Config and origin tests |
| 9 | Acceptance harness | Whole path, browser-shaped | `scripts/accept-robrowser.sh` exits 0 |
| 10 | Amend ADR `0001-single-packetver-thai-classic.md` and roadmap | Records the second family | Separate unit; not edited here |

Steps 2 and 3 may swap. Step 1 should land first because it turns the
conformance assumption into a check.

## 6. Risks and unknowns

- **Version-resolution gap.** Structure offsets resolve to `20211103`, lengths
  to the 2025 table. Found by the conformance script; if an emitted structure
  changed between the two, the client misparses even when lengths agree.
- **The 2025 length table is the de-facto parser authority.** Found by a
  desync on one opcode when the server's table differs.
- **Address byte order — confirmed defect.** The repo's bytes `01 00 00 7f`
  are the reverse of the source pack's `7f 00 00 01`; commit `83d71df`
  introduced the reversal and its test pins it. The native client's read model
  is still unverified here: reproduce on a live native client before merge, and
  treat a native-client dial defect as a separate fix if it reads via the
  pinned model. Fixed by changing the encoders and
  `pkg/ro/packet/address_bytes_test.go` together in step 2, after step 1 can
  see the disagreement.
- **Char and map reachability in a browser.** The client dials the advertised
  address and hardcodes `ws://`. Found by serving the page over HTTPS: mixed
  content blocks the dial. `socketProxy` is the escape hatch.
- **Text encoding divergence.** Found by a Thai chat round-trip between browser
  and native client.
- **Unknown-opcode desync.** Found by the conformance script and a captured
  session; an opcode the client's table omits breaks the next frame.
- **`unknown[128]` override.** Found by populating it; only a dotted IPv4 plus
  port works, so it cannot carry a hostname.
- **Keepalive traffic.** The client sends `CA_CONNECT_INFO_CHANGED` and
  `CZ_NOTIFY_ACTORINIT`; the server must skip or answer without desync. Found
  by leaving a browser idle.
- **Origin and CSWSH.** Any page can open a WebSocket to any host. Found by a
  cross-origin page; the fix is an origin allowlist, not CORS alone.
- **GPL boundary.** Found by adding the checkout to CI; keep it out of the
  tree and generate fixtures at check time.

## 7. Evidence

| Claim | Client path | Repo path |
|---|---|---|
| Raw RO frames over `ws://host:port/` | `roBrowserLegacy:src/Network/SocketHelpers/WebSocket.js` | — |
| Parse per own tables, not message boundaries | `roBrowserLegacy:src/Network/NetworkManager.js:474-506` | — |
| Structures fall back to last registered `20211103` | `roBrowserLegacy:src/Network/PacketVerManager.js:24-38`, `PacketVersions.js:5923` | — |
| Length table by year bucket | `roBrowserLegacy:src/Network/PacketLength.js:80-101` | — |
| `20250604` in the 2025 table (`0x0064` 55, `0x0ac4` variable) | `roBrowserLegacy:src/Network/Packets/packets2025_len_main.js:18,4140` | — |
| PACKETVER from `clientinfo.xml` | `roBrowserLegacy:src/Engine/GameEngine.js:297-305`, `LoginEngine.js:91-100` | — |
| Char to advertised address | `roBrowserLegacy:src/Engine/CharEngine.js:78-81` | `gateway/app/char.go:393-398` |
| Map to advertised address | `roBrowserLegacy:src/Engine/CharEngine.js:842`, `MapEngine.js:161-166` | `gateway/app/char.go:415-427` |
| IP read little-endian, rendered by `longToIP` | `roBrowserLegacy:src/Utils/BinaryReader.js:127`, `Network/NetworkManager.js:684` | `pkg/ro/packet/encode.go:168` |
| Source pack bytes: ip `7f 00 00 01`, port `e9 17` for 127.0.0.1 | `third_party/rathenaThailand/src/login/loginclif.cpp:137` | `pkg/ro/packet/address_bytes_test.go` |
| Repo bytes are their reverse: ip `01 00 00 7f`, port `e9 17` | `roBrowserLegacy:src/Utils/BinaryReader.js:127`, `Network/NetworkManager.js:684` | `pkg/ro/packet/encode.go:168`, `pkg/ro/packet/char_encode.go:177` |
| Commit `83d71df` reversed the wire bytes; its test model (LE uint32, octets MSB-first) matches no verified client | — | `pkg/ro/packet/address_bytes_test.go:38`, `pkg/ro/packet/address_bytes_test.go:114` |
| 128-byte `ip:port` override only on `:` | `roBrowserLegacy:src/Network/PacketStructure.js:13948-13987` | `pkg/ro/packet/encode.go:180` |
| `htonl` bytes are octets in order | `third_party/rathenaThailand/src/login/loginclif.cpp:137` | `internal/modules/gateway/app/login.go:194` |
| `langtype` to charset | `roBrowserLegacy:src/Utils/CodepageManager.js:108-137` | `pkg/ro/textenc/textenc.go:24-30` |
| CA_LOGIN carries `clienttype` | `roBrowserLegacy:src/Engine/LoginEngine.js:335,346` | `pkg/ro/packet/login_parse.go:42,60` |
| Ports and source/variant config | — | `internal/config/config.go:152-156,179-182` |
| Frame cap and rate limiting | — | `docs/security-audit.md:36,95-101,109` |
| Library choice, checkout skip | — | `README.md:68`, `docs/roadmap.md:99`, `scripts/verify-protocolgen.sh:43-46` |

## 8. Status

NOT STARTED. No adapter, listener, script, or test here exists. The address
byte-order finding in section 1 is confirmed against the source pack and
roBrowser's reader, but must still be reproduced on a live native client before
it is merged.
