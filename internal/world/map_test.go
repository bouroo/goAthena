package world

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
)

// fakeCharacters is an in-memory character table.
type fakeCharacters struct {
	mu     sync.Mutex
	chars  map[uint32]persistence.Character
	online map[uint32]bool
	saved  []persistence.Character
}

func newFakeCharacters() *fakeCharacters {
	return &fakeCharacters{
		chars:  make(map[uint32]persistence.Character),
		online: make(map[uint32]bool),
	}
}

func (f *fakeCharacters) ByID(_ context.Context, charID uint32) (persistence.Character, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.chars[charID]
	if !ok {
		return persistence.Character{}, fmt.Errorf("%w: character %d", persistence.ErrNotFound, charID)
	}
	return c, nil
}

func (f *fakeCharacters) Save(_ context.Context, ch persistence.Character) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, ch)
	f.chars[ch.CharID] = ch
	return nil
}

func (f *fakeCharacters) SetOnline(_ context.Context, charID uint32, online bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.chars[charID]; !ok {
		return fmt.Errorf("%w: character %d", persistence.ErrNotFound, charID)
	}
	f.online[charID] = online
	return nil
}

// put seeds or rewrites a character. It takes the lock because a server started
// by the test may already be serving connections on another goroutine.
func (f *fakeCharacters) put(ch persistence.Character) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chars[ch.CharID] = ch
}

func (f *fakeCharacters) get(charID uint32) persistence.Character {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.chars[charID]
}

func (f *fakeCharacters) isOnline(charID uint32) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.online[charID]
}

func (f *fakeCharacters) lastSaved() (persistence.Character, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.saved) == 0 {
		return persistence.Character{}, false
	}
	return f.saved[len(f.saved)-1], true
}

// fakeInventory records the pickup inserts so a test can assert what the
// client's pickup wrote.
type fakeInventory struct {
	mu   sync.Mutex
	rows []persistence.Item
	err  error
}

func (f *fakeInventory) InsertInventory(_ context.Context, _ uint32, it persistence.Item) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	f.rows = append(f.rows, it)
	return uint32(len(f.rows) + 1), nil //nolint:gosec // test-only index
}

func (f *fakeInventory) Inventory(_ context.Context, _ uint32) ([]persistence.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]persistence.Item(nil), f.rows...), f.err
}

func (f *fakeInventory) UpdateInventoryAmount(_ context.Context, id uint32, amount uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows[i].Amount = amount
			return nil
		}
	}
	return fmt.Errorf("no inventory row %d", id)
}

func (f *fakeInventory) UpdateInventoryEquip(_ context.Context, id uint32, equip uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows[i].Equip = equip
			return nil
		}
	}
	return fmt.Errorf("no inventory row %d", id)
}

func (f *fakeInventory) DeleteInventory(_ context.Context, id uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("no inventory row %d", id)
}

func (f *fakeInventory) rowsSnapshot() []persistence.Item {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]persistence.Item(nil), f.rows...)
}

func (f *fakeInventory) last() (persistence.Item, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.rows) == 0 {
		return persistence.Item{}, false
	}
	return f.rows[len(f.rows)-1], true
}

const (
	testAccountID  = 2000001
	testCharID     = 150000
	testAccountID2 = 2000002
	testCharID2    = 150001
	testAuthCode   = 987654321
	testAuthCode2  = 123456789
	testMap        = "prt_fild08"
)

// testGrid is a 10x10 map with a single wall at (1,1), so both the accept and
// the refused walk are provable.
func testGrid(t *testing.T) *mapcache.Map {
	t.Helper()
	cells := make([]mapcache.Cell, 10*10)
	cells[1+1*10] = 1
	return &mapcache.Map{Name: testMap, Xs: 10, Ys: 10, Cells: cells}
}

// fakeStorage is an in-memory kafra table, keyed by account.
type fakeStorage struct {
	mu   sync.Mutex
	rows []persistence.Item
	next uint32
	err  error
	// inv is where the inventory half of a move lands; nil drops it, which
	// only a test that asserts the storage side alone may do.
	inv *fakeInventory
}

func (f *fakeStorage) Storage(_ context.Context, accountID uint32) ([]persistence.Item, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	var out []persistence.Item
	for _, r := range f.rows {
		if r.OwnerID == accountID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStorage) InsertStorage(_ context.Context, accountID uint32, it persistence.Item) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	f.next++
	it.ID, it.OwnerID = f.next, accountID
	f.rows = append(f.rows, it)
	return it.ID, nil
}

func (f *fakeStorage) UpdateAmount(_ context.Context, table string, id uint32, amount uint16) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if table != "storage" {
		if f.inv == nil {
			return nil
		}
		return f.inv.UpdateInventoryAmount(context.Background(), id, amount)
	}
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows[i].Amount = amount
			return nil
		}
	}
	return fmt.Errorf("no storage row %d", id)
}

func (f *fakeStorage) Delete(_ context.Context, table string, id uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if table != "storage" {
		if f.inv == nil {
			return nil
		}
		return f.inv.DeleteInventory(context.Background(), id)
	}
	for i := range f.rows {
		if f.rows[i].ID == id {
			f.rows = append(f.rows[:i], f.rows[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("no storage row %d", id)
}

func (f *fakeStorage) all() []persistence.Item {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]persistence.Item(nil), f.rows...)
}

// newServer starts the map role for a character standing at 5,5 with the
// session the login role would have minted.
func newServer(t *testing.T) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	return newServerWithSpawns(t)
}

// dataItems loads the fork's pre-re item database, or skips.
func dataItems(t *testing.T) *data.Items {
	t.Helper()
	root, err := data.Open("../../third_party/rathenaThailand/db/pre-re")
	if err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	return items
}

// newServerWithSpawns is newServer with spawn lines on the test map.
func newServerWithSpawns(t *testing.T, spawns ...SpawnPoint) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	srv, chrs, _ := newServerFull(t, nil, spawns...)
	return srv, chrs
}

// newServerFull is newServer with spawn lines and an optional inventory.
func newServerFull(t *testing.T, inv Inventory, spawns ...SpawnPoint) (*gonet.Server, *fakeCharacters, *Shard) {
	t.Helper()
	return newServerGameData(t, inv, nil, spawns...)
}

// newServerGameData is newServerFull with the game data the weight and item
// type paths read.
func newServerGameData(t *testing.T, inv Inventory, items *data.Items, spawns ...SpawnPoint) (*gonet.Server, *fakeCharacters, *Shard) {
	t.Helper()
	return newServerCombat(t, inv, items, nil, spawns...)
}

// newServerCombat is newServerGameData with the mob database a fight needs.
// The optional setup runs before the listener serves, so it may fill any field
// of the handler that the event loop will read.
func newServerCombat(t *testing.T, inv Inventory, items *data.Items, mobs *data.Mobs, spawns ...SpawnPoint) (*gonet.Server, *fakeCharacters, *Shard) {
	t.Helper()
	return newServerSetup(t, inv, items, mobs, nil, spawns...)
}

// newServerSetup is newServerCombat with a hook that runs on the handler before
// the listener starts.
func newServerSetup(t *testing.T, inv Inventory, items *data.Items, mobs *data.Mobs, setup func(*Server), spawns ...SpawnPoint) (*gonet.Server, *fakeCharacters, *Shard) {
	t.Helper()

	chrs := newFakeCharacters()
	chrs.chars[testCharID] = persistence.Character{
		CharID: testCharID, AccountID: testAccountID, Slot: 0, Name: "Hero",
		Class: 0, BaseLevel: 12, JobLevel: 3,
		HP: 100, MaxHP: 120, SP: 20, MaxSP: 30, Zeny: 4321,
		Str: 9, Agi: 8, Vit: 7, Int: 6, Dex: 5, Luk: 4,
		StatusPoint: 7, SkillPoint: 2,
		Hair: 3, HairColor: 5, ClothesColor: 1, Body: 0,
		LastMap: testMap, LastX: 5, LastY: 5,
		SaveMap: testMap, SaveX: 5, SaveY: 5, Sex: "M",
	}

	chrs.chars[testCharID2] = persistence.Character{
		CharID: testCharID2, AccountID: testAccountID2, Slot: 1, Name: "Ally",
		Class: 0, BaseLevel: 5, JobLevel: 2,
		HP: 50, MaxHP: 50, SP: 10, MaxSP: 10,
		LastMap: testMap, LastX: 6, LastY: 5,
		SaveMap: testMap, SaveX: 6, SaveY: 5, Sex: "F",
	}

	store := session.NewMemory()
	for _, sess := range []session.Session{
		{
			AccountID: testAccountID, LoginID1: testAuthCode, LoginID2: 42, Sex: 1,
			IP: "127.0.0.1", ExpiresAt: time.Now().Add(time.Minute),
		},
		{
			AccountID: testAccountID2, LoginID1: testAuthCode2, LoginID2: 43, Sex: 0,
			IP: "127.0.0.1", ExpiresAt: time.Now().Add(time.Minute),
		},
	} {
		if err := store.Put(context.Background(), sess); err != nil {
			t.Fatalf("store session: %v", err)
		}
	}

	srv := &Server{
		Characters: chrs,
		Sessions:   store,
		Grids:      map[string]*mapcache.Map{testMap: testGrid(t)},
		Served:     map[string]bool{testMap: true},
		Inventory:  inv,
		Items:      items,
		Log:        slog.New(slog.DiscardHandler),
	}
	// A manual shard makes the tick deterministic: a test steps it itself
	// instead of racing a 20 ms ticker.
	ctx, cancelShard := context.WithCancel(context.Background())
	srv.Mobs = mobs
	srv.Shard = NewShard(ctx, ShardConfig{
		Grids:       srv.Grids,
		Served:      srv.Served,
		Spawns:      spawns,
		Mobs:        mobs,
		Items:       items,
		Log:         slog.New(slog.DiscardHandler),
		Handoff:     srv.redirect,
		ManualTicks: true,
	})
	t.Cleanup(cancelShard)

	if setup != nil {
		setup(srv)
	}
	gs := &gonet.Server{
		Addr:        "127.0.0.1:0",
		Name:        "map",
		Table:       protocol.TableMap,
		Handler:     srv,
		Log:         slog.New(slog.DiscardHandler),
		IdleTimeout: 5 * time.Second,
	}
	if err := gs.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = gs.Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		gs.Close()
		<-done
	})
	return gs, chrs, srv.Shard
}

func dial(t *testing.T, gs *gonet.Server) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", gs.BoundAddr())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readFull(t *testing.T, conn net.Conn, buf []byte) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read %d bytes: %v", len(buf), err)
	}
}

// readPacket reads one server packet, honouring the framing of each opcode.
//
//nolint:gocyclo // one case per opcode framing
func readPacket(t *testing.T, conn net.Conn) (uint16, []byte) {
	t.Helper()
	head := make([]byte, 2)
	readFull(t, conn, head)
	opcode := binary.LittleEndian.Uint16(head)

	switch opcode {
	case protocol.HeaderZCNotifyStandEntry:
		lenBuf := make([]byte, 2)
		readFull(t, conn, lenBuf)
		length := int(binary.LittleEndian.Uint16(lenBuf))
		body := make([]byte, length-4)
		readFull(t, conn, body)
		return opcode, body
	case protocol.HeaderZCAcceptEnter:
		rest := make([]byte, 11)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCNotifyMove:
		rest := make([]byte, 10)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCChangeDir:
		rest := make([]byte, 7)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCNotifyAct:
		rest := make([]byte, 32)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCNotifyTime:
		rest := make([]byte, 4)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCParChange, protocol.HeaderZCLongParChange:
		rest := make([]byte, 6)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCLongLongParChange:
		rest := make([]byte, 10)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCRefuseEnter:
		// 0x006A is 23 bytes: the error byte sits at offset 2, the rest is
		// zero padding.
		rest := make([]byte, protocol.RefuseEnterSize-2)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCCoupleStatus:
		rest := make([]byte, 12)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCStatus:
		rest := make([]byte, protocol.StatusSize-2)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCUseItemAck:
		rest := make([]byte, 13)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCReqWearEquipAck:
		rest := make([]byte, 9)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCReqTakeoffEquipAck:
		rest := make([]byte, 7)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCNotifyMoveEntry:
		lenBuf := make([]byte, 2)
		readFull(t, conn, lenBuf)
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		readFull(t, conn, body)
		return opcode, body
	case protocol.HeaderZCNotifyVanish:
		rest := make([]byte, 5)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCItemEntry:
		rest := make([]byte, 17)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCItemFallEntry:
		rest := make([]byte, 22)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCItemDisappear:
		rest := make([]byte, 4)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCItemPickupAck:
		rest := make([]byte, 68)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCSayDialog, protocol.HeaderZCMenuList, protocol.HeaderZCInventoryStart,
		protocol.HeaderZCItemListNormal, protocol.HeaderZCItemListEquip:
		lenBuf := make([]byte, 2)
		readFull(t, conn, lenBuf)
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		readFull(t, conn, body)
		return opcode, body
	case protocol.HeaderZCWaitDialog, protocol.HeaderZCCloseDialog, protocol.HeaderZCOpenEditDlg,
		protocol.HeaderZCStoreItemCount:
		rest := make([]byte, 4)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCInventoryEnd:
		rest := make([]byte, 2)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCAddItemToStore:
		rest := make([]byte, 56)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCDeleteItemFromStore, protocol.HeaderZCDeleteItemFromBody:
		rest := make([]byte, 6)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCCloseStore:
		return opcode, nil
	case protocol.HeaderZCNpcAckMapMove:
		rest := make([]byte, 20)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderZCNpcAckServerMove:
		rest := make([]byte, 154)
		readFull(t, conn, rest)
		return opcode, rest
	default:
		t.Fatalf("unexpected opcode 0x%04X", opcode)
		return 0, nil
	}
}

func write(t *testing.T, conn net.Conn, opcode uint16, body []byte) {
	t.Helper()
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, opcode)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
}

func czEnter(accountID, charID, authCode uint32, sex uint8) []byte {
	body := make([]byte, 17)
	binary.LittleEndian.PutUint32(body[0:], accountID)
	binary.LittleEndian.PutUint32(body[4:], charID)
	binary.LittleEndian.PutUint32(body[8:], authCode)
	binary.LittleEndian.PutUint32(body[12:], 1234)
	body[16] = sex
	return body
}

// statusBurstSize is how many packets follow ZC_ACCEPT_ENTER, in sendStatus's
// order: 1 ZC_STATUS, 8 ZC_COUPLESTATUS (STR..LUK, weight, max weight), 9
// ZC_PAR_CHANGE, 1 ZC_LONGPAR_CHANGE (zeny) and 4 ZC_LONGLONGPAR_CHANGE (the
// two exp totals and the two next-level requirements).
const statusBurstSize = 1 + 8 + 9 + 1 + 4

// enter sends CZ_ENTER, reads the accept reply and the status burst, then sends
// CZ_LOAD_END_ACK and reads the stand entry the fork sends from
// clif_parse_LoadEndAck.
func enter(t *testing.T, conn net.Conn) (accept, stand []byte, par map[uint16]int32) {
	t.Helper()
	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))

	opcode, accept := readPacket(t, conn)
	if opcode != protocol.HeaderZCAcceptEnter {
		t.Fatalf("opcode = 0x%04X, want ZC_ACCEPT_ENTER 0x%04X", opcode, protocol.HeaderZCAcceptEnter)
	}

	par = make(map[uint16]int32)
	// ZC_STATUS first, then eight ZC_COUPLESTATUS (STR..LUK, weight, max
	// weight), the nine par changes and the four 64-bit experience values.
	if opcode, body := readPacket(t, conn); opcode != protocol.HeaderZCStatus || len(body)+2 != protocol.StatusSize {
		t.Fatalf("status burst: opcode = 0x%04X (%d bytes), want ZC_STATUS %d bytes", opcode, len(body)+2, protocol.StatusSize)
	}
	for range 8 {
		opcode, body := readPacket(t, conn)
		if opcode != protocol.HeaderZCCoupleStatus {
			t.Fatalf("status burst: opcode = 0x%04X, want ZC_COUPLESTATUS", opcode)
		}
		// statusType is 32 bits wide; the ids are small, so the low half is
		// the key the par changes use.
		par[binary.LittleEndian.Uint16(body)] = int32(binary.LittleEndian.Uint32(body[4:])) //nolint:gosec // values round-trip
	}
	// The nine par changes, the zeny long-par change and the four 64-bit
	// experience values.
	for range 14 {
		opcode, body := readPacket(t, conn)
		switch opcode {
		case protocol.HeaderZCParChange, protocol.HeaderZCLongParChange:
			par[binary.LittleEndian.Uint16(body)] = int32(binary.LittleEndian.Uint32(body[2:])) //nolint:gosec // values round-trip
		case protocol.HeaderZCLongLongParChange:
			// Clamped to int32 here only to reuse the map; the exact bytes
			// are asserted in TestMapStatusBurstSendsExperience.
			par[binary.LittleEndian.Uint16(body)] = int32(binary.LittleEndian.Uint64(body[2:])) //nolint:gosec // values round-trip
		default:
			t.Fatalf("status burst: unexpected opcode 0x%04X", opcode)
		}
	}

	write(t, conn, protocol.HeaderCZLoadEndAck, nil)
	// clif_parse_LoadEndAck sends the inventory list before clif_spawn.
	readItemList(t, conn)
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("after CZ_LOAD_END_ACK: opcode = 0x%04X, want ZC_NOTIFY_STANDENTRY11", opcode)
	}
	return accept, body, par
}

// readItemList drains one framed list (ZC_INVENTORY_START, its rows,
// ZC_INVENTORY_END) and returns the row count, so a caller can assert what the
// burst carried.
func readItemList(t *testing.T, conn net.Conn) int {
	t.Helper()
	rows := 0
	for {
		opcode, body := readPacket(t, conn)
		switch opcode {
		case protocol.HeaderZCInventoryStart:
		case protocol.HeaderZCItemListNormal:
			rows += (len(body) - 1) / protocol.NormalItemInfoSize
		case protocol.HeaderZCItemListEquip:
			rows += (len(body) - 1) / protocol.EquipItemInfoSize
		case protocol.HeaderZCInventoryEnd:
			return rows
		default:
			t.Fatalf("item list: unexpected opcode 0x%04X", opcode)
		}
	}
}

// enterAs enters a second, distinct character: its own session, its own accept
// and status burst, its own stand entry. Anything the first one received about
// it is read by the caller.
func enterAs(t *testing.T, conn net.Conn, accountID, charID uint32, x, y uint16) {
	t.Helper()
	var auth uint32 = testAuthCode
	sex := uint8(1)
	if accountID == testAccountID2 {
		auth, sex = testAuthCode2, 0
	}
	write(t, conn, protocol.HeaderCZEnter, czEnter(accountID, charID, auth, sex))
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCAcceptEnter {
		t.Fatalf("enterAs %d: opcode = 0x%04X, want ZC_ACCEPT_ENTER", accountID, opcode)
	}
	if gx, gy, _ := protocol.UnpackPosDir(body[4:7]); gx != x || gy != y {
		t.Fatalf("enterAs %d: accepted at %d,%d, want %d,%d", accountID, gx, gy, x, y)
	}
	for range statusBurstSize {
		readPacket(t, conn)
	}
	write(t, conn, protocol.HeaderCZLoadEndAck, nil)
	readItemList(t, conn)
	opcode, _ = readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("enterAs %d: after CZ_LOAD_END_ACK opcode = 0x%04X", accountID, opcode)
	}
}

// readPacketQuiet reads one packet if one arrives inside a short window, and
// returns opcode 0 otherwise. It is how a test asserts that nothing was sent.
func readPacketQuiet(t *testing.T, conn net.Conn) (uint16, []byte) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(conn, head); err != nil {
		return 0, nil
	}
	opcode := binary.LittleEndian.Uint16(head)
	switch opcode {
	case protocol.HeaderZCNotifyStandEntry, protocol.HeaderZCNotifyMoveEntry:
		lenBuf := make([]byte, 2)
		readFull(t, conn, lenBuf)
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		readFull(t, conn, body)
		return opcode, body
	default:
		return opcode, nil
	}
}

//nolint:gocyclo // one assertion per wire field; splitting hides the layout
func TestMapEnterPlacesTheCharacter(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)

	accept, stand, par := enter(t, conn)

	x, y, dir := protocol.UnpackPosDir(accept[4:7])
	if x != 5 || y != 5 {
		t.Fatalf("accept position = %d,%d, want 5,5", x, y)
	}
	if dir != 0 {
		t.Fatalf("accept dir = %d, want 0 (the stored base direction)", dir)
	}
	if accept[7] != 5 || accept[8] != 5 {
		t.Fatalf("grid = %d/%d, want 5/5", accept[7], accept[8])
	}
	if got := binary.LittleEndian.Uint32(accept[0:]); got == 0 {
		t.Fatal("startTime must not be zero")
	}

	// The six attributes reach the status window through ZC_COUPLESTATUS;
	// without them the panel draws empty (clif_initialstatus,
	// src/map/clif.cpp:4125 sends clif_updatestatus for each).
	for id, want := range map[uint16]int32{
		protocol.SPStr: 9,
		protocol.SPAgi: 8,
		protocol.SPVit: 7,
		protocol.SPInt: 6,
		protocol.SPDex: 5,
		protocol.SPLuk: 4,
	} {
		if got, ok := par[id]; !ok || got != want {
			t.Fatalf("couple status %d = %d (present %v), want %d", id, got, ok, want)
		}
	}

	// The status burst carries the stored values, not derived ones.
	want := map[uint16]int32{
		protocol.SPSpeed:       int32(protocol.DefaultWalkSpeed),
		protocol.SPMaxHP:       120,
		protocol.SPHP:          100,
		protocol.SPMaxSP:       30,
		protocol.SPSP:          20,
		protocol.SPBaseLevel:   12,
		protocol.SPJobLevel:    3,
		protocol.SPStatusPoint: 7,
		protocol.SPSkillPoint:  2,
		protocol.SPZeny:        4321,
	}
	for v, val := range want {
		if got, ok := par[v]; !ok || got != val {
			t.Fatalf("par change var %d = %d (present %v), want %d", v, got, ok, val)
		}
	}

	// The stand entry is the player's own appearance at the accept position.
	if got := binary.LittleEndian.Uint32(stand[1:]); got != testAccountID {
		t.Fatalf("AID = %d, want %d", got, testAccountID)
	}
	if got := binary.LittleEndian.Uint32(stand[5:]); got != testCharID {
		t.Fatalf("GID = %d, want %d", got, testCharID)
	}
	if x, y, _ := protocol.UnpackPosDir(stand[59:62]); x != 5 || y != 5 {
		t.Fatalf("stand position = %d,%d", x, y)
	}
	if got := cString(stand[80:104]); got != "Hero" {
		t.Fatalf("name = %q", got)
	}
	if got := binary.LittleEndian.Uint16(stand[9:]); got != protocol.DefaultWalkSpeed {
		t.Fatalf("speed = %d", got)
	}
	if got := binary.LittleEndian.Uint16(stand[65:]); got != 12 {
		t.Fatalf("clevel = %d, want 12", got)
	}
	// clif_set_unit_idle sends -1 for a player's HP bar fields.
	if got := int32(binary.LittleEndian.Uint32(stand[69:])); got != -1 { //nolint:gosec // signed round-trip
		t.Fatalf("maxHP = %d, want -1", got)
	}
	if got := int32(binary.LittleEndian.Uint32(stand[73:])); got != -1 { //nolint:gosec // signed round-trip
		t.Fatalf("HP = %d, want -1", got)
	}
	if stand[64] != 0 {
		t.Fatalf("state = %d, want 0 (standing)", stand[64])
	}

	if !chrs.isOnline(testCharID) {
		t.Fatal("the character must be marked online")
	}
}

// Experience is 64-bit on the wire: ZC_LONGLONGPAR_CHANGE is 12 bytes and
// carries the stored totals unclamped.
func TestMapStatusBurstSendsExperience(t *testing.T) {
	gs, chrs := newServer(t)
	ch := chrs.get(testCharID)
	ch.BaseExp = 1 << 40 // wider than int32 on purpose
	ch.JobExp = 12345
	chrs.put(ch)
	conn := dial(t, gs)
	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))

	readPacket(t, conn) // ZC_ACCEPT_ENTER
	exp := make(map[uint16]int64)
	for range statusBurstSize {
		opcode, body := readPacket(t, conn)
		if opcode != protocol.HeaderZCLongLongParChange {
			continue
		}
		if len(body) != 10 {
			t.Fatalf("ZC_LONGLONGPAR_CHANGE body = %d bytes, want 10", len(body))
		}
		exp[binary.LittleEndian.Uint16(body)] = int64(binary.LittleEndian.Uint64(body[2:])) //nolint:gosec // signed round-trip
	}
	if got := exp[protocol.SPBaseExp]; got != 1<<40 {
		t.Fatalf("SP_BASEEXP = %d, want %d (must not truncate to int32)", got, int64(1)<<40)
	}
	if got := exp[protocol.SPJobExp]; got != 12345 {
		t.Fatalf("SP_JOBEXP = %d, want 12345", got)
	}
}

// TestMapStatusBurstWeightsTheInventory checks the two weight values: SP_WEIGHT
// is the inventory sum (status.cpp:3665) and SP_MAXWEIGHT is 0 until
// job_stats.yml is loaded (docs/handoff.md §4).
func TestMapStatusBurstWeightsTheInventory(t *testing.T) {
	items := dataItems(t)
	jobs := dataJobs(t)
	inv := &fakeInventory{rows: []persistence.Item{
		{NameID: 501, Amount: 2},  // Red Potion, weight 70 each
		{NameID: 909, Amount: 10}, // Jellopy, weight 10 each
		{NameID: 999999},          // not in the database: skipped
	}}
	gs, chrs, _ := newServerSetup(t, inv, items, nil, func(s *Server) { s.Jobs = jobs })
	_ = chrs
	conn := dial(t, gs)
	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))

	readPacket(t, conn) // ZC_ACCEPT_ENTER
	couple := make(map[uint16]int32)
	for range statusBurstSize {
		opcode, body := readPacket(t, conn)
		if opcode != protocol.HeaderZCCoupleStatus {
			continue
		}
		couple[binary.LittleEndian.Uint16(body)] = int32(binary.LittleEndian.Uint32(body[4:])) //nolint:gosec // values round-trip
	}
	if got := couple[protocol.SPWeight]; got != 2*70+10*10 {
		t.Fatalf("SP_WEIGHT = %d, want %d", got, 2*70+10*10)
	}
	// Novice's job_stats.yml row takes the file's 20000 default (job_stats.yml:
	// 88-89) plus STR 9 * 300 (status.cpp:3663).
	if got := couple[protocol.SPMaxWeight]; got != 20000+9*300 {
		t.Fatalf("SP_MAXWEIGHT = %d, want %d", got, 20000+9*300)
	}
}

func TestMapEnterRefusesABadAuthCode(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)

	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode+1, 1))
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCRefuseEnter {
		t.Fatalf("opcode = 0x%04X, want the 0x006A map-entry refusal", opcode)
	}
	// 23 bytes total: opcode, the error byte at offset 2, zeros after it
	// (clif_parse_WantToConnection, src/map/clif.cpp:10688).
	if got := len(body) + 2; got != protocol.RefuseEnterSize {
		t.Fatalf("refusal = %d bytes, want %d", got, protocol.RefuseEnterSize)
	}
	if body[0] != refuseBadAccount {
		t.Fatalf("error = %d, want %d", body[0], refuseBadAccount)
	}
	for i, b := range body[1:] {
		if b != 0 {
			t.Fatalf("refusal padding byte %d = %d, want 0", i+3, b)
		}
	}
	if chrs.isOnline(testCharID) {
		t.Fatal("a refused entry must not mark the character online")
	}
}

func TestMapEnterRefusesAnotherAccountsCharacter(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID+1, testAuthCode, 1))
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCRefuseEnter {
		t.Fatalf("opcode = 0x%04X, want ZC_REFUSE_ENTER", opcode)
	}
	if body[0] != refuseBadChar {
		t.Fatalf("error = %d, want %d", body[0], refuseBadChar)
	}
}

func TestMapWalkSendsThePackedPath(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	fromX, fromY, toX, toY := uint16(5), uint16(5), uint16(7), uint16(6)
	body := make([]byte, 3)
	protocol.PackPosDir(body, toX, toY, 0) // the direction nibble is ignored
	write(t, conn, protocol.HeaderCZRequestWalk, body)

	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyMove {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_PLAYERMOVE", opcode)
	}
	if got := binary.LittleEndian.Uint32(resp); got == 0 {
		t.Fatal("moveStartTime must not be zero")
	}
	x0, y0, x1, y1, sx0, sy0 := protocol.UnpackMoveData(resp[4:10])
	if x0 != fromX || y0 != fromY || x1 != toX || y1 != toY {
		t.Fatalf("move data = %d,%d -> %d,%d, want 5,5 -> 7,6", x0, y0, x1, y1)
	}
	if sx0 != 8 || sy0 != 8 {
		t.Fatalf("speed nibbles = %d/%d, want 8/8", sx0, sy0)
	}
}

func TestMapWalkRefusesBlockedAndOutOfBoundsCells(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	for _, cell := range [][2]uint16{{1, 1}, {9, 9}, {10, 3}} {
		body := make([]byte, 3)
		protocol.PackPosDir(body, cell[0], cell[1], 0)
		write(t, conn, protocol.HeaderCZRequestWalk, body)
	}

	// Nothing answers a refused walk; the next accepted one proves the
	// connection is still alive and the position did not move.
	body := make([]byte, 3)
	protocol.PackPosDir(body, 6, 5, 0)
	write(t, conn, protocol.HeaderCZRequestWalk, body)
	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyMove {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_PLAYERMOVE", opcode)
	}
	if x0, y0, _, _, _, _ := protocol.UnpackMoveData(resp[4:10]); x0 != 5 || y0 != 5 {
		t.Fatalf("a refused walk moved the character to %d,%d", x0, y0)
	}
}

// clif_parse_ChangeDir answers with clif_changed_dir(..., AREA_WOS): everyone in
// the area but the actor itself. The actor already knows where it turned.
func TestMapChangeDirGoesToTheArea(t *testing.T) {
	gs, _ := newServer(t)
	a, b := dial(t, gs), dial(t, gs)
	enter(t, a)
	enterAs(t, b, testAccountID2, testCharID2, 6, 5)

	write(t, a, protocol.HeaderCZChangeDir, []byte{0x09, 0x00, 0x03})

	// Each client already got the other's stand entry on entry; consume both.
	if opcode, _ := readPacket(t, b); opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("b: first packet = 0x%04X, want a's stand entry", opcode)
	}
	if opcode, _ := readPacket(t, a); opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("a: first packet = 0x%04X, want b's stand entry", opcode)
	}
	opcode, resp := readPacket(t, b)
	if opcode != protocol.HeaderZCChangeDir {
		t.Fatalf("b: opcode = 0x%04X, want ZC_CHANGE_DIRECTION", opcode)
	}
	if got := binary.LittleEndian.Uint32(resp); got != testAccountID {
		t.Fatalf("srcId = %d, want %d", got, testAccountID)
	}
	if got := binary.LittleEndian.Uint16(resp[4:]); got != 9 {
		t.Fatalf("headDir = %d, want 9", got)
	}
	if resp[6] != 3 {
		t.Fatalf("dir = %d, want 3", resp[6])
	}

	// The actor itself hears nothing back.
	if opcode, _ := readPacketQuiet(t, a); opcode != 0 {
		t.Fatalf("a received 0x%04X after its own turn", opcode)
	}
}

func TestMapSitAndStand(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	for _, c := range []struct {
		action uint8
		want   uint8
	}{
		{protocol.ActSitDown, protocol.ActSitDown},
		{protocol.ActSitDown, protocol.ActSitDown}, // the fork refreshes a duplicate
		{protocol.ActStandUp, protocol.ActStandUp},
	} {
		body := make([]byte, 5)
		binary.LittleEndian.PutUint32(body, testAccountID)
		body[4] = c.action
		write(t, conn, protocol.HeaderCZActionRequest, body)

		opcode, resp := readPacket(t, conn)
		if opcode != protocol.HeaderZCNotifyAct {
			t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_ACT", opcode)
		}
		if got := binary.LittleEndian.Uint32(resp); got != testAccountID {
			t.Fatalf("srcID = %d", got)
		}
		if got := resp[27]; got != c.want {
			t.Fatalf("type = %d, want %d", got, c.want)
		}
	}
}

func TestMapAttackIsIgnored(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	body := make([]byte, 5)
	binary.LittleEndian.PutUint32(body, testCharID)
	body[4] = 0 // attack
	write(t, conn, protocol.HeaderCZActionRequest, body)

	// Combat is M6: the request is dropped, the connection stays up, and the
	// next packet is answered normally.
	write(t, conn, protocol.HeaderCZTickSend, make([]byte, 4))
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCNotifyTime {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_TIME", opcode)
	}
}

func TestMapTickSendsTheServerClock(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	write(t, conn, protocol.HeaderCZTickSend, []byte{1, 2, 3, 4})
	if opcode, body := readPacket(t, conn); opcode != protocol.HeaderZCNotifyTime || len(body) != 4 {
		t.Fatalf("tick reply = 0x%04X (%d bytes)", opcode, len(body))
	}
}

func TestMapClosedSavesThePosition(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	body := make([]byte, 3)
	protocol.PackPosDir(body, 8, 2, 0)
	write(t, conn, protocol.HeaderCZRequestWalk, body)
	readPacket(t, conn)

	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		saved, ok := chrs.lastSaved()
		if ok {
			if saved.LastX != 8 || saved.LastY != 2 || saved.LastMap != testMap {
				t.Fatalf("saved position = %s %d,%d, want %s 8,2", saved.LastMap, saved.LastX, saved.LastY, testMap)
			}
			if chrs.isOnline(testCharID) {
				t.Fatal("the online flag must be cleared on close")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the character was never saved on disconnect")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestMapTwoClientsSeeEachOther is the M5 evidence over a real TCP connection:
// A enters, B enters, each receives the other's ZC_NOTIFY_STANDENTRY11, then A
// walks and B receives the walking entry while A receives ZC_NOTIFY_PLAYERMOVE.
//
//nolint:gocyclo // a linear script: enter, enter, assert both directions, walk
func TestMapTwoClientsSeeEachOther(t *testing.T) {
	gs, _ := newServer(t)
	a, b := dial(t, gs), dial(t, gs)

	_, aStand, _ := enter(t, a)
	if got := binary.LittleEndian.Uint32(aStand[1:]); got != testAccountID {
		t.Fatalf("A's own entry AID = %d", got)
	}

	enterAs(t, b, testAccountID2, testCharID2, 6, 5)
	// B's own entry came first; then A's, because B now sees A.
	opcode, bStand := readPacket(t, b)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("B: opcode = 0x%04X, want A's stand entry", opcode)
	}
	if got := binary.LittleEndian.Uint32(bStand[1:]); got != testAccountID {
		t.Fatalf("B sees AID %d, want %d", got, testAccountID)
	}
	if name := cString(bStand[80:104]); name != "Hero" {
		t.Fatalf("B sees %q, want Hero", name)
	}
	if gx, gy, _ := protocol.UnpackPosDir(bStand[59:62]); gx != 5 || gy != 5 {
		t.Fatalf("B sees A at %d,%d, want 5,5", gx, gy)
	}

	// A got B's entry in the same pass.
	opcode, aSees := readPacket(t, a)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("A: opcode = 0x%04X, want B's stand entry", opcode)
	}
	if got := binary.LittleEndian.Uint32(aSees[1:]); got != testAccountID2 {
		t.Fatalf("A sees AID %d, want %d", got, testAccountID2)
	}

	// A walks one cell east: its own echo, then B's walking entry.
	body := make([]byte, 3)
	protocol.PackPosDir(body, 6, 5, 0)
	write(t, a, protocol.HeaderCZRequestWalk, body)

	opcode, echo := readPacket(t, a)
	if opcode != protocol.HeaderZCNotifyMove {
		t.Fatalf("A: opcode = 0x%04X, want ZC_NOTIFY_PLAYERMOVE", opcode)
	}
	if x0, y0, x1, y1, _, _ := protocol.UnpackMoveData(echo[4:10]); x0 != 5 || y0 != 5 || x1 != 6 || y1 != 5 {
		t.Fatalf("A's echo = %d,%d -> %d,%d, want 5,5 -> 6,5", x0, y0, x1, y1)
	}

	opcode, walk := readPacket(t, b)
	if opcode != protocol.HeaderZCNotifyMoveEntry {
		t.Fatalf("B: opcode = 0x%04X, want ZC_NOTIFY_MOVEENTRY11", opcode)
	}
	if got := walk[0]; got != objectTypePC {
		t.Fatalf("B: objecttype = %d, want %d (PC_TYPE)", got, objectTypePC)
	}
	if got := binary.LittleEndian.Uint32(walk[1:]); got != testAccountID {
		t.Fatalf("B: walking AID = %d, want %d", got, testAccountID)
	}
	if name := cString(walk[86:110]); name != "Hero" {
		t.Fatalf("B: walking name = %q, want Hero", name)
	}
	// MoveData at body offset 63: from 5,5 to 6,5.
	x0, y0, x1, y1, _, _ := protocol.UnpackMoveData(walk[63:69])
	if x0 != 5 || y0 != 5 || x1 != 6 || y1 != 5 {
		t.Fatalf("B: walk = %d,%d -> %d,%d, want 5,5 -> 6,5", x0, y0, x1, y1)
	}
}

// TestMapMobEntryReachesTheClient checks the spawn path over the wire: a mob on
// the map enters a client's view with the mob unit type and its own id.
func TestMapMobEntryReachesTheClient(t *testing.T) {
	gs, _ := newServerWithSpawns(t, SpawnPoint{
		Map: testMap, MobID: 1002, Name: "Poring", X: 6, Y: 6, Count: 1,
	})
	conn := dial(t, gs)
	_, own, _ := enter(t, conn)
	if got := binary.LittleEndian.Uint32(own[1:]); got != testAccountID {
		t.Fatalf("own entry AID = %d", got)
	}

	opcode, mob := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("opcode = 0x%04X, want the mob's stand entry", opcode)
	}
	if got := mob[0]; got != objectTypeMob {
		t.Fatalf("objecttype = %d, want %d (NPC_MOB_TYPE)", got, objectTypeMob)
	}
	if name := cString(mob[80:104]); name != "Poring" {
		t.Fatalf("mob name = %q, want Poring", name)
	}
	if gx, gy, _ := protocol.UnpackPosDir(mob[59:62]); gx != 6 || gy != 6 {
		t.Fatalf("mob at %d,%d, want 6,6", gx, gy)
	}
	if got := int32(binary.LittleEndian.Uint32(mob[69:])); got != -1 { //nolint:gosec // signed round-trip
		t.Fatalf("mob maxHP = %d, want -1", got)
	}
	if got := binary.LittleEndian.Uint32(mob[1:]); got < mobIDStart {
		t.Fatalf("mob AID = %d, want an id from %d", got, mobIDStart)
	}
}

// TestMapLeaveVanishes proves the leave path: a player that disconnects is
// removed from the other client's view with ZC_NOTIFY_VANISH type 0
// (CLR_OUTSIGHT).
func TestMapLeaveVanishes(t *testing.T) {
	gs, _ := newServer(t)
	a, b := dial(t, gs), dial(t, gs)
	enter(t, a)
	enterAs(t, b, testAccountID2, testCharID2, 6, 5)
	readPacket(t, b) // a's entry
	readPacket(t, a) // b's entry

	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	opcode, body := readPacket(t, a)
	if opcode != protocol.HeaderZCNotifyVanish {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_VANISH", opcode)
	}
	if got := binary.LittleEndian.Uint32(body); got != testAccountID2 {
		t.Fatalf("vanished AID = %d, want %d", got, testAccountID2)
	}
	if body[4] != vanishOutOfSight {
		t.Fatalf("vanish type = %d, want %d", body[4], vanishOutOfSight)
	}
}

// TestMapPickupOverTCP is the drop and pickup path over the wire: a mob dies
// next to the client, the drop's ZC_ITEM_FALL_ENTRY arrives, CZ_ITEM_PICKUP is
// answered with success and the item leaves the floor. The inventory write goes
// through the role's repository, not the shard's own state.
//
//nolint:gocyclo // a linear script: enter, kill, drop, pickup, refuse
func TestMapPickupOverTCP(t *testing.T) {
	inv := &fakeInventory{}
	gs, _, shard := newServerFull(t, inv, SpawnPoint{
		Map: testMap, MobID: 1002, Name: "Poring", X: 6, Y: 6, Count: 1,
	})
	conn := dial(t, gs)
	enter(t, conn)

	// The mob's entry, then kill it beside the character at 5,5.
	opcode, mob := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("opcode = 0x%04X, want the mob's entry", opcode)
	}
	mobAID := binary.LittleEndian.Uint32(mob[1:])
	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindMob {
				e.x, e.y = 5, 6
				shard.killMob(e)
				return
			}
		}
	})

	// The mob vanishes first (clif_clearunit_area), then its drop hits the
	// floor (clif_dropflooritem).
	opcode, gone := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyVanish {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_VANISH", opcode)
	}
	if got := binary.LittleEndian.Uint32(gone); got != mobAID {
		t.Fatalf("vanished AID = %d, want the mob %d", got, mobAID)
	}
	if gone[4] != vanishDead {
		t.Fatalf("vanish type = %d, want %d (CLR_DEAD)", gone[4], vanishDead)
	}
	opcode, fall := readPacket(t, conn)
	if opcode != protocol.HeaderZCItemFallEntry {
		t.Fatalf("opcode = 0x%04X, want ZC_ITEM_FALL_ENTRY", opcode)
	}
	itemAID := binary.LittleEndian.Uint32(fall)
	if got := binary.LittleEndian.Uint32(fall[4:]); got != 909 {
		t.Fatalf("dropped item = %d, want 909", got)
	}
	if got := binary.LittleEndian.Uint16(fall[17:]); got != 1 {
		t.Fatalf("dropped amount = %d, want 1", got)
	}
	if itemAID == mobAID {
		t.Fatal("the drop reused the mob's id")
	}

	body := make([]byte, 4)
	binary.LittleEndian.PutUint32(body, itemAID)
	write(t, conn, protocol.HeaderCZItemPickup, body)

	// pc_takeitem's order on the wire: the pickup animation (AREA), the item
	// disappearing (AREA), then the ack (SELF).
	opcode, act := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyAct {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_ACT", opcode)
	}
	if act[27] != protocol.ActPickupItem {
		t.Fatalf("act type = %d, want %d (pickup)", act[27], protocol.ActPickupItem)
	}
	if got := binary.LittleEndian.Uint32(act[4:]); got != itemAID {
		t.Fatalf("pickup target = %d, want the item %d", got, itemAID)
	}
	opcode, gone = readPacket(t, conn)
	if opcode != protocol.HeaderZCItemDisappear {
		t.Fatalf("opcode = 0x%04X, want ZC_ITEM_DISAPPEAR", opcode)
	}
	if got := binary.LittleEndian.Uint32(gone); got != itemAID {
		t.Fatalf("disappeared item = %d, want %d", got, itemAID)
	}

	opcode, ack := readPacket(t, conn)
	if opcode != protocol.HeaderZCItemPickupAck {
		t.Fatalf("opcode = 0x%04X, want ZC_ITEM_PICKUP_ACK", opcode)
	}
	if got := binary.LittleEndian.Uint32(ack[4:]); got != 909 {
		t.Fatalf("acked nameid = %d, want 909", got)
	}
	if got := binary.LittleEndian.Uint16(ack[2:]); got != 1 {
		t.Fatalf("acked amount = %d, want 1", got)
	}
	if ack[31] != 0 {
		t.Fatalf("ack result = %d, want 0 (success)", ack[31])
	}
	item, ok := inv.last()
	if !ok || item.NameID != 909 || item.Amount != 1 {
		t.Fatalf("inventory row = %+v (present %v)", item, ok)
	}
	// pc_additem's tail: the new SP_WEIGHT.
	opcode, weight := readPacket(t, conn)
	if opcode != protocol.HeaderZCParChange || binary.LittleEndian.Uint16(weight) != protocol.SPWeight {
		t.Fatalf("after the pickup ack: opcode 0x%04X var %d, want SP_WEIGHT", opcode, binary.LittleEndian.Uint16(weight))
	}

	// A second pickup of the same id is refused with result 6 and writes
	// nothing: "the client REQUIRES a fail packet".
	write(t, conn, protocol.HeaderCZItemPickup, body)
	opcode, ack = readPacket(t, conn)
	if opcode != protocol.HeaderZCItemPickupAck || ack[31] != 6 {
		t.Fatalf("second pickup: opcode 0x%04X result %d, want the refusal (6)", opcode, ack[31])
	}
	if item, _ := inv.last(); item.NameID != 909 {
		t.Fatalf("the refused pickup changed the inventory: %+v", item)
	}
}

// TestMapPickupRefusedWhenTheInventoryFails keeps the item on the floor when
// the database write fails, so a client never loses loot to a storage error.
func TestMapPickupRefusedWhenTheInventoryFails(t *testing.T) {
	inv := &fakeInventory{err: errors.New("db down")}
	gs, _, shard := newServerFull(t, inv, SpawnPoint{
		Map: testMap, MobID: 1002, Name: "Poring", X: 6, Y: 6, Count: 1,
	})
	conn := dial(t, gs)
	enter(t, conn)
	readPacket(t, conn) // the mob's entry

	shard.Call(func() {
		for _, e := range shard.ents {
			if e.kind == kindMob {
				e.x, e.y = 5, 6
				shard.killMob(e)
				return
			}
		}
	})
	readPacket(t, conn) // the mob's vanish
	opcode, fall := readPacket(t, conn)
	if opcode != protocol.HeaderZCItemFallEntry {
		t.Fatalf("opcode = 0x%04X, want ZC_ITEM_FALL_ENTRY", opcode)
	}
	itemAID := binary.LittleEndian.Uint32(fall)

	body := make([]byte, 4)
	binary.LittleEndian.PutUint32(body, itemAID)
	write(t, conn, protocol.HeaderCZItemPickup, body)
	opcode, ack := readPacket(t, conn)
	if opcode != protocol.HeaderZCItemPickupAck || ack[31] != 6 {
		t.Fatalf("opcode 0x%04X result %d, want the refusal (6)", opcode, ack[31])
	}
	if got := len(shard.itemsOn(testMap)); got != 1 {
		t.Fatalf("floor items = %d, want the item to stay", got)
	}
}

// The fork drops every packet but CZ_NOTIFY_ACTORINIT between CZ_ENTER and the
// load end, so a walk sent early must move nothing and answer nothing.
func TestMapPacketsBeforeLoadEndAreDropped(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))
	// accept + the fixed-length status burst
	readPacket(t, conn)
	for range statusBurstSize {
		readPacket(t, conn)
	}

	body := make([]byte, 3)
	protocol.PackPosDir(body, 7, 6, 0)
	write(t, conn, protocol.HeaderCZRequestWalk, body)

	// No answer to the early walk: the first reply on the wire is the
	// inventory list and the stand entry that follow CZ_LOAD_END_ACK, and the
	// entry still reports 5,5.
	write(t, conn, protocol.HeaderCZLoadEndAck, nil)
	readItemList(t, conn)
	opcode, stand := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("opcode = 0x%04X, want the stand entry", opcode)
	}
	if x, y, _ := protocol.UnpackPosDir(stand[59:62]); x != 5 || y != 5 {
		t.Fatalf("an early walk moved the character to %d,%d", x, y)
	}

	// After the load end the walk is served.
	write(t, conn, protocol.HeaderCZRequestWalk, body)
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderZCNotifyMove {
		t.Fatalf("opcode = 0x%04X, want ZC_NOTIFY_PLAYERMOVE", opcode)
	}
}

func TestMapWalksAreIgnoredBeforeEnter(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	write(t, conn, protocol.HeaderCZRequestWalk, []byte{0, 0, 0})
	// The handler rejects the frame and the connection closes; a refused
	// walk must never be answered.
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("want the connection to close, got a packet")
	}
}

func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}
