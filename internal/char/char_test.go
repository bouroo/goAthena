package char

import (
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
	"github.com/bouroo/goAthena/internal/zone"
)

// fakeCharacters is an in-memory character table. The mutex is not optional:
// gnet serves each connection on an event-loop goroutine, so the handler writes
// this map while the test goroutine reads it.
type fakeCharacters struct {
	mu     sync.Mutex
	chars  map[uint32]persistence.Character
	nextID uint32
}

// put seeds a character before Serve starts.
func (f *fakeCharacters) put(ch persistence.Character) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chars[ch.CharID] = ch
}

// has reports whether a character id is stored.
func (f *fakeCharacters) has(charID uint32) (persistence.Character, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.chars[charID]
	return c, ok
}

func newFakeCharacters() *fakeCharacters {
	return &fakeCharacters{chars: make(map[uint32]persistence.Character), nextID: 150000}
}

func (f *fakeCharacters) ListByAccount(_ context.Context, accountID uint32) ([]persistence.Character, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []persistence.Character
	for _, c := range f.chars {
		if c.AccountID == accountID && c.DeleteDate == 0 {
			out = append(out, c)
		}
	}
	return out, nil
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

func (f *fakeCharacters) BySlot(_ context.Context, accountID uint32, slot uint8) (persistence.Character, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.chars {
		if c.AccountID == accountID && c.Slot == slot && c.DeleteDate == 0 {
			return c, nil
		}
	}
	return persistence.Character{}, fmt.Errorf("%w: slot %d", persistence.ErrNotFound, slot)
}

func (f *fakeCharacters) NameTaken(_ context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.chars {
		if c.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func (f *fakeCharacters) Create(_ context.Context, ch persistence.Character) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	ch.CharID = f.nextID
	f.chars[ch.CharID] = ch
	return ch.CharID, nil
}

func (f *fakeCharacters) MarkDeleted(_ context.Context, charID uint32, when uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.chars[charID]
	if !ok {
		return fmt.Errorf("%w: character %d", persistence.ErrNotFound, charID)
	}
	c.DeleteDate = when
	f.chars[charID] = c
	return nil
}

func (f *fakeCharacters) Rename(_ context.Context, charID uint32, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.chars[charID]
	if !ok {
		return fmt.Errorf("%w: character %d", persistence.ErrNotFound, charID)
	}
	c.Name = name
	f.chars[charID] = c
	return nil
}

func (f *fakeCharacters) MoveSlot(_ context.Context, charID uint32, fromSlot, toSlot uint8, swapCharID uint32) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, ok := f.chars[charID]
	if !ok {
		return fmt.Errorf("%w: character %d", persistence.ErrNotFound, charID)
	}
	c.Slot = toSlot
	f.chars[charID] = c
	if swapCharID != 0 {
		s, ok := f.chars[swapCharID]
		if ok {
			s.Slot = fromSlot
			f.chars[swapCharID] = s
		}
	}
	return nil
}

// fakeAccounts is an in-memory account table.
type fakeAccounts struct{ acc persistence.Account }

func (f *fakeAccounts) ByID(_ context.Context, accountID uint32) (persistence.Account, error) {
	if f.acc.AccountID != accountID {
		return persistence.Account{}, fmt.Errorf("%w: account %d", persistence.ErrNotFound, accountID)
	}
	return f.acc, nil
}

const (
	testAccountID = 2000001
	testLoginID1  = 111111
	testLoginID2  = 222222
)

// newServer starts the char role with an account that already owns one
// character.
func newServer(t *testing.T) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	return newServerWithDelete(t, deleteByBirthdate)
}

// newServerWithDelete is newServer with the char_del_option the server reads
// per delete request. The mode is fixed before Serve starts: the handler is
// then only read from the event loop, never written after boot.
func newServerWithDelete(t *testing.T, mode uint8) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	return newServerFull(t, mode, StartPoint{})
}

// newServerWithStart is newServer with an explicit new-character position.
func newServerWithStart(t *testing.T, start StartPoint) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	return newServerFull(t, deleteByBirthdate, start)
}

func newServerFull(t *testing.T, mode uint8, start StartPoint) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	return newServerConfigured(t, mode, start, nil)
}

// newServerConfigured is newServerFull with a hook that fills the handler
// before the listener serves, so a test never writes a field the event loop
// reads.
func newServerConfigured(t *testing.T, mode uint8, start StartPoint, setup func(*Server)) (*gonet.Server, *fakeCharacters) {
	t.Helper()
	chrs := newFakeCharacters()
	chrs.put(persistence.Character{
		CharID: 150000, AccountID: testAccountID, Slot: 0, Name: "Hero",
		Class: 0, BaseLevel: 1, JobLevel: 1, Str: 1, Agi: 1, Vit: 1, Int: 1, Dex: 1, Luk: 1,
		HP: 40, MaxHP: 40, SP: 11, MaxSP: 11, Hair: 1, HairColor: 0,
		LastMap: "new_1-1", LastX: 53, LastY: 111,
		SaveMap: "prontera", SaveX: 156, SaveY: 191, Sex: "M",
	})

	store := session.NewMemory()
	if err := store.Put(context.Background(), session.Session{
		AccountID: testAccountID,
		LoginID1:  testLoginID1,
		LoginID2:  testLoginID2,
		Sex:       1,
		IP:        "127.0.0.1",
		ExpiresAt: time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatalf("store session: %v", err)
	}

	srv := &Server{
		Characters: chrs,
		Accounts: &fakeAccounts{acc: persistence.Account{
			AccountID: testAccountID, UserID: "hero", Sex: "M", Email: "hero@example.com",
			CharacterSlots: 15,
			Birthdate:      sql.NullTime{Time: time.Date(2000, 3, 17, 0, 0, 0, 0, time.UTC), Valid: true},
		}},
		Sessions: store,
		Zones: zone.New(map[string]zone.Endpoint{
			"new_1-1": {IP: "10.0.0.7", Port: 5121},
		}, zone.Endpoint{IP: "127.0.0.1", Port: 5121}),
		Log:          slog.New(slog.DiscardHandler),
		DeleteOption: mode,
		Start:        start,
	}
	if setup != nil {
		setup(srv)
	}

	gs := &gonet.Server{
		Addr:        "127.0.0.1:0",
		Name:        "char",
		Table:       protocol.TableChar,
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
	case protocol.HeaderHCAcceptEnter2:
		rest := make([]byte, 27)
		readFull(t, conn, rest)
		return opcode, rest[2:]
	case protocol.HeaderHCAcceptEnter, protocol.HeaderHCBlockCharacter, protocol.HeaderHCAckCharInfoPerPage, protocol.HeaderHCNotifyAccessibleMap:
		lenBuf := make([]byte, 2)
		readFull(t, conn, lenBuf)
		length := int(binary.LittleEndian.Uint16(lenBuf))
		body := make([]byte, length-4)
		readFull(t, conn, body)
		return opcode, body
	case protocol.HeaderHCAckIsValidName:
		rest := make([]byte, 2)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCAckChangeName:
		rest := make([]byte, 4)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCAckChangeSlot:
		rest := make([]byte, 6)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCCharListNotify:
		rest := make([]byte, 4)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCNotifyZoneSvr:
		rest := make([]byte, 154)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCAcceptMakeChar:
		rest := make([]byte, 175)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCRefuseEnter, protocol.HeaderHCRefuseMakeChar, protocol.HeaderHCRefuseDelete:
		rest := make([]byte, 1)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCAcceptDelete:
		return opcode, nil
	case protocol.HeaderHCDeleteChar3Reserved:
		rest := make([]byte, 12)
		readFull(t, conn, rest)
		return opcode, rest
	case protocol.HeaderHCDeleteChar3, protocol.HeaderHCDeleteChar3Cancel:
		rest := make([]byte, 8)
		readFull(t, conn, rest)
		return opcode, rest
	default:
		t.Fatalf("unexpected opcode 0x%04X", opcode)
		return 0, nil
	}
}

// connect sends the 0x0065 packet the client sends after the login role.
func connect(t *testing.T, conn net.Conn) {
	t.Helper()
	body := make([]byte, 15)
	binary.LittleEndian.PutUint32(body[0:], testAccountID)
	binary.LittleEndian.PutUint32(body[4:], testLoginID1)
	binary.LittleEndian.PutUint32(body[8:], testLoginID2)
	body[14] = 1

	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCLReqConnect)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
}

func TestCharListIsSentAfterConnect(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	connect(t, conn)

	// rAthena echoes the account id first.
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	if got := binary.LittleEndian.Uint32(echo); got != testAccountID {
		t.Fatalf("account id echo = %d, want %d", got, testAccountID)
	}

	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderHCAcceptEnter2 {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAcceptEnter2)
	}
	if body[0] != MinChars || body[3] != 15 || body[4] != MaxChars {
		t.Fatalf("slot layout = normal %d producible %d total %d", body[0], body[3], body[4])
	}

	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderHCAcceptEnter {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAcceptEnter)
	}
	if len(body) != 23+protocol.CharacterInfoSize {
		t.Fatalf("list body = %d bytes, want %d", len(body), 23+protocol.CharacterInfoSize)
	}
	if got := binary.LittleEndian.Uint32(body[23:]); got != 150000 {
		t.Fatalf("first character id = %d, want 150000", got)
	}
	if got := cString(body[23+108 : 23+108+24]); got != "Hero" {
		t.Fatalf("character name = %q, want Hero", got)
	}

	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderHCCharListNotify {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCCharListNotify)
	}
	if got := binary.LittleEndian.Uint32(body); got != 5 {
		t.Fatalf("pages = %d, want 5", got)
	}

	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderHCBlockCharacter {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCBlockCharacter)
	}
	if len(body) != 0 {
		t.Fatalf("blocked characters = %d, want 0", len(body))
	}
}

func TestCharListReqAnswersPerPage(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)
	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	req := make([]byte, 2)
	binary.LittleEndian.PutUint16(req, protocol.HeaderCHCharListReq)
	if _, err := conn.Write(req); err != nil {
		t.Fatal(err)
	}
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderHCAckCharInfoPerPage {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAckCharInfoPerPage)
	}
	if len(body) != protocol.CharacterInfoSize {
		t.Fatalf("per-page body = %d bytes, want %d", len(body), protocol.CharacterInfoSize)
	}

	// Add two more characters (total 3) to trigger the fork's empty follow-up packet.
	if _, err := chrs.Create(t.Context(), persistence.Character{AccountID: testAccountID, Slot: 1, Name: "HeroTwo", Sex: "M"}); err != nil {
		t.Fatal(err)
	}
	if _, err := chrs.Create(t.Context(), persistence.Character{AccountID: testAccountID, Slot: 2, Name: "HeroThree", Sex: "F"}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Write(req); err != nil {
		t.Fatal(err)
	}
	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderHCAckCharInfoPerPage || len(body) != 3*protocol.CharacterInfoSize {
		t.Fatalf("3-char response = 0x%04X (%d bytes), want 0x%04X (%d bytes)",
			opcode, len(body), protocol.HeaderHCAckCharInfoPerPage, 3*protocol.CharacterInfoSize)
	}
	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderHCAckCharInfoPerPage || len(body) != 0 {
		t.Fatalf("3-char terminator = 0x%04X (%d bytes), want empty 0x%04X",
			opcode, len(body), protocol.HeaderHCAckCharInfoPerPage)
	}
}

func TestCharDeleteTrio(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	// Step 1: Reserve deletion (0x0827 -> 0x0828).
	reserve := make([]byte, 6)
	binary.LittleEndian.PutUint16(reserve, protocol.HeaderCHDeleteChar3Reserved)
	binary.LittleEndian.PutUint32(reserve[2:], 150000)
	if _, err := conn.Write(reserve); err != nil {
		t.Fatal(err)
	}
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderHCDeleteChar3Reserved {
		t.Fatalf("reserve opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCDeleteChar3Reserved)
	}
	if res := int32(binary.LittleEndian.Uint32(body[4:])); res != deleteReserveOK {
		t.Fatalf("reserve result = %d, want %d", res, deleteReserveOK)
	}
	if date := binary.LittleEndian.Uint32(body[8:]); date != charDeleteDelaySeconds {
		t.Fatalf("reserve date = %d, want %d", date, charDeleteDelaySeconds)
	}

	// Step 2: Cancel deletion (0x082B -> 0x082C).
	cancel := make([]byte, 6)
	binary.LittleEndian.PutUint16(cancel, protocol.HeaderCHDeleteChar3Cancel)
	binary.LittleEndian.PutUint32(cancel[2:], 150000)
	if _, err := conn.Write(cancel); err != nil {
		t.Fatal(err)
	}
	opcode, body = readPacket(t, conn)
	if opcode != protocol.HeaderHCDeleteChar3Cancel {
		t.Fatalf("cancel opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCDeleteChar3Cancel)
	}
	if res := int32(binary.LittleEndian.Uint32(body[4:])); res != deleteCancelOK {
		t.Fatalf("cancel result = %d, want %d", res, deleteCancelOK)
	}

	// Step 3: Accept deletion with wrong birthdate (0x0829 -> 0x082A result 5).
	assertDeleteAccept(t, conn, 150000, "000101", 0, deleteAcceptWrongKey)

	// Step 4: Accept deletion with matching YYMMDD (000317 for 2000-03-17).
	// Expect char list refresh (4 packets) then 0x082A result 1.
	assertDeleteAccept(t, conn, 150000, "000317", 4, deleteAcceptOK)
}

func assertDeleteAccept(t *testing.T, conn net.Conn, cid uint32, birthdate string, drain int, want int32) {
	t.Helper()
	accept := make([]byte, 12)
	binary.LittleEndian.PutUint16(accept, protocol.HeaderCHDeleteChar3)
	binary.LittleEndian.PutUint32(accept[2:], cid)
	copy(accept[6:], birthdate)
	if _, err := conn.Write(accept); err != nil {
		t.Fatal(err)
	}
	for range drain {
		readPacket(t, conn)
	}
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderHCDeleteChar3 {
		t.Fatalf("accept opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCDeleteChar3)
	}
	if res := int32(binary.LittleEndian.Uint32(body[4:])); res != want {
		t.Fatalf("accept result = %d, want %d", res, want)
	}
}

func TestCharConnectRefusesUnknownSession(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	body := make([]byte, 15)
	binary.LittleEndian.PutUint32(body[0:], testAccountID)
	binary.LittleEndian.PutUint32(body[4:], 999) // a login id the login role never minted
	body[14] = 1
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCLReqConnect)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}

	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderHCRefuseEnter {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCRefuseEnter)
	}
	if body[0] != 0 {
		t.Fatalf("error = %d, want 0", body[0])
	}
}

func TestCharSelectSendsMapServer(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	connect(t, conn)
	// Drain the char list.
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	sel := []byte{byte(protocol.HeaderCHSelectChar), 0x00, 0x00}
	if _, err := conn.Write(sel); err != nil {
		t.Fatal(err)
	}
	opcode, body := readPacket(t, conn)
	if opcode != protocol.HeaderHCNotifyZoneSvr {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCNotifyZoneSvr)
	}
	if got := binary.LittleEndian.Uint32(body[0:]); got != 150000 {
		t.Fatalf("CID = %d, want 150000", got)
	}
	// last_map wins over save_map: the map server places the character on
	// last_point too, so the two must agree.
	if got := cString(body[4:20]); got != "new_1-1.gat" {
		t.Fatalf("mapname = %q, want new_1-1.gat (the last point, not the save point)", got)
	}
	if !bytesEqual(body[20:24], []byte{10, 0, 0, 7}) {
		t.Fatalf("ip = %v, want 10.0.0.7", body[20:24])
	}
	if got := binary.LittleEndian.Uint16(body[24:]); got != 5121 {
		t.Fatalf("port = %d, want 5121", got)
	}
}

func TestCharMakeCreatesCharacter(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)

	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	body := make([]byte, 34)
	copy(body[0:], "Newbie")
	body[24] = 1 // slot
	binary.LittleEndian.PutUint16(body[25:], 7)
	binary.LittleEndian.PutUint16(body[27:], 3)
	binary.LittleEndian.PutUint32(body[29:], 0)
	body[33] = 1
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHMakeChar)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}

	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderHCAcceptMakeChar {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAcceptMakeChar)
	}
	if got := cString(resp[108 : 108+24]); got != "Newbie" {
		t.Fatalf("name = %q, want Newbie", got)
	}
	if got := resp[138]; got != 1 {
		t.Fatalf("slot = %d, want 1", got)
	}
	if _, ok := chrs.has(150001); !ok {
		t.Fatal("the character was not stored")
	}
}

// TestCharMakeUsesTheConfiguredStartPoint is the regression for the default
// path: a new character must be created where the map shard can validate its
// cells and has spawns, not on the training ground the shipped map cache does
// not carry.
func TestCharMakeUsesTheConfiguredStartPoint(t *testing.T) {
	gs, chrs := newServerWithStart(t, StartPoint{Map: "prontera", X: 156, Y: 191})
	conn := dial(t, gs)

	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	body := make([]byte, 34)
	copy(body[0:], "Starter")
	body[24] = 1
	body[33] = 1
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHMakeChar)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderHCAcceptMakeChar {
		t.Fatalf("opcode = 0x%04X, want HC_ACCEPT_MAKE_CHAR", opcode)
	}

	ch, ok := chrs.has(150001)
	if !ok {
		t.Fatal("the character was not stored")
	}
	if ch.LastMap != "prontera" || ch.LastX != 156 || ch.LastY != 191 {
		t.Fatalf("last point = %s %d,%d, want prontera 156,191", ch.LastMap, ch.LastX, ch.LastY)
	}
	if ch.SaveMap != "prontera" || ch.SaveX != 156 || ch.SaveY != 191 {
		t.Fatalf("save point = %s %d,%d, want prontera 156,191", ch.SaveMap, ch.SaveX, ch.SaveY)
	}
}

// TestCharMakeFallsBackToTheTrainingGround pins the zero-value behaviour: a
// server without a configured start uses char_athena.conf's start_point_pre.
func TestCharMakeFallsBackToTheTrainingGround(t *testing.T) {
	gs, chrs := newServerWithStart(t, StartPoint{})
	conn := dial(t, gs)

	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	body := make([]byte, 34)
	copy(body[0:], "Novice")
	body[24] = 1
	body[33] = 1
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHMakeChar)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderHCAcceptMakeChar {
		t.Fatalf("opcode = 0x%04X, want HC_ACCEPT_MAKE_CHAR", opcode)
	}
	ch, _ := chrs.has(150001)
	if ch.LastMap != "new_1-1" || ch.LastX != 53 || ch.LastY != 111 {
		t.Fatalf("last point = %s %d,%d, want new_1-1 53,111", ch.LastMap, ch.LastX, ch.LastY)
	}
}

func TestCharMakeRefusesTakenName(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}

	body := make([]byte, 34)
	copy(body[0:], "Hero") // already in use
	body[24] = 1
	body[33] = 1
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHMakeChar)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}

	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderHCRefuseMakeChar {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCRefuseMakeChar)
	}
	if resp[0] != refuseMakeNameTaken {
		t.Fatalf("error = %d, want %d", resp[0], refuseMakeNameTaken)
	}
}

// sendDelete sends the CH_DELETE_CHAR packet with the given key.
func sendDelete(t *testing.T, conn net.Conn, key string) {
	t.Helper()
	body := make([]byte, 54)
	binary.LittleEndian.PutUint32(body[0:], 150000)
	copy(body[4:], key)
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHDeleteChar)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
}

// connectAndDrain connects and reads the whole character list.
func connectAndDrain(t *testing.T, conn net.Conn) {
	t.Helper()
	connect(t, conn)
	echo := make([]byte, 4)
	readFull(t, conn, echo)
	for range 4 {
		readPacket(t, conn)
	}
}

// The fork's char_athena.conf sets char_del_option 2, the birthdate. The
// client sends the YYMMDD tail of the stored date.
func TestCharDeleteAcceptsBirthdate(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	connectAndDrain(t, conn)
	sendDelete(t, conn, "00-03-17")

	opcode, _ := readPacket(t, conn)
	if opcode != protocol.HeaderHCAcceptDelete {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAcceptDelete)
	}
}

// The e-mail mode is selected by the server's char_del_option.
func TestCharDeleteAcceptsAccountEmailInEmailMode(t *testing.T) {
	gs, _ := newServerWithDelete(t, deleteByEmail)
	conn := dial(t, gs)

	connectAndDrain(t, conn)
	sendDelete(t, conn, "hero@example.com")

	opcode, _ := readPacket(t, conn)
	if opcode != protocol.HeaderHCAcceptDelete {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCAcceptDelete)
	}
}

// In the birthdate mode the e-mail is not the key.
func TestCharDeleteRefusesEmailInBirthdateMode(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	connectAndDrain(t, conn)
	sendDelete(t, conn, "hero@example.com")

	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderHCRefuseDelete {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCRefuseDelete)
	}
	if resp[0] != refuseDeleteWrongKey {
		t.Fatalf("error = %d, want %d", resp[0], refuseDeleteWrongKey)
	}
}

func TestCharDeleteRefusesWrongKey(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)

	connectAndDrain(t, conn)
	sendDelete(t, conn, "99-13-31")

	opcode, resp := readPacket(t, conn)
	if opcode != protocol.HeaderHCRefuseDelete {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderHCRefuseDelete)
	}
	if resp[0] != refuseDeleteWrongKey {
		t.Fatalf("error = %d, want %d", resp[0], refuseDeleteWrongKey)
	}
}

// cString reads a NUL-terminated field.
func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// fakeStartItems records the rows the char role seeds on creation.
type fakeStartItems struct {
	mu   sync.Mutex
	rows []persistence.Item
	err  error
}

func (f *fakeStartItems) InsertInventory(_ context.Context, _ uint32, it persistence.Item) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return 0, f.err
	}
	f.rows = append(f.rows, it)
	return uint32(len(f.rows)), nil //nolint:gosec // test-only index
}

// TestCharMakeSeedsStartItems pins char_athena.conf's start_items shape on
// character creation: one row per triple, identified, with the configured equip
// mask (conf/char_athena.conf:125, src/char/char.cpp:1518).
func TestCharMakeSeedsStartItems(t *testing.T) {
	inv := &fakeStartItems{}
	kit := []StartItem{
		{ItemID: 1201, Amount: 1, Equip: 2},  // Knife at EQP_WEAPON
		{ItemID: 2301, Amount: 1, Equip: 16}, // Cotton Shirt at EQP_ARMOR
		{ItemID: 501, Amount: 5, Equip: 0},   // five Red Potions loose
	}
	gs, _ := newServerConfigured(t, deleteByBirthdate, StartPoint{}, func(srv *Server) {
		srv.Inventory = inv
		srv.StartItems = kit
	})

	conn := dial(t, gs)
	connectAndDrain(t, conn)

	body := make([]byte, 34)
	copy(body[0:], "KitHero")
	body[24] = 0 // slot
	binary.LittleEndian.PutUint16(body[25:], 7)
	binary.LittleEndian.PutUint16(body[27:], 3)
	binary.LittleEndian.PutUint32(body[29:], 0)
	body[33] = 1
	pkt := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHMakeChar)
	copy(pkt[2:], body)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	if opcode, _ := readPacket(t, conn); opcode != protocol.HeaderHCAcceptMakeChar {
		t.Fatalf("opcode = 0x%04X, want HC_ACCEPT_MAKECHAR", opcode)
	}

	inv.mu.Lock()
	defer inv.mu.Unlock()
	if len(inv.rows) != 3 {
		t.Fatalf("seeded %d rows, want 3", len(inv.rows))
	}
	for i, want := range kit {
		got := inv.rows[i]
		if got.NameID != want.ItemID || got.Amount != want.Amount || got.Equip != want.Equip || got.Identify != 1 {
			t.Fatalf("row %d = %+v, want %+v identified", i, got, want)
		}
	}
}

func TestCharRenameFlow(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)
	connectAndDrain(t, conn)

	checkPkt := make([]byte, 34)
	binary.LittleEndian.PutUint16(checkPkt, protocol.HeaderCHReqIsValidName)
	binary.LittleEndian.PutUint32(checkPkt[2:], testAccountID)
	binary.LittleEndian.PutUint32(checkPkt[6:], 150000)
	copy(checkPkt[10:], "Renamed")
	if _, err := conn.Write(checkPkt); err != nil {
		t.Fatal(err)
	}
	op, body := readPacket(t, conn)
	if op != protocol.HeaderHCAckIsValidName || binary.LittleEndian.Uint16(body) != 1 {
		t.Fatalf("isValidName = (0x%04X, %x), want (0x028E, 1)", op, body)
	}

	renamePkt := make([]byte, 30)
	binary.LittleEndian.PutUint16(renamePkt, protocol.HeaderCHReqChangeName)
	binary.LittleEndian.PutUint32(renamePkt[2:], 150000)
	copy(renamePkt[6:], "Renamed")
	if _, err := conn.Write(renamePkt); err != nil {
		t.Fatal(err)
	}
	op, body = readPacket(t, conn)
	if op != protocol.HeaderHCAckChangeName || binary.LittleEndian.Uint32(body) != 0 {
		t.Fatalf("changeName = (0x%04X, %x), want (0x08FD, 0)", op, body)
	}
	for range 4 {
		readPacket(t, conn)
	}
	got, err := chrs.ByID(t.Context(), 150000)
	if err != nil || got.Name != "Renamed" {
		t.Fatalf("stored char = (%+v, %v), want Name=Renamed", got, err)
	}
}

func TestCharMoveSlot(t *testing.T) {
	gs, chrs := newServer(t)
	conn := dial(t, gs)
	connectAndDrain(t, conn)

	pkt := make([]byte, 8)
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHReqChangeSlot)
	binary.LittleEndian.PutUint16(pkt[2:], 0)
	binary.LittleEndian.PutUint16(pkt[4:], 2)
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	op, body := readPacket(t, conn)
	if op != protocol.HeaderHCAckChangeSlot || binary.LittleEndian.Uint16(body[2:]) != 0 {
		t.Fatalf("moveSlot = (0x%04X, %x), want (0x0B70, reason=0)", op, body)
	}
	for range 4 {
		readPacket(t, conn)
	}
	got, err := chrs.ByID(t.Context(), 150000)
	if err != nil || got.Slot != 2 {
		t.Fatalf("stored char = (%+v, %v), want Slot=2", got, err)
	}
}

func TestSelectAccessibleMapRefused(t *testing.T) {
	gs, _ := newServer(t)
	conn := dial(t, gs)
	connectAndDrain(t, conn)

	pkt := make([]byte, 4)
	binary.LittleEndian.PutUint16(pkt, protocol.HeaderCHSelectAccessibleMap)
	pkt[2] = 0
	pkt[3] = 0
	if _, err := conn.Write(pkt); err != nil {
		t.Fatal(err)
	}
	op, _ := readPacket(t, conn)
	if op != protocol.HeaderHCRefuseEnter {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", op, protocol.HeaderHCRefuseEnter)
	}
}
