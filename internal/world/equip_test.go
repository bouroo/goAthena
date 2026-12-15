package world

import (
	"context"
	"encoding/binary"
	"log/slog"
	"net"
	"testing"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// dataJobs loads the fork's job tables, or skips.
func dataJobs(t *testing.T) *data.JobStats {
	t.Helper()
	root, err := data.Open("../../third_party/rathenaThailand/db/pre-re")
	if err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	jobs, err := root.LoadJobs()
	if err != nil {
		t.Fatalf("LoadJobs: %v", err)
	}
	return jobs
}

// m7Server is a TCP map server whose character owns the rows given.
func m7Server(t *testing.T, rows []persistence.Item) (*gonet.Server, *fakeInventory) {
	t.Helper()
	inv := &fakeInventory{rows: rows}
	jobs := dataJobs(t)
	gs, _, _ := newServerSetup(t, inv, dataItems(t), nil, func(s *Server) { s.Jobs = jobs })
	return gs, inv
}

// row returns one stored row by its id.
func (f *fakeInventory) row(id uint32) (persistence.Item, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.rows {
		if r.ID == id {
			return r, true
		}
	}
	return persistence.Item{}, false
}

// equip sends CZ_REQ_WEAR_EQUIP for a client slot and position, and reads the
// grant's ack.
func equip(t *testing.T, conn net.Conn, clientIndex uint16, position uint32) []byte {
	t.Helper()
	body := make([]byte, 6)
	binary.LittleEndian.PutUint16(body, clientIndex)
	binary.LittleEndian.PutUint32(body[2:], position)
	write(t, conn, protocol.HeaderCZReqWearEquip, body)
	opcode, ack := readPacket(t, conn)
	if opcode != protocol.HeaderZCReqWearEquipAck {
		t.Fatalf("equip: opcode 0x%04X, want ZC_REQ_WEAR_EQUIP_ACK", opcode)
	}
	return ack
}

// TestEquipValidation covers pc_isequip/pc_equipitem's checks (src/map/pc.cpp:
// 1855-1974, :12116-12300) over the wire: a wrong slot, a level the character
// cannot meet, an item already worn, and the accepted case. The result byte is
// this PACKETVER's enum (OK 0, FAILLEVEL 1, FAIL 2), measured from the fork.
func TestEquipValidation(t *testing.T) {
	rows := []persistence.Item{
		{ID: 1, NameID: 1201, Amount: 1, Identify: 1}, // Knife, Right_Hand, level 1
		{ID: 2, NameID: 2301, Amount: 1, Identify: 1}, // Cotton Shirt, Armor, level 1
		{ID: 3, NameID: 1130, Amount: 1, Identify: 1}, // Nagan, EquipLevelMin 40
	}
	gs, inv := m7Server(t, rows)
	conn := dial(t, gs)
	enter(t, conn)

	// Server slot 1 is the Cotton Shirt (client index 3): ask it for the right
	// hand, which its Armor-only mask does not allow.
	ack := equip(t, conn, 3, 0x2)
	if got := ack[8]; got != protocol.EquipAckFail {
		t.Fatalf("wrong slot: result %d, want %d", got, protocol.EquipAckFail)
	}
	if got := binary.LittleEndian.Uint32(ack[2:]); got != 0 {
		t.Fatalf("wrong slot: wearLocation 0x%X, want 0 on a failure", got)
	}

	// Nagan's EquipLevelMin 40 is above a level-12 Novice (item_db_equip.yml:
	// 822-848).
	ack = equip(t, conn, 4, 0x2)
	if got := ack[8]; got != protocol.EquipAckLowLevel {
		t.Fatalf("low level: result %d, want %d", got, protocol.EquipAckLowLevel)
	}

	// The Knife is accepted: result OK, location the requested bit.
	ack = equip(t, conn, 2, 0x2)
	if got := ack[8]; got != protocol.EquipAckOK {
		t.Fatalf("equip: result %d, want %d", got, protocol.EquipAckOK)
	}
	if got := binary.LittleEndian.Uint32(ack[2:]); got != 0x2 {
		t.Fatalf("equip: wearLocation 0x%X, want EQP_HAND_R 0x2", got)
	}
	if got := binary.LittleEndian.Uint16(ack[6:]); got != 0 { // the Knife has no View
		t.Fatalf("equip: sprite %d, want 0", got)
	}
	// The row's mask is persisted, and the status window follows.
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCStatus {
		t.Fatalf("after the equip: opcode 0x%04X, want ZC_STATUS", opcode)
	}
	if row, ok := inv.row(1); !ok || row.Equip != 0x2 {
		t.Fatalf("stored row = %+v (present %v), want equip 0x2", row, ok)
	}

	// Re-equipping a worn item is refused (pc_equipitem's `equip != 0`).
	ack = equip(t, conn, 2, 0x2)
	if got := ack[8]; got != protocol.EquipAckFail {
		t.Fatalf("already worn: result %d, want %d", got, protocol.EquipAckFail)
	}
}

// TestEquipRaisesStatusAndReplacesTheSlot checks the two side effects that
// matter to a client: ZC_STATUS follows the equip with the weapon's attack, and
// equipping over an occupied slot unequips the occupant first, with its own
// inverted takeoff ack.
func TestEquipRaisesStatusAndReplacesTheSlot(t *testing.T) {
	rows := []persistence.Item{
		{ID: 1, NameID: 1201, Amount: 1, Identify: 1}, // Knife
		{ID: 2, NameID: 1202, Amount: 1, Identify: 1}, // Knife_ (also 17 attack)
	}
	gs, inv := m7Server(t, rows)
	conn := dial(t, gs)
	enter(t, conn)

	// Equip the first Knife, then read the ZC_STATUS it produces.
	ack := equip(t, conn, 2, 0x2)
	if ack[8] != protocol.EquipAckOK {
		t.Fatalf("first equip refused: result %d", ack[8])
	}
	opcode, status := readPacket(t, conn)
	if opcode != protocol.HeaderZCStatus {
		t.Fatalf("after the equip: opcode 0x%04X, want ZC_STATUS", opcode)
	}
	armedAttack := int16(binary.LittleEndian.Uint16(status[14:])) //nolint:gosec // signed by design
	if want := int16(10 + 5 + 17); armedAttack != want {
		t.Fatalf("ZC_STATUS attack = %d, want batk 10 + dex 5 + Knife 17 = %d", armedAttack, want)
	}

	// Equip the second Knife: the first one is taken off first, and its
	// takeoff ack arrives before the new equip's.
	body := make([]byte, 6)
	binary.LittleEndian.PutUint16(body, 3) // client slot of the Knife_
	binary.LittleEndian.PutUint32(body[2:], 0x2)
	write(t, conn, protocol.HeaderCZReqWearEquip, body)
	opcode, off := readPacket(t, conn)
	if opcode != protocol.HeaderZCReqTakeoffEquipAck {
		t.Fatalf("slot replacement: opcode 0x%04X, want the occupant's takeoff ack", opcode)
	}
	if off[6] != 0 {
		t.Fatalf("occupant takeoff flag = %d, want 0 (success is inverted)", off[6])
	}
	if opcode, ack := readPacket(t, conn); opcode != protocol.HeaderZCReqWearEquipAck || ack[8] != protocol.EquipAckOK {
		t.Fatalf("replacement equip: opcode 0x%04X result %d", opcode, ack[8])
	}
	readPacket(t, conn) // its ZC_STATUS
	if row, _ := inv.row(1); row.Equip != 0 {
		t.Fatalf("the replaced Knife kept equip 0x%X", row.Equip)
	}
	if row, _ := inv.row(2); row.Equip != 0x2 {
		t.Fatalf("the new Knife has equip 0x%X, want 0x2", row.Equip)
	}
}

// TestUnequipInvertsTheFlag pins clif_unequipitemack's inversion at
// src/map/clif.cpp:4343: success is 0 on the wire and a refusal is 1.
func TestUnequipInvertsTheFlag(t *testing.T) {
	rows := []persistence.Item{
		{ID: 1, NameID: 1201, Amount: 1, Identify: 1, Equip: 0x2},
	}
	gs, inv := m7Server(t, rows)
	conn := dial(t, gs)
	enter(t, conn)

	body := make([]byte, 2)
	binary.LittleEndian.PutUint16(body, 2)
	write(t, conn, protocol.HeaderCZReqTakeoffEquip, body)
	opcode, ack := readPacket(t, conn)
	if opcode != protocol.HeaderZCReqTakeoffEquipAck {
		t.Fatalf("opcode 0x%04X, want ZC_REQ_TAKEOFF_EQUIP_ACK", opcode)
	}
	if ack[6] != 0 {
		t.Fatalf("takeoff flag = %d, want 0 for success", ack[6])
	}
	if got := binary.LittleEndian.Uint32(ack[2:]); got != 0x2 {
		t.Fatalf("takeoff wearLocation = 0x%X, want the row's mask", got)
	}
	if row, _ := inv.row(1); row.Equip != 0 {
		t.Fatalf("stored row kept equip 0x%X", row.Equip)
	}
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCStatus {
		t.Fatalf("after the takeoff: opcode 0x%04X, want ZC_STATUS", opcode)
	}

	// A second request on the now-loose item is refused with flag 1.
	write(t, conn, protocol.HeaderCZReqTakeoffEquip, body)
	opcode, ack = readPacket(t, conn)
	if opcode != protocol.HeaderZCReqTakeoffEquipAck || ack[6] != 1 {
		t.Fatalf("refused takeoff: opcode 0x%04X flag %d, want flag 1", opcode, ack[6])
	}
}

// TestUseItemHealsWithVITAndConsumes is the item-use path: a Red Potion's
// `itemheal rand(45,65),0` (item_db_usable.yml:93-99) scaled by pc_itemheal's
// `100 + vit*2` over 100 (src/map/pc.cpp:10796-10814), capped at max HP, with
// the stack decremented and the row deleted at zero.
func TestUseItemHealsWithVITAndConsumes(t *testing.T) {
	rows := []persistence.Item{
		{ID: 1, NameID: 501, Amount: 2, Identify: 1}, // two Red Potions
	}
	gs, inv := m7Server(t, rows)
	conn := dial(t, gs)
	enter(t, conn)

	// The test hero is VIT 7 at level 12 with 100/120 HP, so the heal lands in
	// 45*114/100 .. 65*114/100 = 51..74, clamped to the 20 HP of headroom.
	body := make([]byte, 6)
	binary.LittleEndian.PutUint16(body, 2)
	write(t, conn, protocol.HeaderCZUseItem, body)
	opcode, ack := readPacket(t, conn)
	if opcode != protocol.HeaderZCUseItemAck {
		t.Fatalf("opcode 0x%04X, want ZC_USE_ITEM_ACK", opcode)
	}
	if got := ack[12]; got != 1 {
		t.Fatalf("use result = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint16(ack[10:]); got != 1 {
		t.Fatalf("ack amount = %d, want the remaining 1", got)
	}
	if got := binary.LittleEndian.Uint32(ack[2:]); got != 501 {
		t.Fatalf("ack item = %d, want 501", got)
	}
	// status_heal clamps at max HP; SP_WEIGHT follows from clif_delitem.
	opcode, hp := readPacket(t, conn)
	if opcode != protocol.HeaderZCParChange || binary.LittleEndian.Uint16(hp) != protocol.SPHP {
		t.Fatalf("after the ack: opcode 0x%04X, want SP_HP", opcode)
	}
	got := int32(binary.LittleEndian.Uint32(hp[2:])) //nolint:gosec // signed by design
	if got != 120 {
		t.Fatalf("HP after the potion = %d, want the 120 cap", got)
	}
	if opcode, w := readPacket(t, conn); opcode != protocol.HeaderZCParChange || binary.LittleEndian.Uint16(w) != protocol.SPWeight {
		t.Fatalf("after SP_HP: opcode 0x%04X, want SP_WEIGHT", opcode)
	}
	if row, ok := inv.row(1); !ok || row.Amount != 1 {
		t.Fatalf("stored row = %+v (present %v), want amount 1", row, ok)
	}

	// The last one deletes the row, and the ack then carries amount 0.
	write(t, conn, protocol.HeaderCZUseItem, body)
	opcode, ack = readPacket(t, conn)
	if opcode != protocol.HeaderZCUseItemAck {
		t.Fatalf("last potion: opcode 0x%04X, want ZC_USE_ITEM_ACK", opcode)
	}
	if got := binary.LittleEndian.Uint16(ack[10:]); got != 0 {
		t.Fatalf("last potion's ack amount = %d, want 0", got)
	}
	if _, ok := inv.row(1); ok {
		t.Fatal("the emptied stack's row survived")
	}
}

// TestHealBonus pins pc_itemheal's arithmetic at two VIT values: the bonus is
// 100 + vit*2 and the result is `hp * bonus / 100`, only replaced when it grew
// (src/map/pc.cpp:10800-10815).
func TestHealBonus(t *testing.T) {
	cases := []struct {
		vit, roll, want int32
	}{
		// 45 at VIT 1: 45*102/100 = 45 (truncation keeps it).
		{1, 45, 45},
		// 65 at VIT 1: 65*102/100 = 66.
		{1, 65, 66},
		// 45 at VIT 7: 45*114/100 = 51.
		{7, 45, 51},
		// 65 at VIT 7: 65*114/100 = 74.
		{7, 65, 74},
		// Zero heals zero, whatever the bonus.
		{7, 0, 0},
	}
	for _, c := range cases {
		if got := healWithBonus(c.roll, 100+c.vit*2); got != c.want {
			t.Errorf("heal %d at vit %d = %d, want %d", c.roll, c.vit, got, c.want)
		}
	}
}

// TestNeedStatusPoint pins PC_STATUS_POINT_COST's pre-renewal arm
// `1 + (low+9)/10` (src/map/pc.cpp:8872): 1 at low values, 2 from 1, ... and 0
// once the stat is at max_parameter 99.
func TestNeedStatusPoint(t *testing.T) {
	for stat, want := range map[int32]uint8{1: 2, 5: 2, 10: 2, 11: 3, 20: 3, 99: 0} {
		if got := needStatusPoint(stat); got != want {
			t.Errorf("needStatusPoint(%d) = %d, want %d", stat, got, want)
		}
	}
}

// TestStatusPacketMatchesTheMatrix checks the derived block ZC_STATUS carries
// against the same matrix the damage path uses: attack is batk+atkMax, itemdef
// is def1, plusdef is VIT, hit/flee and crit/10 come straight from the derived
// stats.
func TestStatusPacketMatchesTheMatrix(t *testing.T) {
	ch := hero().Char
	s := playerStats(&ch, loadout{weaponRange: 1, aspdBase: 500})
	pkt := statusPacket(ch, s)
	if got, want := pkt.Attack, int16(s.batk+s.atkMax); got != want {
		t.Errorf("attack = %d, want %d", got, want)
	}
	if got, want := pkt.PlusDef, int16(s.def2); got != want {
		t.Errorf("plusdef = %d, want %d", got, want)
	}
	if got, want := pkt.Hit, int16(s.hit); got != want {
		t.Errorf("hit = %d, want %d", got, want)
	}
	if got, want := pkt.Crit, int16(s.cri/10); got != want {
		t.Errorf("crit = %d, want %d", got, want)
	}
	if got, want := pkt.ASPD, int16(s.amotion); got != want {
		t.Errorf("aspd = %d, want %d", got, want)
	}
	// INT 6: matk min 6+(6/7)^2 = 6, max 6+1 = 7; mdef2 is INT, so plusmdef is
	// INT after the VIT/2 subtraction cancels.
	if pkt.MinMatk != 6 || pkt.MaxMatk != 7 {
		t.Errorf("matk = %d..%d, want 6..7", pkt.MinMatk, pkt.MaxMatk)
	}
	if pkt.PlusMDef != 6 {
		t.Errorf("plusmdef = %d, want INT 6", pkt.PlusMDef)
	}
	if pkt.Stats[2] != 7 || pkt.Need[2] != 2 {
		t.Errorf("VIT cell = %d/%d, want 7/2", pkt.Stats[2], pkt.Need[2])
	}
}

// TestNextLevelFromTheForkTable pins SP_NEXTBASEEXP's source against the real
// job_exp.yml row: a Novice at 1 needs 9 base exp for level 2.
func TestNextLevelFromTheForkTable(t *testing.T) {
	root, err := data.Open("../../third_party/rathenaThailand/db/pre-re")
	if err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	exp, err := root.LoadExp()
	if err != nil {
		t.Fatalf("LoadExp: %v", err)
	}
	if got := exp.BaseToNextLevel(data.JobName(0), 1); got != 9 {
		t.Fatalf("Novice 1→2 = %d, want 9", got)
	}
	if got := exp.JobToNextLevel(data.JobName(0), 1); got == 0 {
		t.Fatal("Novice job 1→2 is 0, want a real requirement")
	}
}

// TestPlanPathStopsAtAWall pins the walk plan's cliff: a straight line into a
// wall keeps the reachable prefix (the cell before it) instead of refusing the
// request, and a plan longer than MAX_WALKPATH is refused outright like
// unit_walktoxy (src/map/path.hpp:14, src/map/unit.cpp's path_search length
// check).
func TestPlanPathStopsAtAWall(t *testing.T) {
	const m = "wall"
	// A 20x20 map whose whole x=10 column is a wall (a non-zero cell is
	// unwalkable; see mapcache.Cell).
	const size = 20
	cells := make([]mapcache.Cell, size*size)
	for y := range size {
		cells[10+y*size] = 1
	}
	cache := &mapcache.Map{Name: m, Xs: size, Ys: size, Cells: cells}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := NewShard(ctx, ShardConfig{
		Grids: map[string]*mapcache.Map{m: cache},
		Log:   slog.New(slog.DiscardHandler), ManualTicks: true,
	})
	s.Call(func() {
		e := &entity{x: 5, y: 5, m: s.mapFor(m)}
		path := s.planPath(e, 15, 5)
		if len(path) == 0 {
			t.Fatal("a walk into a wall planned nothing, want the reachable prefix")
		}
		last := path[len(path)-1]
		if last.x != 9 || last.y != 5 {
			t.Fatalf("plan ends at %+v, want 9,5 (the cell before the wall)", last)
		}
		for _, c := range path {
			if c.x >= 10 {
				t.Fatalf("plan crosses the wall at %+v", c)
			}
		}
		// A destination inside the wall is refused with no plan at all.
		if got := s.planPath(e, 10, 5); len(got) != 0 {
			t.Fatalf("destination in the wall planned %d cells, want none", len(got))
		}
	})
}

// TestInventoryListOverTCP is the item-list leg's wire proof: the load-end
// burst frames the inventory (ZC_INVENTORY_START / ZC_INVENTORY_END), the worn
// Knife takes the EQUIPITEM_INFO row with its location and its own wear state,
// and the potion stack takes the NORMALITEM_INFO row. Client indices are the
// server slot + 2 (client_index, src/map/clif.cpp:122).
//
//nolint:gocyclo // one assertion per wire field; splitting hides the layout
func TestInventoryListOverTCP(t *testing.T) {
	rows := []persistence.Item{
		{ID: 1, NameID: 1201, Amount: 1, Identify: 1, Equip: eqpHandR}, // Knife, worn
		{ID: 2, NameID: 501, Amount: 7, Identify: 1},                   // Red Potion
	}
	gs, _ := m7Server(t, rows)
	conn := dial(t, gs)
	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))
	readPacket(t, conn) // ZC_ACCEPT_ENTER
	for range statusBurstSize {
		readPacket(t, conn)
	}
	write(t, conn, protocol.HeaderCZLoadEndAck, nil)

	opcode, start := readPacket(t, conn)
	if opcode != protocol.HeaderZCInventoryStart {
		t.Fatalf("first list packet 0x%04X, want ZC_INVENTORY_START", opcode)
	}
	if start[0] != protocol.InvTypeInventory {
		t.Fatalf("invType = %d, want %d (INVTYPE_INVENTORY)", start[0], protocol.InvTypeInventory)
	}

	var normal, equip []byte
	for {
		opcode, body := readPacket(t, conn)
		switch opcode {
		case protocol.HeaderZCItemListNormal:
			normal = body
		case protocol.HeaderZCItemListEquip:
			equip = body
		case protocol.HeaderZCInventoryEnd:
			goto done
		default:
			t.Fatalf("list burst: unexpected opcode 0x%04X", opcode)
		}
	}
done:
	if len(normal) != 1+protocol.NormalItemInfoSize {
		t.Fatalf("normal rows = %d bytes, want one row", len(normal))
	}
	// index@1 item@3 type@7 amount@8 wearState@10 flag@34
	if got := binary.LittleEndian.Uint16(normal[1:]); got != 3 {
		t.Fatalf("potion index = %d, want 3 (server slot 1 + 2)", got)
	}
	if got := binary.LittleEndian.Uint32(normal[3:]); got != 501 {
		t.Fatalf("potion item = %d, want 501", got)
	}
	if got := binary.LittleEndian.Uint16(normal[8:]); got != 7 {
		t.Fatalf("potion amount = %d, want 7", got)
	}
	if got := binary.LittleEndian.Uint32(normal[10:]); got != 0 {
		t.Fatalf("potion wear state = %d, want 0 (not worn)", got)
	}
	if normal[34] != 1 {
		t.Fatalf("potion identified flag = %d, want 1", normal[34])
	}

	if len(equip) != 1+protocol.EquipItemInfoSize {
		t.Fatalf("equip rows = %d bytes, want one row", len(equip))
	}
	if got := binary.LittleEndian.Uint16(equip[1:]); got != 2 {
		t.Fatalf("knife index = %d, want 2 (server slot 0 + 2)", got)
	}
	if got := binary.LittleEndian.Uint32(equip[3:]); got != 1201 {
		t.Fatalf("knife item = %d, want 1201", got)
	}
	if got := binary.LittleEndian.Uint32(equip[8:]); got != eqpHandR {
		t.Fatalf("knife location = 0x%X, want EQP_HAND_R", got)
	}
	if got := binary.LittleEndian.Uint32(equip[12:]); got != eqpHandR {
		t.Fatalf("knife wear state = 0x%X, want the stored equip mask", got)
	}
}
