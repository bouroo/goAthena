package world

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
)

// Shard owns every piece of mutable world state and is the only goroutine that
// touches it. Handlers post a closure with Post or Call; the closure runs on the
// shard goroutine, and replies leave through each session's out queue
// (gonet.Session.Send), which is a channel send and so safe from here.
//
// cmds is the only way in, and assertOwner enforces it in tests.
type Shard struct {
	cmds chan func()
	done chan struct{}

	// clock is the simulation clock in milliseconds since the shard started.
	clock int64

	maps   map[string]*mapState
	ents   map[uint32]*entity
	spawns []*spawnState
	npcs   []NPC
	served map[string]bool
	timers []*timer

	nextMob  uint32
	nextItem uint32
	seed     uint64

	grids map[string]*mapcache.Map
	mobs  *data.Mobs
	items *data.Items
	jobs  *data.JobStats
	// exp answers SP_NEXTBASEEXP/SP_NEXTJOBEXP and the level-up loop's
	// requirements. Nil leaves both at 0 and never levels a character up.
	exp *data.ExpTable
	// statPoints is statpoint.yml's cumulative table. Nil grants none.
	statPoints *data.StatPoints
	attrFix    *data.AttrTable
	sizeFix    data.SizeTable
	log        *slog.Logger

	respawnMS  int64
	dropItem   uint32
	dropAmount uint16
	// persist writes a player's live HP and experience row. Nil means the
	// shard does not save mid-session and only the map role's own save runs.
	persist func(persistence.Character)
	// handoff is the map role's cross-shard redirect. Nil refuses a warp to a
	// map this shard does not serve.
	handoff func(Handoff)
	manual  bool
	debug   bool
	owner   int64
}

// ShardConfig is what a shard needs at boot.
type ShardConfig struct {
	// Grids are the walkable grids of the served maps.
	Grids map[string]*mapcache.Map
	// Spawns are the parsed spawn lines of every served map.
	Spawns []SpawnPoint
	// NPCs are the parsed script NPCs of every served map.
	NPCs []NPC
	// Served is the set of maps this shard answers for. A script warp to a
	// map outside it needs the zone handoff and is refused (M9).
	Served map[string]bool
	// RespawnMS is the delay a spawn line without its own delay uses. Its
	// default is npc_parse_mob's 5000 (src/map/npc.cpp:5222); the fork's
	// battle_config.mob_respawn_time is the floor (1000,
	// conf/battle/monster.conf:333) and the loader enforces it.
	RespawnMS int64
	// DropItem and DropAmount are the fallback loot of a mob the database
	// does not know. A mob with a mob_db.yml row drops that row's table
	// instead; these keys survive so a deployment without the database still
	// leaves loot on the floor.
	DropItem   uint32
	DropAmount uint16
	// Persist saves a player's row after a death and an experience grant, so
	// a crash between a kill and the disconnect loses nothing. Nil is valid.
	Persist func(persistence.Character)
	// Handoff sends a player to another shard. The shard calls it on its own
	// goroutine, so the lookup and the save never stall the tick. Nil keeps
	// the M8 refusal for a map outside Served.
	Handoff func(Handoff)
	// Mobs and Items supply the entity stats and the drop's item type. Nil is
	// valid: every mob then gets the packet defaults and a drop is IT_ETC.
	Mobs  *data.Mobs
	Items *data.Items
	// Jobs supplies the per-job weight and attack delay. Nil means the
	// fist's 500 ms and a 0 max weight.
	Jobs *data.JobStats
	// Exp answers the next level's requirement. Nil leaves both at 0.
	Exp *data.ExpTable
	// StatPoints is statpoint.yml: the status points a level-up grants. Nil
	// grants none, which is what a tree without the file reports.
	StatPoints *data.StatPoints
	// AttrFix is db/pre-re/attr_fix.yml: elemental damage modifiers. Nil
	// leaves elemental damage at 100%.
	AttrFix *data.AttrTable
	// SizeFix is db/size_fix.yml + db/pre-re/size_fix.yml: weapon size
	// modifiers. Nil leaves size damage at 100%.
	SizeFix data.SizeTable
	Log     *slog.Logger
	// ManualTicks keeps run's ticker off, so a test drives Advance itself.
	ManualTicks bool
	// Debug enables the owner-goroutine assertion.
	Debug bool
}

// timer is one scheduled callback. The shard scans its timer slice every
// bucket: at M5 scale (a dead mob plus a floor item per player) that is a
// handful of entries, so a heap would buy nothing.
type timer struct {
	at int64
	fn func()
}

// NewShard starts the shard goroutine and spawns the world's mobs before it
// returns, so the first client never finds an empty map.
func NewShard(ctx context.Context, cfg ShardConfig) *Shard {
	s := newShard(cfg)
	go s.run(ctx)
	s.Call(s.boot)
	return s
}

func newShard(cfg ShardConfig) *Shard {
	s := &Shard{
		cmds:       make(chan func()),
		done:       make(chan struct{}),
		maps:       make(map[string]*mapState),
		ents:       make(map[uint32]*entity),
		nextMob:    mobIDStart,
		nextItem:   itemIDStart,
		grids:      cfg.Grids,
		mobs:       cfg.Mobs,
		items:      cfg.Items,
		jobs:       cfg.Jobs,
		exp:        cfg.Exp,
		statPoints: cfg.StatPoints,
		attrFix:    cfg.AttrFix,
		sizeFix:    cfg.SizeFix,
		log:        cfg.Log,
		respawnMS:  cfg.RespawnMS,
		dropItem:   cfg.DropItem,
		dropAmount: cfg.DropAmount,
		persist:    cfg.Persist,
		handoff:    cfg.Handoff,
		manual:     cfg.ManualTicks,
		debug:      cfg.Debug,
	}
	if s.respawnMS <= 0 {
		s.respawnMS = 5000
	}
	if s.dropItem == 0 {
		s.dropItem = 909 // Jellopy, db/pre-re/item_db_etc.yml
	}
	if s.dropAmount == 0 {
		s.dropAmount = 1
	}
	// The shard clock starts at the process uptime so the packets it stamps
	// (ZC_NOTIFY_PLAYERMOVE, ZC_NOTIFY_MOVEENTRY11) share the epoch
	// ZC_ACCEPT_ENTER and ZC_NOTIFY_TIME already use.
	s.clock = int64(now())
	for i := range cfg.Spawns {
		s.spawns = append(s.spawns, &spawnState{point: cfg.Spawns[i]})
	}
	s.npcs = cfg.NPCs
	s.served = cfg.Served
	return s
}

// run is the shard goroutine: commands and ticks, nothing else.
func (s *Shard) run(ctx context.Context) {
	s.owner = goroutineID()
	defer close(s.done)

	var ticks <-chan time.Time
	if !s.manual {
		t := time.NewTicker(TickInterval * time.Millisecond)
		defer t.Stop()
		ticks = t.C
	}
	for {
		select {
		case <-ctx.Done():
			return
		case fn := <-s.cmds:
			s.assertOwner()
			fn()
		case <-ticks:
			s.assertOwner()
			s.advance(TickInterval)
		}
	}
}

// Call posts fn to the shard and waits for it. It returns without running fn
// once the shard stopped.
func (s *Shard) Call(fn func()) {
	done := make(chan struct{})
	select {
	case s.cmds <- func() { fn(); close(done) }:
	case <-s.done:
		return
	}
	select {
	case <-done:
	case <-s.done:
	}
}

// Post queues fn without waiting for it.
func (s *Shard) Post(fn func()) {
	select {
	case s.cmds <- fn:
	case <-s.done:
	}
}

// boot creates the map state of every spawn line and populates it.
func (s *Shard) boot() {
	for _, sp := range s.spawns {
		m := s.mapFor(sp.point.Map)
		m.spawns = append(m.spawns, sp)
		for range sp.point.Count {
			s.spawnMob(sp)
		}
	}
	for i := range s.npcs {
		s.spawnNPC(s.npcs[i])
	}
	if len(s.spawns) > 0 {
		s.logger().Info("world: mobs spawned", "spawn_lines", len(s.spawns))
	}
	if len(s.npcs) > 0 {
		s.logger().Info("world: npcs spawned", "npcs", len(s.npcs))
	}
}

// mapFor returns the state of a map, creating it on first use.
func (s *Shard) mapFor(name string) *mapState {
	if m, ok := s.maps[name]; ok {
		return m
	}
	m := &mapState{name: name, grid: newGrid()}
	s.maps[name] = m
	return m
}

// walkable consults the map cache when this shard has a grid for the map. A
// map without a grid is served unvalidated, the single-node fallback.
func (s *Shard) walkable(mapName string, x, y int) bool {
	g, ok := s.grids[mapName]
	if !ok {
		return true
	}
	return g.Walkable(x, y)
}

// add registers an entity and indexes it.
func (s *Shard) add(e *entity) {
	s.ents[e.id] = e
	e.m.grid.add(e.id, int(e.x), int(e.y))
	if e.kind == kindPlayer {
		e.m.players = append(e.m.players, e)
	}
}

// remove drops an entity from the world and from the AOI index. Callers send
// the matching disappear packet first; see despawn.
func (s *Shard) remove(e *entity) {
	delete(s.ents, e.id)
	e.m.grid.remove(e.id)
	if e.kind != kindPlayer {
		return
	}
	for i, p := range e.m.players {
		if p != e {
			continue
		}
		e.m.players = append(e.m.players[:i], e.m.players[i+1:]...)
		break
	}
	for _, other := range e.m.players {
		if !other.known[e.id] {
			continue
		}
		s.sendTo(other, vanish(e.id, vanishOutOfSight))
		delete(other.known, e.id)
	}
}

// despawn removes an entity, telling the clients that can see it what happened:
// a unit vanishes with ZC_NOTIFY_VANISH, a floor item with ZC_ITEM_DISAPPEAR.
func (s *Shard) despawn(e *entity, typ uint8) {
	pkt := vanish(e.id, typ)
	if e.kind == kindItem {
		pkt = itemDisappear(e.id)
	}
	for _, other := range e.m.players {
		if !other.known[e.id] {
			continue
		}
		s.sendTo(other, pkt)
		delete(other.known, e.id)
	}
	s.remove(e)
}

// schedule runs fn after d milliseconds of shard time.
func (s *Shard) schedule(d int64, fn func()) {
	s.timers = append(s.timers, &timer{at: s.clock + d, fn: fn})
}

// runTimers fires every timer that is due.
//
// The survivors and the timers a callback schedules are collected separately:
// runTimers detaches the list before it runs anything, because a callback that
// calls schedule (a respawn, or the re-armed attack of a mob in a fight) would
// otherwise be appended into the slice being compacted and then dropped when the
// compactor overwrote it.
func (s *Shard) runTimers() {
	if len(s.timers) == 0 {
		return
	}
	due := s.timers
	s.timers = nil
	for _, t := range due {
		if t.at > s.clock {
			s.timers = append(s.timers, t)
			continue
		}
		t.fn()
	}
}

// Advance steps the simulation by d of shard time in whole buckets. It is the
// test hook that makes tick behaviour exact; production ticks come from run's
// ticker.
func (s *Shard) Advance(d time.Duration) {
	buckets := int64(d / (TickInterval * time.Millisecond))
	s.Call(func() { s.advance(buckets * TickInterval) })
}

// Clock reports the simulation clock in milliseconds. A test uses it as
// evidence that a tick actually ran.
func (s *Shard) Clock() (ms int64) {
	s.Call(func() { ms = s.clock })
	return ms
}

func (s *Shard) assertOwner() {
	if !s.debug {
		return
	}
	if gid := goroutineID(); gid != s.owner {
		panic(fmt.Sprintf("world: shard state touched from goroutine %d, owner is %d", gid, s.owner))
	}
}

// goroutineID reads the current goroutine's id out of the runtime's stack
// header ("goroutine 123 [running]:"). Go does not export it; a guard is the
// only consumer.
func goroutineID() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	fields := strings.Fields(string(buf[:n]))
	if len(fields) < 2 {
		return 0
	}
	id, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func (s *Shard) logger() *slog.Logger {
	if s.log != nil {
		return s.log
	}
	return slog.Default()
}

// gonetSession is the part of a client connection a shard needs. The concrete
// type is gonet.Session; the alias keeps the field declaration short.
type gonetSession = gonet.Session
