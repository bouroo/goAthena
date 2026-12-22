package world

import (
	"context"
	"encoding/binary"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/zone"
)

// bigGrid is an open size×size map, big enough for a real town's cell.
func bigGrid(name string, size int) *mapcache.Map {
	return &mapcache.Map{Name: name, Xs: int16(size), Ys: int16(size), Cells: make([]mapcache.Cell, size*size)} //nolint:gosec // test size
}

// TestHandoffReentersOnTheTargetShard is M9's whole handshake in one process:
// shard A redirects the client with ZC_NPCACK_SERVERMOVE, and the same login
// session then enters shard B with CZ_ENTER on the map and cell the redirect
// named, while the player is gone from A.
//
// Two real listeners, two shards, one session store and one character table:
// the redirect's destination row is exactly what B's place() reads.
//
//nolint:gocyclo // a linear script: each step is one protocol exchange
func TestHandoffReentersOnTheTargetShard(t *testing.T) {
	const (
		otherMap  = "prontera"
		otherX    = 156
		otherY    = 191
		otherPort = 5122
	)
	dir := zone.New(map[string]zone.Endpoint{
		otherMap: {IP: "127.0.0.1", Port: otherPort},
	}, zone.Endpoint{})

	// Shard A: the demo NPC warps to the other shard.
	shardA, chrs, srvA, _, _, connA := dialogServerZone(t, `{ warp "prontera",156,191; }`, dir)
	var npcID uint32
	shardA.Call(func() {
		for _, e := range shardA.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, connA, protocol.HeaderCZContactNPC, click)

	opcode, body := readPacket(t, connA)
	if opcode != protocol.HeaderZCNpcAckServerMove {
		t.Fatalf("shard A: 0x%04X, want ZC_NPCACK_SERVERMOVE", opcode)
	}
	if got := cString(body[:16]); got != otherMap+".gat" {
		t.Fatalf("shard A: redirect map = %q, want %q", got, otherMap+".gat")
	}
	if x, y := binary.LittleEndian.Uint16(body[16:]), binary.LittleEndian.Uint16(body[18:]); x != otherX || y != otherY {
		t.Fatalf("shard A: redirect cell = %d,%d, want %d,%d", x, y, otherX, otherY)
	}

	// Shard B serves the other map, with the same shared state.
	shardBSrv := &Server{
		Characters: chrs,
		Sessions:   srvA.Sessions,
		Grids:      map[string]*mapcache.Map{otherMap: bigGrid(otherMap, 400)},
		Served:     map[string]bool{otherMap: true},
		Log:        slog.New(slog.DiscardHandler),
	}
	ctxB, cancelB := context.WithCancel(context.Background())
	t.Cleanup(cancelB)
	shardBSrv.Shard = NewShard(ctxB, ShardConfig{
		Grids:       shardBSrv.Grids,
		Served:      shardBSrv.Served,
		Log:         slog.New(slog.DiscardHandler),
		Handoff:     shardBSrv.redirect,
		ManualTicks: true,
	})
	gsB := &gonet.Server{
		Addr: "127.0.0.1:0", Name: "map-b", Table: protocol.TableMap,
		Handler: shardBSrv, Log: slog.New(slog.DiscardHandler),
	}
	if err := gsB.Bind(); err != nil {
		t.Fatalf("shard B Bind: %v", err)
	}
	doneB := make(chan struct{})
	go func() {
		defer close(doneB)
		_ = gsB.Serve(ctxB)
	}()
	t.Cleanup(func() {
		cancelB()
		gsB.Close()
		<-doneB
	})

	// The client reconnects there with the login session it already holds:
	// the same record that authorised shard A authorises shard B.
	connB, err := net.Dial("tcp", gsB.BoundAddr())
	if err != nil {
		t.Fatalf("dial shard B: %v", err)
	}
	defer func() { _ = connB.Close() }()

	write(t, connB, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))
	opcode, accept := readPacket(t, connB)
	if opcode != protocol.HeaderZCAcceptEnter {
		t.Fatalf("shard B: opcode = 0x%04X, want ZC_ACCEPT_ENTER", opcode)
	}
	if x, y, _ := protocol.UnpackPosDir(accept[4:7]); x != otherX || y != otherY {
		t.Fatalf("shard B placed the character at %d,%d, want %d,%d", x, y, otherX, otherY)
	}
	for range statusBurstSize {
		readPacket(t, connB)
	}
	write(t, connB, protocol.HeaderCZLoadEndAck, nil)
	// clif_parse_LoadEndAck sends the inventory list before clif_spawn.
	readItemList(t, connB)
	if opcode, _ := readPacket(t, connB); opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("shard B: after CZ_LOAD_END_ACK opcode = 0x%04X, want the stand entry", opcode)
	}

	// The character is on B and absent from A.
	if x, y, ok := shardBSrv.Shard.Position(testAccountID); !ok || x != otherX || y != otherY {
		t.Fatalf("shard B position = %d,%d (present %v), want %d,%d", x, y, ok, otherX, otherY)
	}
	if x, y, ok := shardA.Position(testAccountID); ok {
		t.Fatalf("player still on shard A at %d,%d after the redirect", x, y)
	}

	// A's disconnect is the redirect's, so it must leave B's row and online
	// flag alone. Wait for the handler to settle, then assert both: a late
	// SetOnline(false) or a save of the cell being left would arrive after
	// the redirect and silently undo it, and only a re-read after the close
	// catches that.
	_ = connA.Close()
	waitFor(t, func() bool {
		saved, ok := chrs.lastSaved()
		return ok && saved.LastMap == otherMap
	}, "the destination row to be the last one saved")
	// The close is asynchronous: give a stray disconnect handler time to run
	// before asserting that it did nothing.
	time.Sleep(200 * time.Millisecond)

	if saved := chrs.get(testCharID); saved.LastMap != otherMap || saved.LastX != otherX || saved.LastY != otherY {
		t.Fatalf("saved row = %q %d,%d, want %q %d,%d",
			saved.LastMap, saved.LastX, saved.LastY, otherMap, otherX, otherY)
	}
	if !chrs.isOnline(testCharID) {
		t.Fatal("the leaving shard cleared the online flag the target shard set")
	}
	if saved, ok := chrs.lastSaved(); ok && saved.LastMap != otherMap {
		t.Fatalf("the leaving shard saved over the redirect: last row %q %d,%d",
			saved.LastMap, saved.LastX, saved.LastY)
	}
}

// TestCrossShardRestartRedirectsAndRevives proves that when a dead player sends
// CZ_RESTART type 0 and SaveMap is served by another shard, the shard redirects
// via ZC_NPCACK_SERVERMOVE and persists full HP at the save point.
func TestCrossShardRestartRedirectsAndRevives(t *testing.T) {
	const (
		otherMap  = "prontera"
		otherX    = 156
		otherY    = 191
		otherPort = 5123
	)
	dir := zone.New(map[string]zone.Endpoint{
		otherMap: {IP: "127.0.0.1", Port: otherPort},
	}, zone.Endpoint{})

	shardA, chrs, _, _, _, connA := dialogServerZone(t, `{ close; }`, dir)
	shardA.Call(func() {
		p := shardA.ents[testAccountID]
		if p == nil {
			t.Fatal("player missing from shard A")
		}
		p.char.SaveMap, p.char.SaveX, p.char.SaveY = otherMap, otherX, otherY
		p.char.MaxHP = 50
		p.hp = 0
		p.dead = true
	})

	write(t, connA, protocol.HeaderCZRestart, []byte{0})

	opcode, body := readPacket(t, connA)
	if opcode != protocol.HeaderZCNpcAckServerMove {
		t.Fatalf("opcode = 0x%04X, want ZC_NPCACK_SERVERMOVE", opcode)
	}
	if got := cString(body[:16]); got != otherMap+".gat" {
		t.Fatalf("redirect map = %q, want %q", got, otherMap+".gat")
	}
	if x, y := binary.LittleEndian.Uint16(body[16:]), binary.LittleEndian.Uint16(body[18:]); x != otherX || y != otherY {
		t.Fatalf("redirect cell = %d,%d, want %d,%d", x, y, otherX, otherY)
	}
	if port := binary.LittleEndian.Uint16(body[24:26]); port != otherPort {
		t.Fatalf("redirect port = %d, want %d", port, otherPort)
	}
	waitFor(t, func() bool {
		saved, ok := chrs.lastSaved()
		return ok && saved.LastMap == otherMap && saved.HP == 50
	}, "revived row saved at the target shard's save point")
	if _, _, ok := shardA.Position(testAccountID); ok {
		t.Fatal("dead player still attached to shard A after cross-shard restart")
	}
}
