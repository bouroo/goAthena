package world

import (
	"github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// Player is what the map role hands the shard when a character enters.
type Player struct {
	// ID is the actor id, which rAthena takes from the account id.
	ID     uint32
	CharID uint32
	Name   string
	Map    string
	Sess   *net.Session
	Char   persistence.Character
	// Inventory is the character's stored rows, in slot order: the equip mask
	// on each one decides what the status matrix gets, and an item use or
	// equip updates them through the map role's repository.
	Inventory []persistence.Item
	// Storage is the account's kafra rows, read on entry so opening the
	// window needs no database round trip.
	Storage []persistence.Item
	X, Y    uint16
	Dir     uint8
	Speed   uint16
	// Entry is the ZC_NOTIFY_STANDENTRY11 that makes the character appear. A
	// nil Entry is built from Char.
	Entry []byte
}

// maxSteps bounds a plan the way rAthena's MAX_WALKPATH bounds a path
// (src/map/path.hpp:14, 32 cells).
const maxSteps = 32

// stepCost is how long one cell takes: the walk speed, with a diagonal step
// costing MOVE_DIAGONAL_COST/MOVE_COST times that (src/map/unit.cpp:232,
// src/map/path.hpp:11).
func stepCost(speed uint16, x0, y0, x1, y1 uint16) int {
	if x0 != x1 && y0 != y1 {
		return int(speed) * 14 / 10
	}
	return int(speed)
}

func sign(v int) int {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	}
	return 0
}

// AddPlayer registers a character: its own client gets its entry first
// (clif_spawn), then everyone in the AOI is told about it, and it is told about
// everyone already there (clif_parse_LoadEndAck's map_foreachinallarea).
func (s *Shard) AddPlayer(p Player) {
	s.Call(func() {
		e := &entity{
			id: p.ID, kind: kindPlayer, m: s.mapFor(p.Map),
			x: p.X, y: p.Y, dir: p.Dir, name: p.Name, entry: p.Entry,
			sess: p.Sess, charID: p.CharID, known: make(map[uint32]bool),
		}
		e.look = appearanceOf(p.Char, 0)
		e.char = p.Char
		e.inv = p.Inventory
		e.storage = p.Storage
		e.loadout = loadoutOf(e.inv, s.items)
		e.loadout.aspdBase = s.baseASPD(e.char.Class, e.loadout.weaponType)
		e.stats = playerStats(&e.char, e.loadout)
		e.stats.player = true
		e.stats.dmotion = 0
		e.hp = int32(p.Char.HP) //nolint:gosec // the schema is uint32
		if e.hp < 1 {
			e.hp = int32(p.Char.MaxHP) //nolint:gosec // same
		}
		e.atkDelay = playerAttackDelay(e.stats.agi, e.stats.dex, e.loadout.baseASPD())
		e.look.speed = p.Speed
		if e.look.speed == 0 {
			e.look.speed = protocol.DefaultWalkSpeed
		}
		e.look.xSize, e.look.ySize = playerGrid, playerGrid
		if p.Entry == nil {
			buildEntry(e)
		}
		s.sendTo(e, e.entry)
		s.add(e)
		// Everyone already in the square, in id order.
		for _, id := range e.m.grid.around(int(e.x), int(e.y), AreaSize) {
			other, ok := s.ents[id]
			if !ok || other.id == e.id || !withinArea(int(e.x), int(e.y), int(other.x), int(other.y)) {
				continue
			}
			// A walker is advertised by its walking entry, the way
			// clif_getareachar_unit picks the packet from the walk timer.
			e.known[other.id] = true
			s.sendTo(e, other.entry)
			if other.isPlayer() {
				other.known[e.id] = true
				s.sendTo(other, e.entry)
			}
		}
	})
}

// RemovePlayer drops a character and reports where it stood, so the caller can
// persist the position.
func (s *Shard) RemovePlayer(id uint32) (x, y uint16, mapName string, ok bool) {
	s.Call(func() {
		e, found := s.ents[id]
		if !found || !e.isPlayer() {
			return
		}
		x, y, mapName, ok = e.x, e.y, e.m.name, true
		s.remove(e)
	})
	return x, y, mapName, ok
}

// Position reports an entity's cell.
func (s *Shard) Position(id uint32) (x, y uint16, ok bool) {
	s.Call(func() {
		if e, found := s.ents[id]; found {
			x, y, ok = e.x, e.y, true
		}
	})
	return x, y, ok
}

// Walk starts a walk for a player. It reports false when the client cannot act
// or no cell of the requested path is reachable, which the fork answers with
// silence (clif_parse_WalkToXY drops the request).
func (s *Shard) Walk(id uint32, tx, ty uint16) (moved bool) {
	s.Call(func() {
		e, ok := s.ents[id]
		if !ok || !e.isPlayer() || e.look.sitting || (e.x == tx && e.y == ty) {
			return
		}
		path := s.planPath(e, tx, ty)
		if len(path) == 0 {
			return
		}
		moved = true
		e.dir = calcDir(e.x, e.y, path[0].x, path[0].y, e.dir)
		e.walkPath = path
		e.stepAt = s.clock + int64(stepCost(e.look.speed, e.x, e.y, path[0].x, path[0].y))
		s.walkStartPackets(e)
	})
	return moved
}

// planPath is the v1 path: single steps toward the destination, each checked
// against the grid. rAthena runs a bounded A* (path_search); in the open a
// straight line is what a client click produces, and a blocked cell ends the
// plan at the last reachable step instead of refusing the whole request.
func (s *Shard) planPath(e *entity, tx, ty uint16) []cell {
	// A blocked destination is a request path_search refuses outright
	// (unit_walktoxy returns 0 and the client hears nothing).
	if !s.walkable(e.m.name, int(tx), int(ty)) {
		return nil
	}
	var path []cell
	x, y := int(e.x), int(e.y)
	for range maxSteps {
		if x == int(tx) && y == int(ty) {
			return path
		}
		next, ok := s.stepToward(e.m.name, x, y, int(tx), int(ty))
		if !ok {
			// A wall on every candidate ends the plan here, at the last
			// cell the client can reach.
			return path
		}
		path = append(path, next)
		x, y = int(next.x), int(next.y)
	}
	// Past MAX_WALKPATH the fork refuses the walk instead of shortening it
	// (unit_walktoxy: `wpd.path_len > battle_config.max_walk_path`).
	if x != int(tx) || y != int(ty) {
		return nil
	}
	return path
}

// stepToward is one cell of a plan: the diagonal when both axes still need a
// step, the straight step otherwise, and the remaining axis when the diagonal
// is a wall. ok is false when every candidate is blocked.
func (s *Shard) stepToward(mapName string, x, y, tx, ty int) (cell, bool) {
	dx, dy := sign(tx-x), sign(ty-y)
	candidates := [][2]int{{x + dx, y + dy}, {x + dx, y}, {x, y + dy}}
	for _, c := range candidates {
		if (c[0] == x && c[1] == y) || !s.walkable(mapName, c[0], c[1]) {
			continue
		}
		return cell{x: uint16(c[0]), y: uint16(c[1])}, true //nolint:gosec // clamped by the grid
	}
	return cell{}, false
}

// walkStartPackets sends the two packets a walk start produces: the walking
// notification to the actor's own client (clif_walkok, ZC_NOTIFY_PLAYERMOVE)
// and the walking entry to everyone else (clif_move -> clif_set_unit_walking,
// ZC_NOTIFY_MOVEENTRY11). Both advertise the walk's destination, which is what
// WBUFPOS2's second cell is.
func (s *Shard) walkStartPackets(e *entity) {
	if len(e.walkPath) == 0 {
		return
	}
	dest := e.walkPath[len(e.walkPath)-1]
	move := protocol.ZCNotifyMove{MoveStartTime: s.wireClock()}
	protocol.PackMoveData(move.Path[:], e.x, e.y, dest.x, dest.y, 8, 8)
	pkt, err := move.Encode()
	if err != nil {
		s.logger().Error("world: encode player move", "err", err)
		return
	}
	s.sendTo(e, pkt)

	entry := e.look.moveEntry(e.id, e.charID, cell{x: e.x, y: e.y}, dest, s.wireClock(), objectTypePC, e.name)
	for _, other := range e.m.players {
		if other.id == e.id || !other.known[e.id] {
			continue
		}
		s.sendTo(other, entry)
	}
}

// wireClock is the shard clock as the uint32 the packets carry; it wraps the
// way rAthena's uptime tick does.
func (s *Shard) wireClock() uint32 {
	return uint32(s.clock) //nolint:gosec // intentional truncation, see above
}

// Turn stores a new facing and tells the area, as clif_parse_ChangeDir ->
// clif_changed_dir does with AREA_WOS.
func (s *Shard) Turn(id uint32, dir uint8, headDir uint16) {
	s.Call(func() {
		e, ok := s.ents[id]
		if !ok || dir > 7 {
			return
		}
		e.dir = dir
		e.look.headDir = headDir
		pkt, err := protocol.ZCChangeDir{ID: e.id, HeadDir: headDir, Dir: dir}.Encode()
		if err != nil {
			s.logger().Error("world: encode change dir", "err", err)
			return
		}
		for _, other := range e.m.players {
			if other.id == e.id || !other.known[e.id] {
				continue
			}
			s.sendTo(other, pkt)
		}
	})
}

// Sit stores the sitting state and tells the area, as clif_sitting and
// clif_standing do with AREA (the actor included: the client refreshes its own
// state from the same packet).
func (s *Shard) Sit(id uint32, sitting bool) {
	s.Call(func() {
		e, ok := s.ents[id]
		if !ok {
			return
		}
		e.look.sitting = sitting
		e.walkPath = nil // pc_cant_act stops the walk
		typ := protocol.ActStandUp
		if sitting {
			typ = protocol.ActSitDown
		}
		pkt, err := protocol.ZCNotifyAct{SrcID: e.id, Type: typ}.Encode()
		if err != nil {
			s.logger().Error("world: encode sit", "err", err)
			return
		}
		s.sendTo(e, pkt)
		for _, other := range e.m.players {
			if other.id == e.id || !other.known[e.id] {
				continue
			}
			s.sendTo(other, pkt)
		}
	})
}
