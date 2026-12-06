// Package world serves the map role: the client enters here with CZ_ENTER,
// receives ZC_ACCEPT_ENTER and the status burst, then walks, turns, sits, and
// sees the mobs and floor items of the map it is on.
//
// # The ownership invariant
//
// From M5 on there is shared mutable world state, so exactly one goroutine owns
// it: the shard started by NewShard. Every read or write of an entity, an AOI
// grid, a timer or the simulation clock happens either inside that goroutine's
// run loop or inside a closure it is running — never anywhere else. Network
// handlers reach it only through Shard.Call (synchronous) and Shard.Post (fire
// and forget); replies travel back through each session's own out queue
// (gonet.Session.Send), a channel send, so it is safe from the shard.
//
// There is no mutex in the game logic. The guard is assertOwner: with
// ShardConfig.Debug set, every state entry point checks that it runs on the
// owner goroutine and panics otherwise. The shard test drives that path from a
// second goroutine and expects the panic. It is an assertion rather than a
// deliberately unsynchronised read because such a read only fails under -race
// when the interleaving is observed, while the assertion is deterministic;
// `go test -race ./...` still covers the production shape, where a
// cross-goroutine touch surfaces as a race on the maps or the clock.
package world

// TickInterval is the shard's tick in milliseconds: 50 Hz, 20 ms buckets.
// rAthena drives walks and mob timers off millisecond timers
// (unit_walktoxy_timer, src/map/unit.cpp:542), so 20 ms is the granularity that
// keeps a step and a respawn on time without a per-event branch.
const TickInterval = 20

// Object type bytes clif_bl_type assigns (src/map/clif.cpp:345): BL_PC is 0x0,
// a BL_MOB whose sprite is not a player class is 0x5 (NPC_MOB_TYPE).
const (
	objectTypePC  uint8 = 0
	objectTypeMob uint8 = 5
	// objectTypeNPC is NPC_EVT_TYPE, which clif_bl_type returns for a BL_NPC
	// whose sprite is not a player class and not a mob id (clif.cpp:368-379;
	// the 20170726+ branch returns 0x6 unless the sprite is a mob_db id).
	objectTypeNPC uint8 = 6
)

// ZC_NOTIFY_VANISH type bytes: CLR_OUTSIGHT and CLR_DEAD (src/map/clif.hpp:356,
// enum clr_type). The client removes the actor from view either way.
const (
	vanishOutOfSight uint8 = 0
	vanishDead       uint8 = 1
)

// actRepeatAttack is DMG_REPEAT (src/map/clif.hpp:699), the continuous-attack
// action the fork treats as the same swing with attack_continue set
// (clif_parse_ActionRequest_sub's `case DMG_NORMAL: case DMG_REPEAT`).
const actRepeatAttack uint8 = 7

// playerGrid is xSize/ySize clif_spawn writes for a player: 5, while every
// other actor gets 0 (`p.xSize = p.ySize = (sd) ? 5 : 0`).
const playerGrid uint8 = 5
