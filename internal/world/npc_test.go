package world

import (
	"encoding/binary"
	"net"
	"strings"
	"testing"

	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/zone"
)

// npcFixture is a script NPC beside the test character's 5,5 cell, plus a
// second one holding only a kafra window.
func npcFixture(t *testing.T, body string) NPC {
	t.Helper()
	script, err := compileScript(body, "fixture.txt", 1)
	if err != nil {
		t.Fatalf("compileScript: %v", err)
	}
	return NPC{
		Map: testMap, X: 6, Y: 5, Dir: 4, Name: "Guide", Sprite: 105,
		Script: script, File: "fixture.txt", Line: 1,
	}
}

// TestScriptCompilesTheSubset pins the compiled shape of a body that uses every
// statement the subset accepts.
func TestScriptCompilesTheSubset(t *testing.T) {
	body := `{
		mes "hello";
		next;
		select("Yes:No");
		input @n;
		warp "prontera",156,191;
		close;
	}`
	script, err := compileScript(body, "ok.txt", 7)
	if err != nil {
		t.Fatalf("compileScript: %v", err)
	}
	want := []struct {
		op   op
		text string
	}{
		{opMes, "hello"},
		{opNext, ""},
		{opSelect, "Yes:No"},
		{opInput, ""},
		{opWarp, "prontera"},
		{opClose, ""},
	}
	if len(script.Stmts) != len(want) {
		t.Fatalf("compiled %d statements, want %d: %+v", len(script.Stmts), len(want), script.Stmts)
	}
	for i, w := range want {
		if script.Stmts[i].Op != w.op || script.Stmts[i].Text != w.text {
			t.Fatalf("statement %d = %+v, want op %d text %q", i, script.Stmts[i], w.op, w.text)
		}
	}
	if script.Stmts[3].Var != "@n" {
		t.Fatalf("input variable = %q, want @n", script.Stmts[3].Var)
	}
	if script.Stmts[4].X != 156 || script.Stmts[4].Y != 191 {
		t.Fatalf("warp cell = %d,%d, want 156,191", script.Stmts[4].X, script.Stmts[4].Y)
	}
}

// TestScriptRejectsUnsupportedStatement is the load contract: a statement
// outside the subset fails with file:line and names the statement.
func TestScriptRejectsUnsupportedStatement(t *testing.T) {
	body := "{ mes \"hi\";\n if (@x) { set @y, 1; } }"
	_, err := compileScript(body, "bad.txt", 12)
	if err == nil {
		t.Fatal("compileScript: want an error for an unsupported statement")
	}
	if !strings.Contains(err.Error(), "bad.txt:12:") {
		t.Fatalf("error = %v, want it to name bad.txt:12", err)
	}
	if !strings.Contains(err.Error(), "unsupported statement") {
		t.Fatalf("error = %v, want it to name the unsupported statement", err)
	}
}

// TestParseNPCsSkipsDuplicatesAndKeepsScripts checks the file half: a
// duplicate(...) line is skipped, a script line is compiled and a map outside
// the served set is dropped after parsing.
func TestParseNPCsSkipsDuplicatesAndKeepsScripts(t *testing.T) {
	src := "// comment\n" +
		"prontera,1,1,0\tduplicate(Demo)\tOther\t-1\tDemo\n" +
		"prt_fild08,203,200,4\tscript\tGuide#fild08::DemoGuide\t105,{\n" +
		"\tmes \"Welcome.\";\n" +
		"\tnext;\n" +
		"\tclose;\n" +
		"}\n" +
		"izlude,1,1,0\tscript\tElsewhere\t105,\t{ close; }\n"
	npcs, err := parseNPCs(strings.NewReader(src), "fixture.txt", map[string]bool{"prt_fild08": true})
	if err != nil {
		t.Fatalf("parseNPCs: %v", err)
	}
	if len(npcs) != 1 {
		t.Fatalf("parsed %d NPCs, want 1 (the served map's): %+v", len(npcs), npcs)
	}
	n := npcs[0]
	if n.Name != "Guide" {
		t.Fatalf("name = %q, want Guide (the #/:: tag is stripped)", n.Name)
	}
	if n.Map != "prt_fild08" || n.X != 203 || n.Y != 200 || n.Dir != 4 || n.Sprite != 105 {
		t.Fatalf("npc = %+v, want prt_fild08 203,200 dir 4 sprite 105", n)
	}
	if len(n.Script.Stmts) != 3 || n.Script.Stmts[0].Op != opMes {
		t.Fatalf("script = %+v, want mes, next, close", n.Script.Stmts)
	}
}

// TestParseNPCsRejectsAMonsterLine pins that the NPC loader refuses a spawn
// line rather than half-loading a file, the mirror of the mob loader's rule.
func TestParseNPCsRejectsAMonsterLine(t *testing.T) {
	src := "prt_fild08,0,0\tmonster\tPoring\t1002,3\n"
	_, err := parseNPCs(strings.NewReader(src), "mobs.txt", map[string]bool{"prt_fild08": true})
	if err == nil || !strings.Contains(err.Error(), "mobs.txt:1:") {
		t.Fatalf("error = %v, want a mobs.txt:1 error", err)
	}
}

// TestMenuEntriesCountsEmptyOptions pins menu_countoptions' accounting: an
// empty entry between colons still occupies a number.
func TestMenuEntriesCountsEmptyOptions(t *testing.T) {
	if got := len(menuEntries("Yes:No")); got != 2 {
		t.Fatalf("Yes:No = %d entries, want 2", got)
	}
	if got := len(menuEntries("a::b")); got != 3 {
		t.Fatalf("a::b = %d entries, want 3", got)
	}
}

// dialogServer starts the map role with an NPC at 6,5 — one cell east of the
// character — and a kafra repository.
func dialogServer(t *testing.T, body string) (*Shard, *fakeStorage, *fakeInventory, net.Conn) {
	t.Helper()
	shard, _, srv, store, inv, conn := dialogServerZone(t, body, nil)
	_ = srv
	return shard, store, inv, conn
}

// dialogServerZone is dialogServer with a zone directory, so a warp to a map
// this shard does not serve resolves through it.
func dialogServerZone(t *testing.T, body string, dir *zone.Directory) (*Shard, *fakeCharacters, *Server, *fakeStorage, *fakeInventory, net.Conn) {
	t.Helper()
	inv := &fakeInventory{}
	store := &fakeStorage{inv: inv}
	// The start kit's third row is the Red Potion stack, which is what the
	// storage legs move. IDs start above the Knife and Shirt so the fake's
	// "inventory side" writes are distinguishable.
	inv.rows = []persistence.Item{
		{ID: 1, OwnerID: testCharID, NameID: 1201, Amount: 1, Identify: 1, Equip: 2},
		{ID: 2, OwnerID: testCharID, NameID: 2301, Amount: 1, Identify: 1, Equip: 16},
		{ID: 3, OwnerID: testCharID, NameID: 501, Amount: 10, Identify: 1},
	}
	npc := npcFixture(t, body)
	var srv *Server
	gs, chrs, shard := newServerSetup(t, inv, nil, nil, func(s *Server) {
		srv = s
		s.Storage = store
		s.Zones = dir
		// The shard is already running and its boot has happened, so the
		// NPC is placed through the same call boot makes.
		s.Shard.Post(func() { s.Shard.spawnNPC(npc) })
	})
	conn := dial(t, gs)
	// Enter, then drain the NPC's entry: it is one cell east, inside the
	// 29x29 square.
	enter(t, conn)
	opcode, entry := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("first area packet 0x%04X, want the NPC's entry", opcode)
	}
	if entry[0] != objectTypeNPC {
		t.Fatalf("npc objecttype = %d, want %d (NPC_EVT_TYPE)", entry[0], objectTypeNPC)
	}
	return shard, chrs, srv, store, inv, conn
}

// TestDialogRunsMesNextSelectOverTCP drives the dialog through the wire: click,
// two mes lines and a next, the menu, a pick, then the close.
//
//nolint:gocyclo // one step per wire exchange, in order
func TestDialogRunsMesNextSelectOverTCP(t *testing.T) {
	shard, _, _, conn := dialogServer(t, `{
		mes "Welcome.";
		mes "Pick one.";
		next;
		select("Prontera:Stay");
		mes "Going.";
		close;
	}`)
	var npcID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	if npcID == 0 {
		t.Fatal("no NPC spawned")
	}

	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, conn, protocol.HeaderCZContactNPC, click)

	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCSayDialog {
		t.Fatalf("after CZ_CONTACTNPC: 0x%04X, want ZC_SAY_DIALOG", opcode)
	}
	if text := cString(body[4:]); text != "Welcome." {
		t.Fatalf("first mes = %q, want %q", text, "Welcome.")
	}
	if got := binary.LittleEndian.Uint32(body); got != npcID {
		t.Fatalf("dialog npc = %d, want %d", got, npcID)
	}
	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCSayDialog || cString(body[4:]) != "Pick one." {
		t.Fatalf("second mes: 0x%04X %q", opcode, cString(body[4:]))
	}
	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCWaitDialog {
		t.Fatalf("after the second mes: 0x%04X, want ZC_WAIT_DIALOG", opcode)
	}
	if got := binary.LittleEndian.Uint32(body); got != npcID {
		t.Fatalf("wait dialog npc = %d, want %d", got, npcID)
	}

	// A walk while the dialog is open is dropped with no answer, which is
	// pc_cant_act.
	walk := make([]byte, 3)
	protocol.PackPosDir(walk, 8, 5, 0)
	write(t, conn, protocol.HeaderCZRequestWalk, walk)
	if op, _ := readPacketQuiet(t, conn); op != 0 {
		t.Fatalf("walk during a dialog answered 0x%04X, want silence", op)
	}

	next := make([]byte, 4)
	binary.LittleEndian.PutUint32(next, npcID)
	write(t, conn, protocol.HeaderCZNextDialog, next)
	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderZCMenuList {
		t.Fatalf("after CZ_NEXT_DIALOG: 0x%04X, want ZC_MENU_LIST", opcode)
	}
	if got := cString(body[4:]); got != "Prontera:Stay" {
		t.Fatalf("menu = %q, want %q", got, "Prontera:Stay")
	}

	choice := make([]byte, 5)
	binary.LittleEndian.PutUint32(choice, npcID)
	choice[4] = 1
	write(t, conn, protocol.HeaderCZSelectMenu, choice)
	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderZCSayDialog || cString(body[4:]) != "Going." {
		t.Fatalf("after the pick: 0x%04X %q", opcode, cString(body[4:]))
	}
	if opcode, _ = readPacket(t, conn); opcode != protocol.HeaderZCCloseDialog {
		t.Fatalf("after the last mes: 0x%04X, want ZC_CLOSE_DIALOG", opcode)
	}

	// CZ_CLOSE_DIALOG releases the conversation, so a walk is served again.
	write(t, conn, protocol.HeaderCZCloseDialog, next)
	write(t, conn, protocol.HeaderCZRequestWalk, walk)
	opcode, _ = readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyMove {
		t.Fatalf("walk after the close: 0x%04X, want ZC_NOTIFY_MOVE", opcode)
	}
}

// TestSelectStoresTheOneBasedIndex pins buildin_select's @menu value: the
// client's 1-based choice is stored as-is (script.cpp:5284-5290).
func TestSelectStoresTheOneBasedIndex(t *testing.T) {
	shard, _, _, conn := dialogServer(t, `{
		select("A:B:C");
		next;
	}`)
	var npcID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, conn, protocol.HeaderCZContactNPC, click)
	readPacket(t, conn) // the menu

	choice := make([]byte, 5)
	binary.LittleEndian.PutUint32(choice, npcID)
	choice[4] = 2
	write(t, conn, protocol.HeaderCZSelectMenu, choice)
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCWaitDialog {
		t.Fatalf("0x%04X, want the next statement's wait", opcode)
	}
	if got := shard.menuForTest(testAccountID); got != 2 {
		t.Fatalf("@menu = %d, want 2", got)
	}
}

// menuForTest reads the conversation's @menu, or 0 when it was released.
func (s *Shard) menuForTest(accountID uint32) (menu int32) {
	s.Call(func() {
		if p, ok := s.ents[accountID]; ok && p.dlg != nil {
			menu = p.dlg.vars["@menu"]
		}
	})
	return menu
}

// TestDialogWarpMovesWithinTheShard pins a script warp: the player moves and
// gets ZC_NPCACK_MAPMOVE for a map this shard serves, and nothing for a map it
// does not (the M9 refusal).
//
//nolint:gocyclo // one assertion per wire step, in order
func TestDialogWarpMovesWithinTheShard(t *testing.T) {
	shard, _, _, conn := dialogServer(t, `{ warp "prt_fild08",7,5; }`)
	var npcID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, conn, protocol.HeaderCZContactNPC, click)

	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCNpcAckMapMove {
		t.Fatalf("0x%04X, want ZC_NPCACK_MAPMOVE", opcode)
	}
	if got := cString(body[:16]); got != testMap+".gat" {
		t.Fatalf("warp map = %q, want %q", got, testMap+".gat")
	}
	x, y := binary.LittleEndian.Uint16(body[16:]), binary.LittleEndian.Uint16(body[18:])
	if x != 7 || y != 5 {
		t.Fatalf("warp cell = %d,%d, want 7,5", x, y)
	}
	if x, y, ok := shard.Position(testAccountID); !ok || x != 7 || y != 5 {
		t.Fatalf("shard position = %d,%d (present %v), want 7,5", x, y, ok)
	}

	// A map no shard serves is refused, and the player stays put: the zone
	// directory does not know izlude and this shard has no fallback, so the
	// redirect logs and stops without touching the shard.
	shard2, chrs2, _, _, _, conn2 := dialogServerZone(t, `{ warp "izlude",1,1; }`,
		zone.New(map[string]zone.Endpoint{
			testMap: {IP: "127.0.0.1", Port: 5999},
		}, zone.Endpoint{}))
	var npcID2 uint32
	shard2.Call(func() {
		for _, e := range shard2.ents {
			if e.kind == kindNpc {
				npcID2 = e.id
			}
		}
	})
	click2 := make([]byte, 5)
	binary.LittleEndian.PutUint32(click2, npcID2)
	write(t, conn2, protocol.HeaderCZContactNPC, click2)
	if op, _ := readPacketQuiet(t, conn2); op != 0 {
		t.Fatalf("a warp to an unresolvable map answered 0x%04X, want nothing", op)
	}
	if x, y, ok := shard2.Position(testAccountID); !ok || x != 5 || y != 5 {
		t.Fatalf("position after the refused warp = %d,%d (present %v), want 5,5", x, y, ok)
	}
	if got := chrs2.get(testCharID).LastMap; got != testMap {
		t.Fatalf("saved map after the refused warp = %q, want %q", got, testMap)
	}
}

// TestDialogWarpToAnotherShardRedirects is M9's shard-A half: a script warp to
// a map another shard serves saves the destination cell, removes the player
// from this shard and sends ZC_NPCACK_SERVERMOVE with the endpoint the zone
// directory holds.
func TestDialogWarpToAnotherShardRedirects(t *testing.T) {
	const (
		otherMap  = "prontera"
		otherIP   = "10.20.30.40"
		otherPort = 5122
	)
	dir := zone.New(map[string]zone.Endpoint{
		otherMap: {IP: otherIP, Port: otherPort},
	}, zone.Endpoint{})
	shard, chrs, _, _, _, conn := dialogServerZone(t, `{ warp "prontera",156,191; }`, dir)

	var npcID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, conn, protocol.HeaderCZContactNPC, click)

	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCNpcAckServerMove {
		t.Fatalf("0x%04X, want ZC_NPCACK_SERVERMOVE", opcode)
	}
	if got := cString(body[:16]); got != otherMap+".gat" {
		t.Fatalf("redirect map = %q, want %q", got, otherMap+".gat")
	}
	if x, y := binary.LittleEndian.Uint16(body[16:]), binary.LittleEndian.Uint16(body[18:]); x != 156 || y != 191 {
		t.Fatalf("redirect cell = %d,%d, want 156,191", x, y)
	}
	// htonl(MakeIP(...)): network order, unlike the port.
	if got := body[20:24]; string(got) != string([]byte{10, 20, 30, 40}) {
		t.Fatalf("ip bytes = % X, want 0A 14 1E 28", got)
	}
	// ntows(htons(5122)) on a little-endian host: little-endian.
	if got := binary.LittleEndian.Uint16(body[24:]); got != otherPort {
		t.Fatalf("port = %d, want %d", got, otherPort)
	}

	// The player is gone from this shard, and the saved row carries the
	// destination cell, which is what the target shard will place it on.
	if x, y, ok := shard.Position(testAccountID); ok {
		t.Fatalf("player still on this shard at %d,%d after the redirect", x, y)
	}
	saved := chrs.get(testCharID)
	if saved.LastMap != otherMap || saved.LastX != 156 || saved.LastY != 191 {
		t.Fatalf("saved row = %q %d,%d, want %q 156,191",
			saved.LastMap, saved.LastX, saved.LastY, otherMap)
	}
	if chrs.isOnline(testCharID) {
		// The connection is still open: the client closes it after reading
		// the redirect, and that disconnect must not touch the row.
		t.Log("online flag still set while the redirect connection is open")
	}
}

// TestKafraRoundTripOverTCP is the storage proof: the window opens, the potion
// stack moves in, comes back out, and the fake repository saw every write.
//
//nolint:gocyclo // one assertion per ack, in the fork's order
func TestKafraRoundTripOverTCP(t *testing.T) {
	shard, store, inv, conn := dialogServer(t, `{
		mes "Kafra.";
		next;
		select("Use storage:Cancel");
		storage;
	}`)
	var npcID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, conn, protocol.HeaderCZContactNPC, click)
	readPacket(t, conn) // mes
	readPacket(t, conn) // next button
	next := make([]byte, 4)
	binary.LittleEndian.PutUint32(next, npcID)
	write(t, conn, protocol.HeaderCZNextDialog, next)
	readPacket(t, conn) // menu
	choice := make([]byte, 5)
	binary.LittleEndian.PutUint32(choice, npcID)
	choice[4] = 1
	write(t, conn, protocol.HeaderCZSelectMenu, choice)

	// The window burst: start, (no rows yet), end, count.
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCInventoryStart {
		t.Fatalf("0x%04X, want ZC_INVENTORY_START", opcode)
	}
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCInventoryEnd {
		t.Fatalf("0x%04X, want ZC_INVENTORY_END", opcode)
	}
	if opcode, body := readPacket(t, conn); opcode != protocol.HeaderZCStoreItemCount {
		t.Fatalf("0x%04X, want ZC_NOTIFY_STOREITEM_COUNTINFO", opcode)
	} else if binary.LittleEndian.Uint16(body) != 0 || binary.LittleEndian.Uint16(body[2:]) != maxStorage {
		t.Fatalf("store count = %d/%d, want 0/%d", binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint16(body[2:]), maxStorage)
	}

	// Put one potion in: client index 4 is the stack's inventory slot
	// (server index 2 + 2).
	move := make([]byte, 6)
	binary.LittleEndian.PutUint16(move, 4)
	binary.LittleEndian.PutUint32(move[2:], 1)
	write(t, conn, protocol.HeaderCZMoveToStorage, move)

	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCAddItemToStore {
		t.Fatalf("0x%04X, want ZC_ADD_ITEM_TO_STORE", opcode)
	}
	if got := binary.LittleEndian.Uint32(body[6:]); got != 501 {
		t.Fatalf("added item = %d, want 501", got)
	}
	if got := binary.LittleEndian.Uint32(body[2:]); got != 1 {
		t.Fatalf("added amount = %d, want 1", got)
	}
	if opcode, _ = readPacket(t, conn); opcode != protocol.HeaderZCStoreItemCount {
		t.Fatalf("0x%04X, want the new count after a new slot", opcode)
	}
	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCDeleteItemFromBody {
		t.Fatalf("0x%04X, want ZC_DELETE_ITEM_FROM_BODY", opcode)
	}
	if got := int16(binary.LittleEndian.Uint16(body)); got != protocol.DeleteReasonStorage { //nolint:gosec // signed by design
		t.Fatalf("delete reason = %d, want %d", got, protocol.DeleteReasonStorage)
	}
	// pc_delitem's tail: the lighter inventory.
	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCParChange {
		t.Fatalf("0x%04X, want the weight update", opcode)
	} else if got := binary.LittleEndian.Uint16(body); got != protocol.SPWeight {
		t.Fatalf("par change var = %d, want SP_WEIGHT", got)
	}
	if rows := store.all(); len(rows) != 1 || rows[0].NameID != 501 || rows[0].Amount != 1 {
		t.Fatalf("storage rows = %+v, want 501 x1", rows)
	}
	if rows := inv.rowsSnapshot(); len(rows) != 3 || rows[2].Amount != 9 {
		t.Fatalf("inventory rows = %+v, want the potion stack at 9", rows)
	}

	// Take it back out: client storage index 1 is the first storage row.
	back := make([]byte, 6)
	binary.LittleEndian.PutUint16(back, 1)
	binary.LittleEndian.PutUint32(back[2:], 1)
	write(t, conn, protocol.HeaderCZMoveFromStorage, back)

	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCItemPickupAck {
		t.Fatalf("0x%04X, want ZC_ITEM_PICKUP_ACK", opcode)
	}
	if got := binary.LittleEndian.Uint32(body[4:]); got != 501 {
		t.Fatalf("acked item = %d, want 501", got)
	}
	if body[31] != 0 {
		t.Fatalf("pickup result = %d, want 0", body[31])
	}
	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCParChange {
		t.Fatalf("0x%04X, want the weight update", opcode)
	} else if got := binary.LittleEndian.Uint16(body); got != protocol.SPWeight {
		t.Fatalf("par change var = %d, want SP_WEIGHT", got)
	}
	if opcode, body = readPacket(t, conn); opcode != protocol.HeaderZCDeleteItemFromStore {
		t.Fatalf("0x%04X, want ZC_DELETE_ITEM_FROM_STORE", opcode)
	}
	if got := binary.LittleEndian.Uint16(body); got != 1 {
		t.Fatalf("deleted storage slot = %d, want 1", got)
	}
	if opcode, _ = readPacket(t, conn); opcode != protocol.HeaderZCStoreItemCount {
		t.Fatalf("0x%04X, want the count after the stack emptied", opcode)
	}
	if rows := store.all(); len(rows) != 0 {
		t.Fatalf("storage rows = %+v, want empty", rows)
	}
	// pc_additem merges into the identical stack rather than appending.
	if rows := inv.rowsSnapshot(); len(rows) != 3 || rows[2].Amount != 10 {
		t.Fatalf("inventory rows = %+v, want the potion stack back at 10", rows)
	}

	// CZ_CLOSE_STORE ends the window and the script.
	write(t, conn, protocol.HeaderCZCloseStorage, nil)
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCCloseStore {
		t.Fatalf("0x%04X, want ZC_CLOSE_STORE", opcode)
	}
	if shard.HasDialog(testAccountID) {
		t.Fatal("the dialog survived CZ_CLOSE_STORE")
	}
}

// TestKafraRefusesABadAmount keeps the guard honest: an amount above the stack
// writes nothing and answers nothing.
func TestKafraRefusesABadAmount(t *testing.T) {
	shard, store, _, conn := dialogServer(t, `{ storage; }`)
	var npcID uint32
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindNpc {
				npcID = e.id
			}
		}
	})
	click := make([]byte, 5)
	binary.LittleEndian.PutUint32(click, npcID)
	write(t, conn, protocol.HeaderCZContactNPC, click)
	// The window burst: start, end, count.
	for range 3 {
		readPacket(t, conn)
	}
	move := make([]byte, 6)
	binary.LittleEndian.PutUint16(move, 4)
	binary.LittleEndian.PutUint32(move[2:], 11) // one more than the stack
	write(t, conn, protocol.HeaderCZMoveToStorage, move)
	if op, _ := readPacketQuiet(t, conn); op != 0 {
		t.Fatalf("an oversized move answered 0x%04X, want silence", op)
	}
	if rows := store.all(); len(rows) != 0 {
		t.Fatalf("storage rows = %+v, want none", rows)
	}
}
