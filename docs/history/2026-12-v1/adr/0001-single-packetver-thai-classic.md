# ADR 0001: Target a single PACKETVER (Thai Classic 20250604), not multi-client

- **Status:** Accepted
- **Date:** 2026-08-09
- **Commit:** `d257fd5`

## Context

- rAthena gates packet formats, opcodes, and obfuscation on a compile-time `PACKETVER` macro; four variants (`PACKETVER`, `PACKETVER_MAIN_NUM`, `PACKETVER_RE_NUM`, `PACKETVER_ZERO_NUM`) distinguish the main, renewal, and zero (pre-re) clients.
- First compatibility target: the Thai Classic client (`ClientROThailand`) at `PACKETVER 20250604` — a single, fixed, post-cutoff version on the MAIN path with no RE range set (`pkg/ro/packet/char.go:17-26`).
- `20250604` is strictly greater than `20180307`, so `KeysForVersion` returns `(0,0,0)` (`pkg/ro/crypto/obfuscation.go:111-121`, `pkg/ro/crypto/obfuscation_keys.go:220`).
- The packet-id stream codec becomes an identity transform — no per-session key scheduling, no encode/decode state machine on the hot path.
- Core compatibility thesis: keep the *protocol and data* identical while re-expressing the server in idiomatic Go.

## Decision

- Build for **one** PACKETVER (`20250604`) only.
- Packet databases are hand-curated for the Thai Classic slice (`NewCharServerDB` et al. in `pkg/ro/packet/`) rather than generated for arbitrary versions; the crypto package's identity path is the only one exercised in production.
- The `packetdb` parser's single-value `ForPacketVer` evaluation treats all `*_NUM` predicates against that one integer (`pkg/ro/packetdb/doc.go:30-41`).

## Consequences

- **Positive:** No stream-crypto state on the gnet eventloop; simpler, faster codec path. A smaller, auditable packet surface. EXP rides the 64-bit `ZC_LONGLONGPAR_CHANGE` (`0x0acb`) rather than the legacy 32-bit form.
- **Negative:** roBrowser / WebSocket and any non-Thai-Classic client are **not yet supported**; no client-adapter code exists. The roBrowserLegacy plan (`docs/plans/robrowser-legacy.md`) scopes that to the WebSocket transport and a conformance check: the browser client reads its own `PACKETVER` from `clientinfo.xml`, so there is no wire negotiation and the server side is operator configuration. Lifting the single-PACKETVER assumption for other client families remains deferred; the `packetdb` doc marks per-session selection "deferred to N2" (`pkg/ro/packetdb/doc.go:27-28`).
- **Note:** `pkg/ro/packetdb/doc.go:41` references a "D-012 in the project decision log" that does not exist in the repo; this ADR supersedes that dangling reference.

## Amendment

- **2026-11-09:** the single-PACKETVER decision above stands. The multi-client gap recorded in "Negative" is now scoped as a WebSocket transport plus conformance-check problem, not a version-negotiation problem; the work is recorded in `docs/plans/robrowser-legacy.md`, and no code has been written.
- The ADR's MAIN framing and the repo default disagree: `client_variant` defaults to `re` (`internal/config/config.go:322`, `config.yaml:64`), so a deployment selecting the 20250604 tables sets `main` explicitly (plan §2). This amendment records the disagreement; it does not change the decision.

## References

- `docs/roadmap.md` §1 (Executive summary)
- `pkg/ro/packet/char.go:17-26`, `pkg/ro/packet/char.go:75-87`
- `pkg/ro/crypto/obfuscation.go:111-121`, `pkg/ro/crypto/obfuscation_keys.go:214-220`
- `pkg/ro/packetdb/doc.go:30-41`