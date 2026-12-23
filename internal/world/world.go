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

	"go.opentelemetry.io/otel/trace"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/platform/telemetry"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
	"github.com/bouroo/goAthena/internal/zone"
)

// dbTracer scopes the map role's child spans.
var dbTracer = telemetry.Tracer("goathena.world")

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
	// NPCs are the parsed script NPCs, likewise.
	NPCs []NPC
	// Served is the map set this shard answers for. Empty falls back to the
	// Grids keys, which is what a test server has.
	Served map[string]bool
	// RespawnMS is the default respawn delay for a spawn line without one.
	RespawnMS int64
	// DropItem and DropAmount are the fallback loot of a mob mob_db.yml does
	// not know; see ShardConfig.
	DropItem   uint32
	DropAmount uint16
	// Mobs and Items are the game data the entity packets and the drop answer
	// read. Nil is valid; see ShardConfig.
	Mobs *data.Mobs
	// Jobs is job_stats.yml plus job_aspd.yml: the per-job max weight and the
	// base attack delay per weapon type.
	Jobs  *data.JobStats
	Items *data.Items
	// Exp answers the next level's requirement for SP_NEXTBASEEXP and
	// SP_NEXTJOBEXP, and drives the level-up loop. Nil leaves both at 0 and
	// never levels a character up.
	Exp *data.ExpTable
	// StatPoints is statpoint.yml: the status points a base level-up grants.
	// Nil grants none.
	StatPoints *data.StatPoints
	// AttrFix is db/pre-re/attr_fix.yml: elemental damage modifiers.
	// Nil leaves elemental damage at 100%.
	AttrFix *data.AttrTable
	// SizeFix is db/size_fix.yml + db/pre-re/size_fix.yml: weapon size modifiers.
	// Nil leaves weapon size damage at 100%.
	SizeFix data.SizeTable
	// Inventory is the repository a pickup persists the item through.
	Inventory Inventory
	// Storage is the kafra repository: an account's stored rows.
	Storage Storage
	// Spawn is where a character without a stored position starts. A zero
	// value falls back to rAthena's prontera 156,191.
	Spawn Spawn
	// Zones resolves a map name to the shard that serves it, so a script warp
	// to a map this shard does not serve can hand the client over with
	// ZC_NPCACK_SERVERMOVE. Nil refuses such a warp, which is the
	// single-process shape and the test default.
	Zones *zone.Directory
	// Context bounds the work done for one client.
	Context context.Context
	// Log receives the server's own events.
	Log *slog.Logger

	// shardOnce guards the lazy shard a Server without one builds itself.
	shardOnce sync.Once
}

// Inventory is the item repository the role needs: the pickup path writes a
// row through it, the status burst sums the same rows for SP_WEIGHT, and an
// equip, an unequip and an item use rewrite one row. persistence.Items
// satisfies every method.
type Inventory interface {
	InsertInventory(ctx context.Context, charID uint32, it persistence.Item) (uint32, error)
	Inventory(ctx context.Context, charID uint32) ([]persistence.Item, error)
	UpdateInventoryAmount(ctx context.Context, id uint32, amount uint16) error
	UpdateInventoryEquip(ctx context.Context, id uint32, equip uint32) error
	DeleteInventory(ctx context.Context, id uint32) error
}

// Storage is the kafra repository the role needs. persistence.Items satisfies
// it.
type Storage interface {
	Storage(ctx context.Context, accountID uint32) ([]persistence.Item, error)
	InsertStorage(ctx context.Context, accountID uint32, it persistence.Item) (uint32, error)
	UpdateAmount(ctx context.Context, table string, id uint32, amount uint16) error
	Delete(ctx context.Context, table string, id uint32) error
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
	// inv is the character's inventory rows, read once for the status burst
	// and handed to the shard with the player.
	inv []persistence.Item
	// storage is the account's kafra rows, read on entry and handed to the
	// shard with the player.
	storage []persistence.Item
	// shard is the world this connection is registered in, nil before entry.
	shard *Shard
	// handoffMu guards redirected: the shard's redirect goroutine sets it
	// after the destination row is saved and the player detached, and the
	// connection's Closed reads it to leave that row and the online flag
	// alone. One lock over both steps keeps a disconnect from saving the
	// cell being left after the redirect saved the destination.
	handoffMu  sync.Mutex
	redirected bool
}

// Handle serves one decoded client frame. ctx carries the frame's span, so the
// role's child spans link to goathena.frame, and the shard-bound repository
// closures carry it into the shard goroutine.
func (s *Server) Handle(ctx context.Context, sess *gonet.Session, f protocol.Frame) error {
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

	if h, ok := s.handlers()[f.Opcode]; ok {
		return h(ctx, sess, st, f)
	}
	return fmt.Errorf("world: unexpected opcode 0x%04X", f.Opcode)
}

// frameHandler serves one client packet. ctx is the frame's context: it reaches
// the shard-bound repository closures, which open their child spans on the
// shard goroutine.
type frameHandler func(context.Context, *gonet.Session, *state, protocol.Frame) error

// handlers is the client-to-server dispatch table: one entry per opcode the
// map role answers, and every entry is a plain method call.
func (s *Server) handlers() map[uint16]frameHandler {
	return map[uint16]frameHandler{
		protocol.HeaderCZEnter: func(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
			return s.handleEnter(ctx, sess, st, f)
		},
		protocol.HeaderCZLoadEndAck: func(_ context.Context, sess *gonet.Session, st *state, _ protocol.Frame) error {
			return s.handleLoadEnd(sess, st)
		},
		protocol.HeaderCZRequestWalk:     s.handleWalk,
		protocol.HeaderCZChangeDir:       s.handleChangeDir,
		protocol.HeaderCZActionRequest:   s.handleAction,
		protocol.HeaderCZItemPickup:      s.handlePickup,
		protocol.HeaderCZUseItem:         s.handleUseItem,
		protocol.HeaderCZContactNPC:      s.handleContact,
		protocol.HeaderCZNextDialog:      s.handleNext,
		protocol.HeaderCZSelectMenu:      s.handleSelect,
		protocol.HeaderCZInputEditDlg:    s.handleInput,
		protocol.HeaderCZCloseDialog:     s.handleCloseDialog,
		protocol.HeaderCZMoveToStorage:   s.handleMoveToStorage,
		protocol.HeaderCZMoveFromStorage: s.handleMoveFromStorage,
		protocol.HeaderCZCloseStorage:    s.handleCloseStorage,
		protocol.HeaderCZReqWearEquip:    s.handleEquip,
		protocol.HeaderCZReqTakeoffEquip: s.handleUnequip,
		protocol.HeaderCZTickSend: func(_ context.Context, sess *gonet.Session, st *state, _ protocol.Frame) error {
			return s.handleTick(sess, st)
		},
		protocol.HeaderCZRestart: s.handleRestart,
		protocol.HeaderCZBlockingPlayCancel: func(context.Context, *gonet.Session, *state, protocol.Frame) error {
			return nil
		},
		protocol.HeaderCZCashPointItemList: func(context.Context, *gonet.Session, *state, protocol.Frame) error {
			return nil
		},
		protocol.HeaderCZPingLive: func(context.Context, *gonet.Session, *state, protocol.Frame) error {
			return nil
		},
		protocol.HeaderPing: func(context.Context, *gonet.Session, *state, protocol.Frame) error {
			return nil
		},
	}
}

// Closed saves the character and clears the online flag. The session goroutine
// is already finished, so this runs once per connection.
//
// A connection that handed its player to another shard has already had the row
// saved with the destination cell, and the online flag now belongs to the
// target shard's connection: acting on it here would overwrite the redirect's
// position with the cell it was standing on, and clear the flag the re-entry
// just set. The fork's equivalent is chrif_auth_delete, which the map server
// runs before clif_changemapserver precisely so the leaving session is gone
// from memory before the client reconnects (src/map/chrif.cpp:481-500).
func (s *Server) Closed(sess *gonet.Session) {
	st, ok := sess.State.(*state)
	if !ok || !st.authed {
		return
	}
	// The redirect already saved the destination cell and detached the
	// player, and the online flag now belongs to the target shard's
	// connection: both would be undone here, so the disconnect is a no-op.
	st.handoffMu.Lock()
	redirected := st.redirected
	st.handoffMu.Unlock()
	if redirected {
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
	ctx, span := dbTracer.Start(ctx, "db.world.char_save")
	err := s.save(ctx, st)
	span.End()
	if err != nil {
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
func (s *Server) handleEnter(ctx context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if st.authed {
		return errors.New("world: character already entered")
	}
	enter, err := protocol.DecodeCZEnter(f.Body)
	if err != nil {
		return err
	}

	ctx, span := dbTracer.Start(ctx, "db.world.char_load")
	ch, traceParent, code, err := s.authenticate(ctx, enter)
	if link := traceLink(traceParent); link.SpanContext.IsValid() {
		span.AddLink(link)
	}
	span.End()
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

// traceLink returns a span link back to the login session's trace when one was
// recorded.
func traceLink(traceParent string) trace.Link {
	if traceParent == "" {
		return trace.Link{}
	}
	return trace.LinkFromContext(telemetry.ExtractTraceParent(context.Background(), traceParent))
}

// startAsyncItemSpan opens a root span for a shard-goroutine database write,
// linked to the originating frame span so the DB span never outlives its parent.
func startAsyncItemSpan(ctx context.Context) (context.Context, trace.Span) {
	opts := []trace.SpanStartOption{trace.WithNewRoot()}
	if link := trace.LinkFromContext(ctx); link.SpanContext.IsValid() {
		opts = append(opts, trace.WithLinks(link))
	}
	return dbTracer.Start(context.WithoutCancel(ctx), "db.world.item_write", opts...)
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
	storage, err := s.storageRows(s.context(), st.accountID)
	if err != nil {
		return err
	}
	st.storage = storage
	// clif_parse_LoadEndAck's order: the inventory list comes before the stand
	// entry (clif_inventorylist, then weight, then clif_spawn), so the client
	// draws the inventory pane from the first burst it ever sees. The stand
	// entry and the area follow from the shard.
	if err := s.sendInventoryList(sess, st.inv); err != nil {
		return err
	}
	shard.AddPlayer(Player{
		ID: st.accountID, CharID: st.charID, Name: st.char.Name,
		Map: st.mapName, Sess: sess, Char: st.char, Inventory: st.inv,
		Storage: storage,
		X:       st.x, Y: st.y, Dir: st.dir, Speed: protocol.DefaultWalkSpeed,
		Entry: entry,
	})
	st.spawned = true
	return nil
}

// authenticate applies the fork's entry checks: the account and char id must be
// set, the sex byte sane, a live session must carry this login_id1, and the
// character must belong to the account. A non-zero code is the error byte of
// the 0x006A refusal to send.
func (s *Server) authenticate(ctx context.Context, enter protocol.CZEnter) (persistence.Character, string, uint8, error) {
	switch {
	case enter.AccountID == 0:
		return persistence.Character{}, "", refuseBadAccount, nil
	case enter.CharID == 0:
		return persistence.Character{}, "", refuseBadChar, nil
	case enter.Sex > 1:
		return persistence.Character{}, "", refuseBadSex, nil
	}

	record, found, err := s.Sessions.Get(ctx, enter.AccountID)
	if err != nil {
		return persistence.Character{}, "", 0, err
	}
	if !found || record.LoginID1 != enter.AuthCode {
		s.log().Warn("map session refused", "account", enter.AccountID)
		return persistence.Character{}, "", refuseBadAccount, nil
	}

	ch, err := s.Characters.ByID(ctx, enter.CharID)
	if err != nil || ch.AccountID != enter.AccountID {
		s.log().Warn("map character refused", "account", enter.AccountID, "char", enter.CharID, "err", err)
		return persistence.Character{}, record.TraceParent, refuseBadChar, nil
	}
	return ch, record.TraceParent, 0, nil
}

// sendStatus is the initial status burst, in clif_initialstatus's order
// (src/map/clif.cpp:4120-4185): ZC_STATUS first, then one status value per
// packet. The values are the computed matrix, not the stored row, so the
// window shows the equipment's contribution.
//
// ZC_STATUS is the block the client draws the stat-up buttons and the derived
// attack/defence column from; the six "need" bytes are pc_need_status_point's
// cost of one point, and the derived half is pc_leftside_*/pc_rightside_*'s
// non-renewal macros (src/map/pc.hpp:1260-1280).
func (s *Server) sendStatus(sess *gonet.Session, st *state) error {
	ch := &st.char
	rows, err := s.inventory(s.context(), st.charID)
	if err != nil {
		s.log().Warn("map: inventory read for the status burst", "char", st.charID, "err", err)
		rows = nil
	}
	st.inv = rows
	load := loadoutOf(rows, s.Items)
	load.aspdBase = s.baseASPD(ch.Class, load.weaponType)

	if err := sess.Send(mustEncode(statusPacket(*ch, playerStats(ch, load)))); err != nil {
		return err
	}
	if err := s.sendAttributes(sess, ch, rows); err != nil {
		return err
	}
	if err := s.sendVitals(sess, ch); err != nil {
		return err
	}
	return s.sendExperience(sess, ch)
}

// sendAttributes is the ZC_COUPLESTATUS block: the six stored attributes and
// the two weight values, each as a base plus a bonus. plusStatus stays 0
// because v1 has no buffs; max weight is the job's base plus STR*300
// (src/map/status.cpp:3663).
func (s *Server) sendAttributes(sess *gonet.Session, ch *persistence.Character, rows []persistence.Item) error {
	var weight int32
	if s.Items != nil {
		for _, row := range rows {
			if item, ok := s.Items.Get(row.NameID); ok {
				weight += int32(item.Weight) * int32(row.Amount) //nolint:gosec // both bounded
			}
		}
	}
	for _, c := range []protocol.ZCCoupleStatus{
		{Type: uint32(protocol.SPStr), Base: int32(ch.Str)},
		{Type: uint32(protocol.SPAgi), Base: int32(ch.Agi)},
		{Type: uint32(protocol.SPVit), Base: int32(ch.Vit)},
		{Type: uint32(protocol.SPInt), Base: int32(ch.Int)},
		{Type: uint32(protocol.SPDex), Base: int32(ch.Dex)},
		{Type: uint32(protocol.SPLuk), Base: int32(ch.Luk)},
		{Type: uint32(protocol.SPWeight), Base: weight},
		{Type: uint32(protocol.SPMaxWeight), Base: s.maxWeight(data.JobName(ch.Class), int32(ch.Str))},
	} {
		pkt, err := c.Encode()
		if err != nil {
			return err
		}
		if err := sess.Send(pkt); err != nil {
			return err
		}
	}
	return nil
}

// sendVitals is the ZC_PAR_CHANGE block plus Zeny's ZC_LONGPAR_CHANGE:
// clif_updatestatus routes SP_ZENY there because a par change count is signed
// 32-bit and the client reads the wire value as a 32-bit amount either way.
func (s *Server) sendVitals(sess *gonet.Session, ch *persistence.Character) error {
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
	for _, p := range []protocol.ZCParChange{
		{Var: protocol.SPSpeed, Value: int32(protocol.DefaultWalkSpeed)},
		{Var: protocol.SPMaxHP, Value: maxHP},
		{Var: protocol.SPHP, Value: hp},
		{Var: protocol.SPMaxSP, Value: int32(ch.MaxSP)}, //nolint:gosec // see above
		{Var: protocol.SPSP, Value: int32(ch.SP)},       //nolint:gosec // see above
		{Var: protocol.SPBaseLevel, Value: int32(ch.BaseLevel)},
		{Var: protocol.SPJobLevel, Value: int32(ch.JobLevel)},
		{Var: protocol.SPStatusPoint, Value: int32(ch.StatusPoint)}, //nolint:gosec // see above
		{Var: protocol.SPSkillPoint, Value: int32(ch.SkillPoint)},   //nolint:gosec // see above
	} {
		pkt, err := p.Encode()
		if err != nil {
			return err
		}
		if err := sess.Send(pkt); err != nil {
			return err
		}
	}
	zeny, err := protocol.ZCLongParChange{Var: protocol.SPZeny, Value: int32(ch.Zeny)}.Encode() //nolint:gosec // zeny is bounded by the schema
	if err != nil {
		return err
	}
	return sess.Send(zeny)
}

// sendExperience is the ZC_LONGLONGPAR_CHANGE block: the two stored totals and
// the two requirements job_exp.yml answers for SP_NEXTBASEEXP/SP_NEXTJOBEXP.
// pc_nextbaseexp/pc_nextjobexp return 0 past the table, which is what an absent
// table reports too.
func (s *Server) sendExperience(sess *gonet.Session, ch *persistence.Character) error {
	var nextBase, nextJob uint64
	if s.Exp != nil {
		job := data.JobName(ch.Class)
		nextBase = s.Exp.BaseToNextLevel(job, int(ch.BaseLevel))
		nextJob = s.Exp.JobToNextLevel(job, int(ch.JobLevel))
	}
	for _, p := range []protocol.ZCLongLongParChange{
		{Var: protocol.SPBaseExp, Value: int64(min(ch.BaseExp, math.MaxInt64))},   //nolint:gosec // clamped above
		{Var: protocol.SPJobExp, Value: int64(min(ch.JobExp, math.MaxInt64))},     //nolint:gosec // clamped above
		{Var: protocol.SPNextBaseExp, Value: int64(min(nextBase, math.MaxInt64))}, //nolint:gosec // clamped above
		{Var: protocol.SPNextJobExp, Value: int64(min(nextJob, math.MaxInt64))},   //nolint:gosec // clamped above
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

// mustEncode is for a packet whose layout is fixed by the protocol package, so
// encoding cannot fail; a failure would be a programming error the tests catch.
func mustEncode(pkt interface{ Encode() ([]byte, error) }) []byte {
	raw, err := pkt.Encode()
	if err != nil {
		panic(err)
	}
	return raw
}

// maxWeight is status_calc_weight's `job_db.get_maxWeight(...) + str*300`
// (src/map/status.cpp:3663). A job the table does not claim reports 0, which is
// what JobDatabase::get_maxWeight returns for an unknown job (pc.cpp:8749).
func (s *Server) maxWeight(job string, str int32) int32 {
	var base int
	if s.Jobs != nil {
		base = s.Jobs.MaxWeight(job)
	}
	return int32(base) + str*300 //nolint:gosec // the YAML weight is bounded
}

// baseASPD is the job's attack delay for a weapon type, from job_aspd.yml.
func (s *Server) baseASPD(class uint16, weapon string) int32 {
	if s.Jobs == nil {
		return fistASPD
	}
	return int32(s.Jobs.BaseASPD(data.JobName(class), weapon)) //nolint:gosec // a YAML delay
}

// inventory reads a character's rows, treating a nil repository as empty.
func (s *Server) inventory(ctx context.Context, charID uint32) ([]persistence.Item, error) {
	if s.Inventory == nil {
		return nil, nil
	}
	return s.Inventory.Inventory(ctx, charID)
}

// storageRows reads an account's kafra rows, treating a nil repository as
// empty.
func (s *Server) storageRows(ctx context.Context, accountID uint32) ([]persistence.Item, error) {
	if s.Storage == nil {
		return nil, nil
	}
	return s.Storage.Storage(ctx, accountID)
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
func (s *Server) handleWalk(_ context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("world: not entered")
	}
	// pc_cant_act: a walk while a dialog or the kafra window is open is
	// dropped without an answer (clif_parse_WalkToXY, src/map/clif.cpp:11413).
	if s.blockAction(st) {
		return nil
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
func (s *Server) handleChangeDir(_ context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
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
func (s *Server) handleAction(_ context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed {
		return errors.New("world: not entered")
	}
	// pc_cant_act covers the sit/stand and attack requests too: the fork
	// drops them silently while a script holds the player.
	if s.blockAction(st) {
		return nil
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
func (s *Server) handlePickup(ctx context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if !st.authed || st.shard == nil {
		return nil
	}
	if s.blockAction(st) {
		return nil
	}
	pickup, err := protocol.DecodeCZItemPickup(f.Body)
	if err != nil {
		return err
	}
	charID := st.charID
	st.shard.Pickup(charID, pickup.ID, func(itemID uint32, amount uint16) (persistence.Item, error) {
		if s.Inventory == nil {
			return persistence.Item{}, errors.New("world: no inventory repository configured")
		}
		// The shard runs this on its own goroutine, so the child span opens
		// here, not on the connection's.
		ctx, span := startAsyncItemSpan(ctx)
		row := persistence.Item{NameID: itemID, Amount: amount, Identify: 1}
		id, err := s.Inventory.InsertInventory(ctx, charID, row)
		span.End()
		row.ID = id
		return row, err
	})
	return nil
}

// handleRestart is CZ_RESTART: a dead client asked to come back. clif_parse_Restart
// (src/map/clif.cpp:11859) sends type 0 to pc_respawn, which stands the character
// and warps it to its save point; type 1 is the character-list request, which
// v1 answers by ending the connection (the char role's list is the entry
// point).
func (s *Server) handleRestart(_ context.Context, sess *gonet.Session, st *state, f protocol.Frame) error {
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
		x, y, mapName, ok, redirected := st.shard.restart(st.accountID)
		if !ok || redirected {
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

// serverIndex is clif.cpp's server_index: the client's inventory slot minus the
// two the client reserves at the front.
func serverIndex(client uint16) int { return int(client) - 2 }

// handleUseItem is CZ_USE_ITEM: the shard owns the inventory, the heal and the
// row write. The repository call travels as a closure, because the shard must
// not hold a database handle.
func (s *Server) handleUseItem(ctx context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if s.blockAction(st) {
		return nil
	}
	if !st.authed || st.shard == nil {
		return nil
	}
	use, err := protocol.DecodeCZUseItem(f.Body)
	if err != nil {
		return err
	}
	st.shard.UseItem(st.accountID, serverIndex(use.Index), func(row persistence.Item, amount uint16, remove bool) error {
		if s.Inventory == nil {
			return errors.New("world: no inventory repository configured")
		}
		// The shard runs this on its own goroutine, so the child span opens
		// here, not on the connection's.
		ctx, span := startAsyncItemSpan(ctx)
		var err error
		if remove {
			err = s.Inventory.DeleteInventory(ctx, row.ID)
		} else {
			err = s.Inventory.UpdateInventoryAmount(ctx, row.ID, amount)
		}
		span.End()
		return err
	})
	return nil
}

// handleEquip is CZ_REQ_WEAR_EQUIP.
func (s *Server) handleEquip(ctx context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if s.blockAction(st) {
		return nil
	}
	if !st.authed || st.shard == nil {
		return nil
	}
	req, err := protocol.DecodeCZReqWearEquip(f.Body)
	if err != nil {
		return err
	}
	st.shard.Equip(st.accountID, serverIndex(req.Index), req.Position, func(row persistence.Item, equip uint32) error {
		if s.Inventory == nil {
			return errors.New("world: no inventory repository configured")
		}
		ctx, span := startAsyncItemSpan(ctx)
		err := s.Inventory.UpdateInventoryEquip(ctx, row.ID, equip)
		span.End()
		return err
	})
	return nil
}

// handleUnequip is CZ_REQ_TAKEOFF_EQUIP.
func (s *Server) handleUnequip(ctx context.Context, _ *gonet.Session, st *state, f protocol.Frame) error {
	if s.blockAction(st) {
		return nil
	}
	if !st.authed || st.shard == nil {
		return nil
	}
	req, err := protocol.DecodeCZReqTakeoffEquip(f.Body)
	if err != nil {
		return err
	}
	st.shard.Unequip(st.accountID, serverIndex(req.Index), func(row persistence.Item, equip uint32) error {
		if s.Inventory == nil {
			return errors.New("world: no inventory repository configured")
		}
		ctx, span := startAsyncItemSpan(ctx)
		err := s.Inventory.UpdateInventoryEquip(ctx, row.ID, equip)
		span.End()
		return err
	})
	return nil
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
