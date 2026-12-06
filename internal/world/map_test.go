package world

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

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

const (
	testAccountID = 2000001
	testCharID    = 150000
	testAuthCode  = 987654321
	testMap       = "prt_fild08"
)

// testGrid is a 10x10 map with a single wall at (1,1), so both the accept and
// the refused walk are provable.
func testGrid(t *testing.T) *mapcache.Map {
	t.Helper()
	cells := make([]mapcache.Cell, 10*10)
	cells[1+1*10] = 1
	return &mapcache.Map{Name: testMap, Xs: 10, Ys: 10, Cells: cells}
}

// newServer starts the map role for a character standing at 5,5 with the
// session the login role would have minted.
func newServer(t *testing.T) (*gonet.Server, *fakeCharacters) {
	t.Helper()

	chrs := newFakeCharacters()
	chrs.chars[testCharID] = persistence.Character{
		CharID: testCharID, AccountID: testAccountID, Slot: 0, Name: "Hero",
		Class: 0, BaseLevel: 12, JobLevel: 3,
		HP: 100, MaxHP: 120, SP: 20, MaxSP: 30, Zeny: 4321,
		StatusPoint: 7, SkillPoint: 2,
		Hair: 3, HairColor: 5, ClothesColor: 1, Body: 0,
		LastMap: testMap, LastX: 5, LastY: 5,
		SaveMap: testMap, SaveX: 5, SaveY: 5, Sex: "M",
	}

	store := session.NewMemory()
	if err := store.Put(context.Background(), session.Session{
		AccountID: testAccountID,
		LoginID1:  testAuthCode,
		LoginID2:  42,
		Sex:       1,
		IP:        "127.0.0.1",
		ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("store session: %v", err)
	}

	srv := &Server{
		Characters: chrs,
		Sessions:   store,
		Grids:      map[string]*mapcache.Map{testMap: testGrid(t)},
		Log:        slog.New(slog.DiscardHandler),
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
	ctx, cancel := context.WithCancel(context.Background())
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
	return gs, chrs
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
		rest := make([]byte, 1)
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
	// 10 par changes (see sendStatus) plus the two 64-bit exp values.
	for range 12 {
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
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCNotifyStandEntry {
		t.Fatalf("after CZ_LOAD_END_ACK: opcode = 0x%04X, want ZC_NOTIFY_STANDENTRY11", opcode)
	}
	return accept, body, par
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
	chrs.chars[testCharID] = func() persistence.Character {
		c := chrs.chars[testCharID]
		c.BaseExp = 1 << 40 // wider than int32 on purpose
		c.JobExp = 12345
		return c
	}()
	conn := dial(t, gs)
	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))

	readPacket(t, conn) // ZC_ACCEPT_ENTER
	exp := make(map[uint16]int64)
	for range 12 {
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

func TestMapEnterRefusesABadAuthCode(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)

	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode+1, 1))
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderZCRefuseEnter {
		t.Fatalf("opcode = 0x%04X, want ZC_REFUSE_ENTER", opcode)
	}
	if body[0] != refuseBadAccount {
		t.Fatalf("error = %d, want %d", body[0], refuseBadAccount)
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

func TestMapChangeDirIsEchoed(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	enter(t, conn)

	write(t, conn, protocol.HeaderCZChangeDir, []byte{0x09, 0x00, 0x06})
	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderZCChangeDir {
		t.Fatalf("opcode = 0x%04X, want ZC_CHANGE_DIRECTION", opcode)
	}
	if got := binary.LittleEndian.Uint32(resp); got != testAccountID {
		t.Fatalf("srcId = %d", got)
	}
	if got := binary.LittleEndian.Uint16(resp[4:]); got != 9 {
		t.Fatalf("headDir = %d, want 9", got)
	}
	if resp[6] != 6 {
		t.Fatalf("dir = %d, want 6", resp[6])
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

// The fork drops every packet but CZ_NOTIFY_ACTORINIT between CZ_ENTER and the
// load end, so a walk sent early must move nothing and answer nothing.
func TestMapPacketsBeforeLoadEndAreDropped(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	write(t, conn, protocol.HeaderCZEnter, czEnter(testAccountID, testCharID, testAuthCode, 1))
	// accept + the fixed-length status burst
	readPacket(t, conn)
	for range 12 {
		readPacket(t, conn)
	}

	body := make([]byte, 3)
	protocol.PackPosDir(body, 7, 6, 0)
	write(t, conn, protocol.HeaderCZRequestWalk, body)

	// No answer to the early walk: the next reply on the wire is the stand
	// entry that follows CZ_LOAD_END_ACK, and it still reports 5,5.
	write(t, conn, protocol.HeaderCZLoadEndAck, nil)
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
