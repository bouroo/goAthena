# Plans

Each plan records a committed, executable work plan for a change too large for one compact session: the decisions, the check that proves it done, and the ordered steps. The plan is the canonical owner of its work's steps; `docs/roadmap.md` records status.

## Index

| Plan | Status | What it covers |
|---|---|---|
| [protocolgen-refactor.md](protocolgen-refactor.md) | DONE | `cmd/protocolgen` probe scaffolding: one owner for the compiler invocation, the probe workspace, and the resolution preamble; `scripts/verify-protocolgen.sh` pins the output. |
| [robrowser-legacy.md](robrowser-legacy.md) | NOT STARTED | roBrowserLegacy as a second client family over WebSocket: transport adapter, PACKETVER and charset findings, conformance script, acceptance harness. |

## Format

New plans follow the shape in `robrowser-legacy.md`: a status banner; GOAL / CONTEXT / CONSTRAINTS / DONE_WHEN; an executable conformance check; an acceptance harness; ordered steps each with its own DONE command; risks; and an evidence table that anchors every claim to a repository or client path.