package world

import (
	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/protocol"
)

// defaultMobSpeed is used for a mob whose row is missing from mob_db.yml.
const defaultMobSpeed = protocol.DefaultWalkSpeed

// spawnMob creates one mob of a spawn line and places it. The cell choice
// follows mob_spawn (src/map/mob.cpp:1141): a line with coordinates picks a
// reachable cell in its span, a line without spreads over the map. The fork's
// last resort — search the whole map when the centre is blocked — is replaced
// by skipping the spawn and letting the respawn timer try again, which the
// client cannot distinguish.
func (s *Shard) spawnMob(sp *spawnState) {
	p := sp.point
	e := &entity{
		id:    s.nextMob,
		kind:  kindMob,
		m:     s.mapFor(p.Map),
		name:  p.Name,
		dir:   dirSouth,
		spawn: sp,
	}
	s.nextMob++
	e.look = s.mobAppearance(p)
	e.x, e.y = s.spawnCell(e.m, p)
	s.applyMobStats(e, p)
	buildEntry(e)
	sp.alive++
	s.add(e)
	s.announce(e)
}

// applyMobStats fills a mob's combat matrix from mob_db.yml. A mob the
// database does not know keeps the packet defaults and a 1 HP, 1..1 attack
// body so it is still killable and still hits back.
func (s *Shard) applyMobStats(e *entity, p SpawnPoint) {
	m, ok := data.Mob{}, false
	if s.mobs != nil {
		m, ok = s.mobs.Get(p.MobID)
	}
	if !ok {
		m = data.Mob{ID: p.MobID, Level: 1, HP: 1, Attack: 1, Attack2: 1, AttackRange: 1}
	}
	e.stats = mobStats(m)
	e.stats.player = false
	e.stats.dmotion = int32(m.DamageMotion) //nolint:gosec // mob_db uint16
	e.hp = int32(m.HP)                      //nolint:gosec // a mob_db HP fits int32
	e.atkDelay = mobAttackDelay(m)
}

// mobAppearance reads a mob's stats for the two unit packets. A mob missing from
// mob_db.yml still appears: the client needs only the sprite, and the name comes
// from the spawn line, which is what battle_config.override_mob_names: 0 keeps
// (conf/battle/monster.conf:123).
func (s *Shard) mobAppearance(p SpawnPoint) appearance {
	a := appearance{
		job:   uint16(p.MobID), //nolint:gosec // a mob id is its view id
		level: 1,
		speed: defaultMobSpeed,
		// clif_set_unit_idle fills real vitals only for a mob with
		// monster_hp_bars_info on and damage taken (conf/battle/monster.conf:306);
		// at full health it sends -1 for both.
		maxHP: -1,
		hp:    -1,
		xSize: 0, // clif_spawn: a non-player actor gets 0/0
		ySize: 0,
		sex:   1,
	}
	if s.mobs == nil {
		return a
	}
	m, ok := s.mobs.Get(p.MobID)
	if !ok {
		return a
	}
	a.level = uint16(m.Level) //nolint:gosec // mob_db levels fit 16 bits
	if m.WalkSpeed > 0 {
		a.speed = uint16(m.WalkSpeed) //nolint:gosec // bounded by the YAML schema
	}
	a.isBoss = bossFlag(m.Modes)
	return a
}

// bossFlag is BOSSTYPE_MINIBOSS for a boss-mode mob
// (s_mob_db::get_bosstype, src/map/mob.cpp:377); the client draws the boss aura
// from isBoss.
func bossFlag(modes map[string]bool) uint8 {
	if modes["Boss"] {
		return 1
	}
	return 0
}

// spawnCell picks a spawn position. A line with x == 0 && y == 0 spreads over
// the map, which is what npc_parse_mob turns that case into
// (src/map/npc.cpp:5326: x = y = -1, xs = ys = 0).
func (s *Shard) spawnCell(m *mapState, p SpawnPoint) (uint16, uint16) {
	if p.X == 0 && p.Y == 0 {
		return s.randomCell(m, 0, 0, 0, 0)
	}
	if p.XS > 0 && p.YS > 0 {
		return s.randomCell(m, p.X, p.Y, p.XS, p.YS)
	}
	if s.walkable(m.name, int(p.X), int(p.Y)) {
		return p.X, p.Y
	}
	return s.randomCell(m, p.X, p.Y, 3, 3)
}

// randomCell picks a walkable cell in the square spanned by x±xs and y±ys,
// retrying a bounded number of times. A zero span means the whole map, clamped
// inside the border the way map_search_freecell keeps it (src/map/map.cpp:
// "cells 5 cells from the SW edge and 4 from the NE edge are never free").
// Without a grid the map is unvalidated, so the configured point is used.
func (s *Shard) randomCell(m *mapState, x, y, xs, ys uint16) (uint16, uint16) {
	g := s.grids[m.name]
	if g == nil {
		if x == 0 && y == 0 {
			return 156, 191 // rAthena's prontera point: the only sane guess
		}
		return x, y
	}
	loX, hiX := 5, int(g.Xs)-5
	loY, hiY := 5, int(g.Ys)-5
	if x != 0 || y != 0 {
		loX, hiX = int(x)-int(xs), int(x)+int(xs)
		loY, hiY = int(y)-int(ys), int(y)+int(ys)
	}
	clamp := func(v, lo, hi int) int {
		switch {
		case v < lo:
			return lo
		case v > hi:
			return hi
		}
		return v
	}
	loX, hiX = clamp(loX, 1, int(g.Xs)-2), clamp(hiX, 1, int(g.Xs)-2)
	loY, hiY = clamp(loY, 1, int(g.Ys)-2), clamp(hiY, 1, int(g.Ys)-2)
	cx, cy := clamp(int(x), loX, hiX), clamp(int(y), loY, hiY)
	if loX > hiX || loY > hiY {
		return uint16(cx), uint16(cy) //nolint:gosec // clamped to the grid
	}

	// map_search_freecell tries a bounded number of cells, not every cell of
	// the square.
	const tries = 30
	for range tries {
		tx, ty := s.rngInt(loX, hiX), s.rngInt(loY, hiY)
		if g.Walkable(tx, ty) {
			return uint16(tx), uint16(ty) //nolint:gosec // clamped to the grid
		}
	}
	// A centre that is blocked still spawns: M5 would rather have the mob
	// visible on a wall cell than missing, and the walk validation keeps it
	// from moving.
	return uint16(cx), uint16(cy) //nolint:gosec // clamped above
}

// rngInt is the shard's deterministic PRNG: an LCG seeded once, advanced only
// on the shard goroutine, so a test that drives Advance gets a repeatable world.
func (s *Shard) rngInt(lo, hi int) int {
	if hi <= lo {
		return lo
	}
	s.seed = s.seed*6364136223846793005 + 1442695040888963407
	span := uint64(hi - lo + 1)        //nolint:gosec // hi > lo, checked above
	return lo + int((s.seed>>33)%span) //nolint:gosec // bounded by the modulo
}

// announceFall tells the area that an item just hit the floor: clif_dropflooritem
// sends ZC_ITEM_FALL_ENTRY to AREA, which is the drop animation. A client that
// later walks into view gets ZC_ITEM_ENTRY instead (clif_getareachar_item).
func (s *Shard) announceFall(e *entity) {
	pkt, err := protocol.ZCItemFallEntry{
		AID: e.id, ItemID: e.itemID, ItemType: s.itemType(e.itemID),
		Identify: 1, X: e.x, Y: e.y, SubX: 8, SubY: 8, Amount: e.amount,
	}.Encode()
	if err != nil {
		s.logger().Error("world: encode item fall", "err", err)
		return
	}
	for _, other := range e.m.players {
		if !withinArea(int(other.x), int(other.y), int(e.x), int(e.y)) {
			continue
		}
		other.known[e.id] = true
		s.sendTo(other, pkt)
	}
}

// itemType is the numeric client item type of an item id, IT_ETC when the item
// database is not loaded.
func (s *Shard) itemType(itemID uint32) uint16 {
	if s.items == nil {
		return 3
	}
	it, ok := s.items.Get(itemID)
	if !ok {
		return 3
	}
	return itemTypeOf(string(it.Type))
}

// announce sends a newly placed entity to every client that can see it.
func (s *Shard) announce(e *entity) {
	for _, other := range e.m.players {
		if !withinArea(int(other.x), int(other.y), int(e.x), int(e.y)) {
			continue
		}
		other.known[e.id] = true
		s.sendTo(other, e.entry)
	}
}

// killMob removes a mob, drops its loot and schedules its respawn. The damage
// path calls it when HP reaches 0; the M5 test hook still does.
func (s *Shard) killMob(e *entity) {
	if sp := e.spawn; sp != nil {
		if sp.alive > 0 {
			sp.alive--
		}
		delay := sp.point.DelayMS
		if delay <= 0 {
			delay = s.respawnMS
		}
		s.schedule(delay, func() { s.spawnMob(sp) })
	}
	s.despawn(e, vanishDead)
	s.dropLoot(e)
}

// mobsOn counts the live mobs on a map.
func (s *Shard) mobsOn(mapName string) (n int) {
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob && e.m.name == mapName {
				n++
			}
		}
	})
	return n
}

// mobStatsByID reports the stats a mob's entity carries, for the spawn test.
func (s *Shard) mobStatsByID(mobID uint32) (speed uint16, level uint16, ok bool) {
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob && e.spawn != nil && e.spawn.point.MobID == mobID {
				speed, level, ok = e.look.speed, e.look.level, true
				return
			}
		}
	})
	return speed, level, ok
}

// itemsOn lists the floor items of a map, for the drop test.
func (s *Shard) itemsOn(mapName string) (ids []uint32) {
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindItem && e.m.name == mapName {
				ids = append(ids, e.id)
			}
		}
	})
	return ids
}

// _ keeps data imported while M6 grows the mob stat use.
var _ = data.Mob{}
