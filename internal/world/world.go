// Package world serves the map role: the client enters here with CZ_ENTER
// after the char role hands it the map endpoint, receives ZC_ACCEPT_ENTER and
// the initial status burst, then walks, turns, sits, and sees the mobs and
// floor items of the map it is on.
//
// This file is the per-connection half: authentication, the status burst, and
// the translation of each client packet into one shard operation. Everything
// shared — entities, the AOI grid, the simulation clock and the spawns — lives
// on the shard goroutine (see doc.go), reached only through Shard.Call.
package world

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
)

// ZC_REFUSE_ENTER error codes, from clif_parse_WantToConnection_sub.
const (
	refuseBadAccount uint8 = 2
	refuseBadChar    uint8 = 3
	refuseBadSex     uint8 = 6
)

// ACCEPT_ENTER / spawn defaults. rAthena writes xSize=ySize=5 for a player and
// ignores both in the client.
const clientGrid = 5

// Characters is the character repository the role needs.
type Characters interface {
	ByID(ctx context.Context, charID uint32) (persistence.Character, error)
	Save(ctx context.Context, ch persistence.Character) error
	SetOnline(ctx context.Context, charID uint32, online bool) error
}

// Server serves the map role.
type Server struct {
	// Characters reads and writes the character's persistent state.
	Characters Characters
	// Sessions holds the login sessions the login role minted. CZ_ENTER
	// carries only the login_id1 the client kept from AC_ACCEPT_LOGIN.
	Sessions session.Store
	// Grids are the walkable grids of the maps this shard serves. A map
	// absent here is served without cell validation, which is the single-node
	// fallback: no map_cache.dat configured.
	Grids map[string]*mapcache.Map
	// Shard is the world state every connection shares. Nil builds one from
	// the rest of the configuration on first use (see EnsureShard).
	Shard *Shard
	// Spawns are the parsed spawn lines. They are handed to a Shard this
	// Server builds itself.
	Spawns []SpawnPoint
	// RespawnMS is the default respawn delay for a spawn line without one.
	RespawnMS int64
	// DropItem and DropAmount are the fallback loot of a mob mob_db.yml does
	// not know; see ShardConfig.
	DropItem   uint32
	DropAmount uint16
	// Mobs and Items are the game data the entity packets and the drop answer
	// read. Nil is valid; see ShardConfig.
	Mobs  *data.Mobs
	Items *data.Items
	// Inventory is the repository a pickup persists the item through.
	Inventory Inventory
	// Spawn is where a character without a stored position starts. A zero
	// value falls back to rAthena's prontera 156,191.
	Spawn Spawn
	// Context bounds the work done for one client.
	Context context.Context
	// Log receives the server's own events.
	Log *slog.Logger

	// shardOnce guards the lazy shard a Server without one builds itself.
	shardOnce sync.Once
}

// Inventory is the item repository the role needs: the pickup path writes a
// row through it, and the status burst sums the same rows for SP_WEIGHT.
// persistence.Items satisfies both methods.
type Inventory interface {
	InsertInventory(ctx context.Context, charID uint32, it persistence.Item) (uint32, error)
	Inventory(ctx context.Context, charID uint32) ([]persistence.Item, error)
}

// Spawn is a map position.
type Spawn struct {
	Map  string
	X, Y uint16
}

// state is the per-connection state of the map role.
type state struct {
	accountID uint32
	charID    uint32
	authed    bool
	char      persistence.Character
	mapName   string
	grid      *mapcache.Map
	x, y      uint16
	dir       uint8
	headDir   uint16
	sitting   bool
	spawned   bool
	// shard is the world this connection is registered in, nil before entry.
	shard *Shard
}

// Handle serves one decoded client frame.
func (s *Server) Handle(sess *gonet.Session, f protocol.Frame) error {
	st, ok := sess.State.(*state)
	if !ok {
		st = &state{}
		sess.State = st
	}

	// Until the client says the map finished loading, the fork's dispatcher
	// drops every packet except CZ_ENTER and CZ_NOTIFY_ACTORINIT
	// (src/map/clif.cpp:25885), so the role does the same.
	if st.authed && !st.spawned && f.Opcode != protocol.HeaderCZLoadEndAck {
		return nil
	}

	switch f.Opcode {
	case protocol.HeaderCZEnter:
		return s.handleEnter(sess, st, f)
	case protocol.HeaderCZLoadEndAck:
		return s.handleLoadEnd(sess, st)
	case protocol.HeaderCZRequestWalk:
		return s.handleWalk(sess, st, f)
	case protocol.HeaderCZChangeDir:
		return s.handleChangeDir(sess, st, f)
	case protocol.HeaderCZActionRequest:
		return s.handleAction(sess, st, f)
	case protocol.HeaderCZItemPickup:
		return s.handlePickup(sess, st, f)
	case protocol.HeaderCZTickSend:
		return s.handleTick(sess, st)
	case protocol.HeaderCZRestart:
		return s.handleRestart(sess, st, f)
	case protocol.HeaderPing:
		return nil
	default:
		return fmt.Errorf("world: unexpected opcode 0x%04X", f.Opcode)
	}
}

// Closed saves the character and clears the online flag. The session goroutine
// is already finished, so this runs once per connection.
func (s *Server) Closed(sess *gonet.Session) {
	st, ok := sess.State.(*state)
	if !ok || !st.authed {
		return
	}
	ctx := s.context()
	if st.shard != nil {
		// The shard owns HP and experience while the character is on the
		// map, so the row saved below carries its live copy rather than the
		// one the client entered with.
		if live, ok := st.shard.PlayerSnapshot(st.accountID); ok {
			st.char.HP, st.char.MaxHP = live.HP, live.MaxHP
			st.char.BaseExp, st.char.JobExp = live.BaseExp, live.JobExp
		}
		// Only the membership goes: st.x/st.y stay the cell the client was
		// last told it occupies, which is the destination of an accepted
		// walk even when the tick has not played it out yet. rAthena saves
		// sd->x/sd->y, the cell it is actually standing on; a disconnect
		// mid-walk is rare enough that the simplification is not worth a
		// second position field.
		st.shard.RemovePlayer(st.accountID)
	}
	if err := s.save(ctx, st); err != nil {
		s.log().Error("save character on disconnect", "account", st.accountID, "char", st.charID, "err", err)
	}
	if err := s.Characters.SetOnline(ctx, st.charID, false); err != nil {
		s.log().Error("clear online flag", "char", st.charID, "err", err)
	}
}

// handleEnter authenticates the client against the session the login role
// minted, loads the character and places it on the map.
//
// rAthena's map server normally learns the character from the char server over
// the inter-server socket (chrif_authok). This tree hands that data round
// through the database and the session store instead, so the checks are the
// same three the fork makes: a live auth record, a character that belongs to
// the account, and a sane sex byte.
func (s *Server) handleEnter(sess *gonet.Session, st *state, f protocol.Frame) error {
	if st.authed {
		return errors.New("world: character already entered")
	}
	enter, err := protocol.DecodeCZEnter(f.Body)
	if err != nil {
		return err
	}
	ctx := s.context()

	ch, code, err := s.authenticate(ctx, enter)
	if err != nil {
		return err
	}
	if code != 0 {
		return s.refuse(sess, code)
	}

	st.accountID, st.charID = enter.AccountID, enter.CharID
	st.char, st.authed = ch, true
	s.place(st)

	if err := s.Characters.SetOnline(ctx, ch.CharID, true); err != nil {
		return err
	}

	accept, err := protocol.ZCAcceptEnter{
		StartTime: s.now(),
		X:         st.x,
		Y:         st.y,
		Dir:       st.dir,
	}.Encode()
	if err != nil {
		return err
	}
	if err := sess.Send(accept); err != nil {
		return err
	}
	if err := s.sendStatus(sess, st); err != nil {
		return err
	}
	s.log().Info("character entered", "account", st.accountID, "char", st.charID,
		"map", st.mapName, "x", st.x, "y", st.y)
	return nil
}

// handleLoadEnd spawns the character. The client sends CZ_NOTIFY_ACTORINIT
// (0x007D) once the map finished loading, and the fork makes the character
// appear only then: clif_parse_LoadEndAck ends in clif_spawn, and the packet
// dispatcher drops every other client packet until that has happened
// (src/map/clif.cpp:25885). Sending the stand entry any earlier is a packet the
// client may discard, which would leave the character invisible.
func (s *Server) handleLoadEnd(sess *gonet.Session, st *state) error {
	if !st.authed || st.spawned {
		return nil
	}
	shard := s.EnsureShard()
	st.shard = shard
	// The shard builds the entry from the same appearance the M4 stand entry
	// used, then sends it to this client before it enumerates the area
	// (clif_parse_LoadEndAck: clif_spawn, then map_foreachinallarea).
	entry, err := s.standEntry(st)
	if err != nil {
		return err
	}
	shard.AddPlayer(Player{
		ID: st.accountID, CharID: st.charID, Name: st.char.Name,
		Map: st.mapName, Sess: sess, Char: st.char,
		X: st.x, Y: st.y, Dir: st.dir, Speed: protocol.DefaultWalkSpeed,
		Entry: entry,
	})
	st.spawned = true
	return nil
}

// authenticate applies the fork's entry checks: the account and char id must be
// set, the sex byte sane, a live session must carry this login_id1, and the
// character must belong to the account. A non-zero code is the error byte of
// the 0x006A refusal to send.
func (s *Server) authenticate(ctx context.Context, enter protocol.CZEnter) (persistence.Character, uint8, error) {
	switch {
	case enter.AccountID == 0:
		return persistence.Character{}, refuseBadAccount, nil
	case enter.CharID == 0:
		return persistence.Character{}, refuseBadChar, nil
	case enter.Sex > 1:
		return persistence.Character{}, refuseBadSex, nil
	}

	record, found, err := s.Sessions.Get(ctx, enter.AccountID)
	if err != nil {
		return persistence.Character{}, 0, err
	}
	if !found || record.LoginID1 != enter.AuthCode {
		s.log().Warn("map session refused", "account", enter.AccountID)
		return persistence.Character{}, refuseBadAccount, nil
	}

	ch, err := s.Characters.ByID(ctx, enter.CharID)
	if err != nil || ch.AccountID != enter.AccountID {
		s.log().Warn("map character refused", "account", enter.AccountID, "char", enter.CharID, "err", err)
		return persistence.Character{}, refuseBadChar, nil
	}
	return ch, 0, nil
}

// sendStatus is the initial status burst. The values are the ones v1 loads: no
// item or skill derived stat exists yet, so this is what clif_updatestatus
// would send from the stored row. Experience rides ZC_LONGLONGPAR_CHANGE
// (0x0ACB): the 32-bit par change would truncate it.
func (s *Server) sendStatus(sess *gonet.Session, st *state) error {
	ctx := s.context()
	ch := &st.char
	speed := protocol.DefaultWalkSpeed
	// The legacy schema bounds the vitals to smallint/uint32 ranges a client
	// reads as int32.
	hp := int32(ch.HP)       //nolint:gosec // see above
	maxHP := int32(ch.MaxHP) //nolint:gosec // see above
	if hp == 0 {
		// clif_updatestatus never lets a live client see 0 HP.
		if maxHP == 0 {
			maxHP = 1
		}
		hp = maxHP / 2
	}
	// The six attributes and the two weight values ride ZC_COUPLESTATUS: the
	// status window shows each as a stored base plus a bonus, so a client that
	// only ever sees ZC_PAR_CHANGE draws an empty STR..LUK panel
	// (clif_initialstatus -> clif_updatestatus, src/map/clif.cpp:4125).
	// plusStatus is 0: no equipment or buffs exist yet.
	weight, maxWeight := s.weights(ctx, st.charID)
	for _, c := range []protocol.ZCCoupleStatus{
		{Type: uint32(protocol.SPStr), Base: int32(ch.Str)},
		{Type: uint32(protocol.SPAgi), Base: int32(ch.Agi)},
		{Type: uint32(protocol.SPVit), Base: int32(ch.Vit)},
		{Type: uint32(protocol.SPInt), Base: int32(ch.Int)},
		{Type: uint32(protocol.SPDex), Base: int32(ch.Dex)},
		{Type: uint32(protocol.SPLuk), Base: int32(ch.Luk)},
		// Weight is the inventory sum; max weight is the job's base plus
		// STR*300 (src/map/status.cpp:3663). The job base needs job_stats.yml,
		// which nothing loads yet, so max weight is 0 and the panel reads
		// "0/0": see docs/handoff.md §4.
		{Type: uint32(protocol.SPWeight), Base: weight},
		{Type: uint32(protocol.SPMaxWeight), Base: maxWeight},
	} {
		pkt, err := c.Encode()
		if err != nil {
			return err
		}
		if err := sess.Send(pkt); err != nil {
			return err
		}
	}

	par := []protocol.ZCParChange{
		{Var: protocol.SPSpeed, Value: int32(speed)},
		{Var: protocol.SPMaxHP, Value: maxHP},
		{Var: protocol.SPHP, Value: hp},
		{Var: protocol.SPMaxSP, Value: int32(ch.MaxSP)}, //nolint:gosec // see above
		{Var: protocol.SPSP, Value: int32(ch.SP)},       //nolint:gosec // see above
		{Var: protocol.SPBaseLevel, Value: int32(ch.BaseLevel)},
		{Var: protocol.SPJobLevel, Value: int32(ch.JobLevel)},
		{Var: protocol.SPStatusPoint, Value: int32(ch.StatusPoint)}, //nolint:gosec // see above
		{Var: protocol.SPSkillPoint, Value: int32(ch.SkillPoint)},   //nolint:gosec // see above
	}
	for _, p := range par {
		pkt, err := p.Encode()
		if err != nil {
			return err
		}
		if err := sess.Send(pkt); err != nil {
			return err
		}
	}
	// Zeny goes through ZC_LONGPAR_CHANGE: clif_updatestatus routes SP_ZENY
	// there because a par change count is signed 32-bit and the wire value is
	// read as a 32-bit amount by the client either way.
	zeny, err := protocol.ZCLongParChange{Var: protocol.SPZeny, Value: int32(ch.Zeny)}.Encode() //nolint:gosec // zeny is bounded by the schema
	if err != nil {
		return err
	}
	if err := sess.Send(zeny); err != nil {
		return err
	}

	// Experience is 64-bit and rides ZC_LONGLONGPAR_CHANGE. The two NEXT*
	// values need job_exp.yml, which nothing loads into this role yet (there
	// is no data-directory setting and third_party/ is out of the image
	// build context), so only the stored totals go out; M7 adds the table and
	// the two requirement packets with it.
	for _, p := range []protocol.ZCLongLongParChange{
		{Var: protocol.SPBaseExp, Value: int64(min(ch.BaseExp, math.MaxInt64))}, //nolint:gosec // clamped above
		{Var: protocol.SPJobExp, Value: int64(min(ch.JobExp, math.MaxInt64))},   //nolint:gosec // clamped above
	} {
		pkt, err := p.Encode()
		if err != nil {
			return err
		}
		if err := sess.Send(pkt); err != nil {
			return err
		}
	}
	return nil
}

// standEntry is the ZC_NOTIFY_STANDENTRY11 that makes the character appear.
func (s *Server) standEntry(st *state) ([]byte, error) {
	ch := &st.char
	sitting := uint8(0)
	if st.sitting {
		sitting = 2
	}
	sex := uint8(1)
	if ch.Sex == "F" {
		sex = 0
	}
	return protocol.ZCStandEntry{
		ID:          st.accountID,
		GID:         st.charID,
		Speed:       protocol.DefaultWalkSpeed,
		Job:         ch.Class,
		Head:        uint16(ch.Hair),
		Weapon:      uint32(ch.Weapon),
		Shield:      uint32(ch.Shield),
		Accessory:   ch.HeadBottom,
		Accessory2:  ch.HeadTop,
		Accessory3:  ch.HeadMid,
		HeadPalette: ch.HairColor,
		BodyPalette: ch.ClothesColor,
		HeadDir:     st.headDir,
		Robe:        ch.Robe,
		Sex:         sex,
		X:           st.x,
		Y:           st.y,
		Dir:         st.dir,
		XSize:       clientGrid,
		YSize:       clientGrid,
		State:       sitting,
		Level:       ch.BaseLevel,
		// clif_set_unit_idle sends -1 for both unless the actor is a mob with
		// the HP-bar config on; a player always gets -1.
		MaxHP: -1,
		HP:    -1,
		Body:  ch.Body,
		Name:  ch.Name,
	}.Encode()
}

// handleWalk hands the request to the shard. clif_parse_WalkToXY ignores the
// packet's direction nibble and drops a request the path cannot reach, so
// nothing is answered here: the shard's own walk start sends ZC_NOTIFY_PLAYERMOVE
// to this client and ZC_NOTIFY_MOVEENTRY11 to the area.
func (s *Server) handleWalk(_ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("world: not entered")
	}
	walk, err := protocol.DecodeCZRequestWalk(f.Body)
	if err != nil {
		return err
	}
	if st.shard == nil {
		return nil
	}
	if st.shard.Walk(st.accountID, walk.X, walk.Y) {
		fromX, fromY := st.x, st.y
		st.x, st.y = walk.X, walk.Y
		st.dir = calcDir(fromX, fromY, walk.X, walk.Y, st.dir)
	}
	return nil
}

// handleChangeDir stores the facing and tells the area, as clif_parse_ChangeDir
// -> clif_changed_dir does with AREA_WOS.
func (s *Server) handleChangeDir(sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("world: not entered")
	}
	dir, err := protocol.DecodeCZChangeDir(f.Body)
	if err != nil {
		return err
	}
	if dir.Dir > 7 {
		return nil
	}
	st.dir = dir.Dir
	st.headDir = dir.HeadDir
	if st.shard != nil {
		st.shard.Turn(st.accountID, dir.Dir, dir.HeadDir)
		return nil
	}
	pkt, err := protocol.ZCChangeDir{ID: st.accountID, HeadDir: dir.HeadDir, Dir: dir.Dir}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// handleAction answers sit, stand and a normal attack. The fork sends the new
// sit state with ZC_NOTIFY_ACT even when the client is already in it ("bugged
// client? just refresh them"), so no state machine is needed. Attack (0) and
// continuous attack (7) both mean one melee swing in v1: the fork's
// unit_attack(src, target, continuous&1) differs only in whether the attack
// timer re-arms, and a mob's retaliation is the same either way. Pickup (1)
// travels as CZ_ITEM_PICKUP, not here.
func (s *Server) handleAction(sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("world: not entered")
	}
	act, err := protocol.DecodeCZActionRequest(f.Body)
	if err != nil {
		return err
	}
	var typ uint8
	switch act.Action {
	case protocol.ActDamage, actRepeatAttack:
		if st.shard != nil {
			st.shard.Attack(st.accountID, act.TargetID)
		}
		return nil
	case protocol.ActSitDown:
		st.sitting = true
		typ = protocol.ActSitDown
	case protocol.ActStandUp:
		st.sitting = false
		typ = protocol.ActStandUp
	default:
		return nil // skills and everything else are out of v1 scope
	}
	if st.shard != nil {
		st.shard.Sit(st.accountID, st.sitting)
		return nil
	}
	pkt, err := protocol.ZCNotifyAct{SrcID: st.accountID, Type: typ}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// handlePickup asks the shard to move a floor item into the inventory.
//
// clif_parse_TakeItem validates the actor, the item and the distance; the shard
// owns all three, so the check and the answer live there. The insert is the
// repository call, passed as a closure because the shard must not hold a
// database handle.
func (s *Server) handlePickup(_ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	pickup, err := protocol.DecodeCZItemPickup(f.Body)
	if err != nil {
		return err
	}
	charID := st.charID
	st.shard.Pickup(charID, pickup.ID, func(itemID uint32, amount uint16) (uint32, error) {
		if s.Inventory == nil {
			return 0, errors.New("world: no inventory repository configured")
		}
		return s.Inventory.InsertInventory(s.context(), charID, persistence.Item{
			NameID: itemID, Amount: amount, Identify: 1,
		})
	})
	return nil
}

// handleRestart is CZ_RESTART: a dead client asked to come back. clif_parse_Restart
// (src/map/clif.cpp:11859) sends type 0 to pc_respawn, which stands the character
// and warps it to its save point; type 1 is the character-list request, which
// v1 answers by ending the connection (the char role's list is the entry
// point).
func (s *Server) handleRestart(sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return nil
	}
	rs, err := protocol.DecodeCZRestart(f.Body)
	if err != nil {
		return err
	}
	switch rs.Type {
	case 0:
		if st.shard == nil {
			return nil
		}
		// The shard places the character and re-announces it with
		// ZC_NOTIFY_STANDENTRY11, so the client sees itself again without a
		// map reload.
		x, y, mapName, ok := st.shard.Restart(st.accountID)
		if !ok {
			return nil
		}
		st.x, st.y, st.mapName, st.sitting = x, y, mapName, false
		st.grid = s.Grids[mapName]
		return nil
	default:
		// Type 1: the client asked for the character list. gnet's close
		// runs Closed, which saves and clears online; the client reconnects
		// to the char role on its own.
		sess.Close()
		return nil
	}
}

// handleTick answers CZ_TICK_SEND the way clif_parse_TickSend does: remember
// the client's clock and send the server's.
func (s *Server) handleTick(sess *gonet.Session, st *state) error {
	if !st.authed {
		return nil
	}
	pkt, err := protocol.ZCNotifyTime{Time: s.now()}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// place picks the login cell: the stored position, else the stored save point,
// else the configured spawn. A blocked cell falls back the same way, which is
// rAthena's pc_lastpoint_special behaviour.
func (s *Server) place(st *state) {
	candidates := []Spawn{
		{Map: st.char.LastMap, X: st.char.LastX, Y: st.char.LastY},
		{Map: st.char.SaveMap, X: st.char.SaveX, Y: st.char.SaveY},
	}
	if g := s.Spawn; g.Map != "" {
		candidates = append(candidates, g)
	} else {
		candidates = append(candidates, Spawn{Map: "prontera", X: 156, Y: 191})
	}
	for _, p := range candidates {
		if p.Map == "" || p.X == 0 || p.Y == 0 {
			continue
		}
		grid := s.Grids[p.Map]
		if grid != nil && !grid.Walkable(int(p.X), int(p.Y)) {
			continue
		}
		st.mapName, st.x, st.y, st.grid = p.Map, p.X, p.Y, grid
		break
	}
	if st.mapName == "" {
		// Every candidate was blocked: enter on the last one rather than
		// strand the client, which is what rAthena's fallback warp does.
		last := candidates[len(candidates)-1]
		st.mapName, st.x, st.y, st.grid = last.Map, last.X, last.Y, s.Grids[last.Map]
	}
	st.dir = st.char.BaseDirection & 7
	st.headDir = 0
}

func (s *Server) save(ctx context.Context, st *state) error {
	ch := st.char
	ch.LastMap, ch.LastX, ch.LastY = st.mapName, st.x, st.y
	ch.BaseDirection = st.dir
	if err := s.Characters.Save(ctx, ch); err != nil {
		return err
	}
	st.char = ch
	return nil
}

// weights is the inventory load and the maximum weight the status window
// shows. Weight is the sum of the stored stacks' itemdb weights, the loop
// status.cpp:3665 runs at auth. Max weight needs the job's base weight
// (job_stats.yml, not loaded here) plus STR*300, so it stays 0 until M7.
func (s *Server) weights(ctx context.Context, charID uint32) (weight, maxWeight int32) {
	if s.Inventory == nil || s.Items == nil {
		return 0, 0
	}
	rows, err := s.Inventory.Inventory(ctx, charID)
	if err != nil {
		s.log().Warn("map: inventory read for weight", "char", charID, "err", err)
		return 0, 0
	}
	for _, row := range rows {
		item, ok := s.Items.Get(row.NameID)
		if !ok {
			continue
		}
		weight += int32(item.Weight) * int32(row.Amount) //nolint:gosec // both bounded by the schema
	}
	return weight, 0
}

// refuse answers a CZ_ENTER the fork rejects: 0x006A with the error code at
// offset 2, then the connection ends (clif_parse_WantToConnection,
// src/map/clif.cpp:10688).
func (s *Server) refuse(sess *gonet.Session, code uint8) error {
	pkt, err := protocol.ZCRefuseEnter{Error: code}.Encode()
	if err != nil {
		return err
	}
	if err := sess.Send(pkt); err != nil {
		return err
	}
	return fmt.Errorf("world: entry refused with code %d", code)
}

// now is the millisecond tick the client's clocks are relative to. rAthena
// sends its uptime tick; time since process start is the same thing, and a
// wrap every 49 days is what rAthena does too.
func (s *Server) now() uint32 { return now() }

func now() uint32 {
	return uint32(time.Since(start).Milliseconds()) //nolint:gosec // intentional truncation, see above
}

var start = time.Now()

// The eight-way facing values, from src/map/path.hpp enum directions.
const (
	dirNorth     uint8 = 0
	dirNorthWest uint8 = 1
	dirWest      uint8 = 2
	dirSouthWest uint8 = 3
	dirSouth     uint8 = 4
	dirSouthEast uint8 = 5
	dirEast      uint8 = 6
	dirNorthEast uint8 = 7
)

// calcDir is map_calc_dir_xy from src/map/map.cpp. The fork compares the two
// axis deltas as thirds; keeping its two branches (east side and west side)
// apart preserves the strict/non-strict boundary on each.
func calcDir(srcX, srcY, x, y uint16, srcDir uint8) uint8 {
	dx := int(x) - int(srcX)
	dy := int(y) - int(srcY)
	switch {
	case dx == 0 && dy == 0:
		return srcDir // knockback_left is off in the fork's config
	case dx > 0:
		return calcDirEast(dx, dy)
	default:
		return calcDirWest(dx, dy)
	}
}

func calcDirEast(dx, dy int) uint8 {
	if dy >= 0 {
		switch {
		case dx >= dy*3:
			return dirEast
		case dx*3 < dy:
			return dirNorth
		default:
			return dirNorthEast
		}
	}
	switch {
	case dx >= -dy*3:
		return dirEast
	case dx*3 < -dy:
		return dirSouth
	default:
		return dirSouthEast
	}
}

func calcDirWest(dx, dy int) uint8 {
	if dy <= 0 {
		switch {
		case dx*3 >= dy:
			return dirSouth
		case dx < dy*3:
			return dirWest
		default:
			return dirSouthWest
		}
	}
	switch {
	case -dx*3 <= dy:
		return dirNorth
	case -dx > dy*3:
		return dirWest
	default:
		return dirNorthWest
	}
}

func (s *Server) context() context.Context {
	if s.Context != nil {
		return s.Context
	}
	return context.Background()
}

func (s *Server) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
