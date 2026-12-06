package protocol

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
)

// The offsets asserted here were read from the packed C structs in
// third_party/rathenaThailand (offsetof/sizeof at PACKETVER 20250604). They
// are the regression guard for the whole compatibility kernel: if a layout
// shifts, a real client breaks silently.

//nolint:gocyclo // one assertion per field; splitting hides the layout
func TestAcceptLoginLayout(t *testing.T) {
	p := ACAcceptLogin{
		LoginID1: 0x11223344,
		AID:      2000001,
		LoginID2: 0x55667788,
		Sex:      1,
		Token:    "tok",
		Servers: []CharServer{
			{IP: [4]byte{10, 0, 0, 5}, Port: 6121, Name: "Thai Classic", Users: 7, Type: 0, New: 1},
			{IP: [4]byte{10, 0, 0, 6}, Port: 6122, Name: "second"},
		},
	}
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if want := 64 + 2*160; len(b) != want {
		t.Fatalf("len = %d, want %d", len(b), want)
	}
	if got := binary.LittleEndian.Uint16(b); got != HeaderACAcceptLogin {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", got, HeaderACAcceptLogin)
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != uint16(len(b)) {
		t.Fatalf("packetLength = %d, want %d", got, len(b))
	}
	if got := binary.LittleEndian.Uint32(b[4:]); got != p.LoginID1 {
		t.Fatalf("login_id1 = %#x", got)
	}
	if got := binary.LittleEndian.Uint32(b[8:]); got != p.AID {
		t.Fatalf("AID = %d", got)
	}
	if got := binary.LittleEndian.Uint32(b[12:]); got != p.LoginID2 {
		t.Fatalf("login_id2 = %#x", got)
	}
	if b[46] != 1 {
		t.Fatalf("sex = %d, want 1 at offset 46", b[46])
	}
	if got := string(bytes.TrimRight(b[47:64], "\x00")); got != "tok" {
		t.Fatalf("token = %q at offset 47", got)
	}
	// First char_server starts at 64; ip@0 port@4 name@6 users@26 type@28 new@30.
	if !bytes.Equal(b[64:68], []byte{10, 0, 0, 5}) {
		t.Fatalf("server ip = %v, want network order 10.0.0.5", b[64:68])
	}
	if got := binary.LittleEndian.Uint16(b[68:]); got != 6121 {
		t.Fatalf("server port = %d, want 6121", got)
	}
	if got := string(bytes.TrimRight(b[70:90], "\x00")); got != "Thai Classic" {
		t.Fatalf("server name = %q", got)
	}
	if got := binary.LittleEndian.Uint16(b[90:]); got != 7 {
		t.Fatalf("server users = %d, want 7", got)
	}
	if got := binary.LittleEndian.Uint16(b[92:]); got != 0 {
		t.Fatalf("server type = %d, want 0", got)
	}
	if got := binary.LittleEndian.Uint16(b[94:]); got != 1 {
		t.Fatalf("server new = %d, want 1", got)
	}
	if b[96] != 0 || b[127] != 0 {
		t.Fatal("the unknown[128] tail of the server entry must stay zero")
	}
}

func TestCALoginRoundTrip(t *testing.T) {
	body := make([]byte, 53)
	binary.LittleEndian.PutUint32(body[0:], 55)
	copy(body[4:], "user1")
	copy(body[4+NameLength:], "secret")
	body[52] = 0

	got, err := DecodeCALogin(body)
	if err != nil {
		t.Fatalf("DecodeCALogin: %v", err)
	}
	if got.Version != 55 || got.Username != "user1" || got.Password != "secret" || got.ClientType != 0 {
		t.Fatalf("decoded %+v", got)
	}
	if _, err := DecodeCALogin(body[:52]); err == nil {
		t.Fatal("want an error for a truncated body")
	}
}

func TestCALogin2RoundTrip(t *testing.T) {
	body := make([]byte, 45)
	binary.LittleEndian.PutUint32(body[0:], 55)
	copy(body[4:], "md5user")
	for i := range 16 {
		body[4+NameLength+i] = byte(i)
	}
	body[44] = 7

	got, err := DecodeCALogin2(body)
	if err != nil {
		t.Fatalf("DecodeCALogin2: %v", err)
	}
	if got.Username != "md5user" || got.ClientType != 7 {
		t.Fatalf("decoded %+v", got)
	}
	for i := range 16 {
		if got.PasswordMD5[i] != byte(i) {
			t.Fatalf("digest byte %d = %d", i, got.PasswordMD5[i])
		}
	}
}

//nolint:gocyclo // one assertion per field; splitting hides the layout
func TestCharacterInfoLayout(t *testing.T) {
	c := CharacterInfo{
		ID:          150000,
		Exp:         123456789012,
		Money:       5000,
		JobExp:      98765432109,
		JobLevel:    3,
		HP:          900,
		MaxHP:       1000,
		SP:          80,
		MaxSP:       90,
		Speed:       150,
		Job:         0,
		Head:        1,
		Body:        2,
		Weapon:      4,
		Level:       42,
		SPPoint:     8,
		Accessory:   5,
		Shield:      6,
		Accessory2:  7,
		Accessory3:  8,
		HeadPalette: 9,
		BodyPalette: 10,
		Name:        "Hero",
		Str:         11, Agi: 12, Vit: 13, Int: 14, Dex: 15, Luk: 16,
		Slot:        0,
		HairColor:   17,
		MapName:     "prontera",
		DelRevDate:  0,
		RobePalette: 0,
		Sex:         1,
	}
	b := make([]byte, CharacterInfoSize)
	c.Append(b)

	if got := binary.LittleEndian.Uint32(b[0:]); got != c.ID {
		t.Fatalf("GID = %d", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[4:])); got != c.Exp {
		t.Fatalf("exp = %d, want %d (int64 at offset 4)", got, c.Exp)
	}
	if got := int32(binary.LittleEndian.Uint32(b[12:])); got != c.Money {
		t.Fatalf("money = %d", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[16:])); got != c.JobExp {
		t.Fatalf("jobexp = %d at offset 16", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[50:])); got != c.HP {
		t.Fatalf("hp = %d at offset 50 (int64)", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[58:])); got != c.MaxHP {
		t.Fatalf("maxhp = %d at offset 58", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[66:])); got != c.SP {
		t.Fatalf("sp = %d at offset 66", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[74:])); got != c.MaxSP {
		t.Fatalf("maxsp = %d at offset 74", got)
	}
	if got := int16(binary.LittleEndian.Uint16(b[82:])); got != c.Speed {
		t.Fatalf("speed = %d at offset 82", got)
	}
	if got := int16(binary.LittleEndian.Uint16(b[92:])); got != c.Level {
		t.Fatalf("level = %d at offset 92", got)
	}
	if got := cString(b[108 : 108+CharacterNameField]); got != c.Name {
		t.Fatalf("name = %q at offset 108", got)
	}
	if b[132] != c.Str || b[137] != c.Luk {
		t.Fatalf("stats at 132..137 = %v", b[132:138])
	}
	if b[138] != c.Slot || b[139] != c.HairColor {
		t.Fatalf("slot/hairColor at 138/139 = %d/%d", b[138], b[139])
	}
	if got := cString(b[142:158]); got != c.MapName {
		t.Fatalf("mapName = %q at offset 142", got)
	}
	if b[174] != c.Sex {
		t.Fatalf("sex = %d, want 1 at offset 174", b[174])
	}
}

func TestHCAcceptEnterLayout(t *testing.T) {
	p := HCAcceptEnter{
		Total:        15,
		PremiumStart: 6,
		PremiumEnd:   9,
		Characters:   []CharacterInfo{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}},
	}
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if want := 27 + 2*CharacterInfoSize; len(b) != want {
		t.Fatalf("len = %d, want %d", len(b), want)
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != uint16(len(b)) {
		t.Fatalf("packetLength = %d", got)
	}
	if b[4] != 15 || b[5] != 6 || b[6] != 9 {
		t.Fatalf("total/premium = %d/%d/%d", b[4], b[5], b[6])
	}
	if got := binary.LittleEndian.Uint32(b[27:]); got != 1 {
		t.Fatalf("first character GID = %d at offset 27", got)
	}
}

func TestHCNotifyZoneSvrLayout(t *testing.T) {
	p := HCNotifyZoneSvr{
		CID:     42,
		MapName: "prontera.gat",
		IP:      [4]byte{192, 168, 1, 10},
		Port:    5121,
	}
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 156 {
		t.Fatalf("len = %d, want 156", len(b))
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 42 {
		t.Fatalf("CID = %d", got)
	}
	if got := cString(b[6:22]); got != "prontera.gat" {
		t.Fatalf("mapname = %q", got)
	}
	if !bytes.Equal(b[22:26], []byte{192, 168, 1, 10}) {
		t.Fatalf("ip = %v, want network order", b[22:26])
	}
	if got := binary.LittleEndian.Uint16(b[26:]); got != 5121 {
		t.Fatalf("port = %d", got)
	}
	if b[28] != 0 || b[155] != 0 {
		t.Fatal("domain field must stay zero")
	}
}

func TestCZEnterRoundTrip(t *testing.T) {
	body := make([]byte, 17)
	binary.LittleEndian.PutUint32(body[0:], 2000001)
	binary.LittleEndian.PutUint32(body[4:], 150000)
	binary.LittleEndian.PutUint32(body[8:], 0xDEADBEEF)
	binary.LittleEndian.PutUint32(body[12:], 1234)
	body[16] = 1

	got, err := DecodeCZEnter(body)
	if err != nil {
		t.Fatalf("DecodeCZEnter: %v", err)
	}
	want := CZEnter{AccountID: 2000001, CharID: 150000, AuthCode: 0xDEADBEEF, ClientTick: 1234, Sex: 1}
	if got != want {
		t.Fatalf("decoded %+v, want %+v", got, want)
	}
}

func TestCZRequestWalkUnpacksPosition(t *testing.T) {
	// x=100, y=200, dir=7 packed by the inverse of RBUFPOS:
	// x = b0<<2 | b1>>6, y = (b1&0x3F)<<4 | b2>>4, dir = b2&0x0F.
	x, y, dir := 100, 200, 7
	body := [3]byte{
		byte(x >> 2),
		byte((x&0x3)<<6) | byte(y>>4),
		byte((y&0xF)<<4) | byte(dir),
	}
	got, err := DecodeCZRequestWalk(body[:])
	if err != nil {
		t.Fatalf("DecodeCZRequestWalk: %v", err)
	}
	if got.X != 100 || got.Y != 200 || got.Dir != 7 {
		t.Fatalf("decoded %+v, want x=100 y=200 dir=7", got)
	}
}

func TestZCAcceptEnterLayout(t *testing.T) {
	b, err := ZCAcceptEnter{StartTime: 0x01020304, X: 150, Y: 160, Dir: 4}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 13 {
		t.Fatalf("len = %d, want 13", len(b))
	}
	if got := binary.LittleEndian.Uint16(b); got != HeaderZCAcceptEnter {
		t.Fatalf("opcode = 0x%04X", got)
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 0x01020304 {
		t.Fatalf("startTime = %#x", got)
	}
	if b[6] != 150 || b[7] != 160 || b[8] != 4 {
		t.Fatalf("posDir = %v, want 150/160/4", b[6:9])
	}
	if b[9] != 16 || b[10] != 16 {
		t.Fatalf("xSize/ySize = %d/%d", b[9], b[10])
	}
}

func TestZCNotifyMoveLayout(t *testing.T) {
	p := ZCNotifyMove{MoveStartTime: 999}
	p.Path = [6]byte{1, 2, 3, 4, 5, 6}
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 12 {
		t.Fatalf("len = %d, want 12", len(b))
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 999 {
		t.Fatalf("moveStartTime = %d", got)
	}
	if !bytes.Equal(b[6:], p.Path[:]) {
		t.Fatalf("moveData = %v", b[6:])
	}
}

func TestEncodeRefusesWrongFixedSize(t *testing.T) {
	if _, err := EncodeFrame(HeaderHCRefuseEnter, make([]byte, 10)); err == nil {
		t.Fatal("EncodeFrame: want an error for a 10-byte HC_REFUSE_ENTER body")
	}
	if _, err := EncodeFrame(HeaderHCRefuseEnter, make([]byte, 1)); err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	if _, err := EncodeFrame(HeaderCALogin, make([]byte, 53)); !errors.Is(err, ErrUnknownOpcode) {
		t.Fatalf("EncodeFrame(CA_LOGIN) err = %v, want ErrUnknownOpcode", err)
	}
}

func TestFrameLengthAndReadFrame(t *testing.T) {
	// PING (0x0187) is a 6-byte char-server inbound packet.
	ping := []byte{0x87, 0x01, 0, 0, 0, 0}
	if n, err := DecoderFor(TableChar).FrameLength(ping); err != nil || n != 6 {
		t.Fatalf("FrameLength = %d, %v, want 6, nil", n, err)
	}
	// A char-only opcode must not frame on the map server: each role frames
	// against its own table, so 0x09A1 (CH_CHARLIST_REQ) is unknown there.
	if _, err := DecoderFor(TableMap).FrameLength([]byte{0xA1, 0x09}); !errors.Is(err, ErrUnknownOpcode) {
		t.Fatalf("0x09A1 on the map table: err = %v, want ErrUnknownOpcode", err)
	}
	if n, err := DecoderFor(TableChar).FrameLength([]byte{0xA1, 0x09}); err != nil || n != 2 {
		t.Fatalf("0x09A1 on the char table: %d, %v, want 2, nil", n, err)
	}

	// CZ_GLOBAL_MESSAGE is variable-length at this PACKETVER (0x00F3) and is
	// inbound only, so the encoder must refuse it.
	const globalMessage = 0x00F3
	mapDec := DecoderFor(TableMap)
	if !mapDec.Known(globalMessage) {
		t.Fatal("0x00F3 must be a known variable-length map inbound opcode")
	}
	if _, ok := mapInboundLengths[globalMessage]; !ok || mapInboundLengths[globalMessage] != -1 {
		t.Fatal("0x00F3 must be variable-length (-1) in the map table")
	}
	if _, err := EncodeFrame(globalMessage, []byte("x")); !errors.Is(err, ErrUnknownOpcode) {
		t.Fatalf("EncodeFrame(0x00F3) err = %v, want ErrUnknownOpcode", err)
	}

	body := []byte("hello")
	hm := []byte{0xF3, 0x00, 0, 0}
	hm = append(hm, body...)
	binary.LittleEndian.PutUint16(hm[2:], uint16(len(hm)))
	f, rest, err := mapDec.ReadFrame(hm)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Opcode != globalMessage || string(f.Body) != string(body) || len(rest) != 0 {
		t.Fatalf("frame = %+v, rest = %v", f, rest)
	}
}

func TestReadFrameShort(t *testing.T) {
	frame := []byte{0xF3, 0x00, 9, 0x00, 'h', 'e', 'l', 'l', 'o'}
	mapDec := DecoderFor(TableMap)
	for _, n := range []int{1, 2, 3, len(frame) - 1} {
		if _, _, err := mapDec.ReadFrame(frame[:n]); !errors.Is(err, ErrShortFrame) {
			t.Fatalf("ReadFrame(%d bytes) err = %v, want ErrShortFrame", n, err)
		}
	}
}

func TestVariableLengthFrameRejectsBadLength(t *testing.T) {
	for _, declared := range []uint16{0, 1, 3, 40000} {
		buf := []byte{0xF3, 0x00, byte(declared), byte(declared >> 8)}
		if _, err := DecoderFor(TableMap).FrameLength(buf); !errors.Is(err, ErrBadLength) {
			t.Fatalf("declared %d: err = %v, want ErrBadLength", declared, err)
		}
	}
}

func TestUnknownOpcodeRejected(t *testing.T) {
	if _, err := DecoderFor(TableMap).FrameLength([]byte{0xFF, 0xFF, 0x00, 0x00}); !errors.Is(err, ErrUnknownOpcode) {
		t.Fatalf("err = %v, want ErrUnknownOpcode", err)
	}
	if DecoderFor(TableMap).Known(0xFFFF) {
		t.Fatal("0xFFFF must not be in the table")
	}
}

// TestCriticalOpcodesMatchTable guards the hand-written constants against the
// generated and hand-read tables, so neither can silently drift.
func TestCriticalOpcodesMatchTable(t *testing.T) {
	type row struct {
		name   string
		opcode uint16
		want   int
	}
	login := []row{
		{"CA_LOGIN", HeaderCALogin, 55},
		{"CA_LOGIN2", HeaderCALogin2, 47},
		{"CA_LOGIN3", HeaderCALogin3, 48},
		{"CA_LOGIN4", HeaderCALogin4, 60},
		{"CA_LOGIN_PCBANG", HeaderCALoginPCBang, 84},
		{"CA_LOGIN_CHANNEL", HeaderCALoginChannel, 85},
		{"CA_CONNECT_INFO_CHANGED", HeaderCAConnectInfoChanged, 26},
		{"CA_EXE_HASHCHECK", HeaderCAExeHashCheck, 18},
		{"CA_REQ_HASH", HeaderCAReqHash, 2},
	}
	char := []row{
		{"CH_SELECT_CHAR", HeaderCHSelectChar, 3},
		{"CH_MAKE_CHAR", HeaderCHMakeChar, 36},
		{"CH_DELETE_CHAR", HeaderCHDeleteChar, 56},
		{"CH_CHARLIST_REQ", HeaderCHCharListReq, 2},
		{"CH_REQ_IS_VALID_CHARNAME", HeaderCHReqIsValidName, 34},
		{"CH_REQ_CHANGE_CHARNAME", HeaderCHReqChangeName, 30},
		{"CH_REQ_CHANGE_CHARACTER_SLOT", HeaderCHReqChangeSlot, 8},
		{"CH_SELECT_ACCESSIBLE_MAPNAME", HeaderCHSelectAccessibleMap, 4},
		{"PING", HeaderPing, 6},
	}
	mapIn := []row{
		{"CZ_ENTER", HeaderCZEnter, 19},
		{"CZ_REQUEST_WALK", HeaderCZRequestWalk, 5},
		{"CZ_CHANGE_DIR", HeaderCZChangeDir, 5},
		{"CZ_ACTION_REQUEST", HeaderCZActionRequest, 7},
		{"CZ_TICK_SEND", HeaderCZTickSend, 6},
		{"CZ_LOAD_END_ACK", HeaderCZLoadEndAck, 2},
	}
	outbound := []row{
		{"AC_ACCEPT_LOGIN", HeaderACAcceptLogin, -1},
		{"AC_REFUSE_LOGIN", HeaderACRefuseLogin, 26},
		{"HC_ACCEPT_ENTER", HeaderHCAcceptEnter, -1},
		{"HC_REFUSE_ENTER", HeaderHCRefuseEnter, 3},
		{"HC_ACCEPT_MAKECHAR", HeaderHCAcceptMakeChar, 2 + CharacterInfoSize},
		{"HC_REFUSE_MAKECHAR", HeaderHCRefuseMakeChar, 3},
		{"HC_ACCEPT_DELETECHAR", HeaderHCAcceptDelete, 2},
		{"HC_REFUSE_DELETECHAR", HeaderHCRefuseDelete, 3},
		{"HC_NOTIFY_ZONESVR", HeaderHCNotifyZoneSvr, 156},
		{"ZC_ACCEPT_ENTER", HeaderZCAcceptEnter, 13},
		{"ZC_REFUSE_ENTER", HeaderZCRefuseEnter, 3},
		{"ZC_NOTIFY_MOVE", HeaderZCNotifyMove, 12},
		{"ZC_CHANGE_DIR", HeaderZCChangeDir, 9},
		{"ZC_NOTIFY_VANISH", HeaderZCNotifyVanish, 7},
		{"ZC_NPCACK_MAPMOVE", HeaderZCNpcAckMapMove, 22},
		{"SC_NOTIFY_BAN", HeaderSCNotifyBan, 3},
	}

	check := func(label string, table map[uint16]int, rows []row) {
		t.Helper()
		for _, c := range rows {
			got, ok := table[c.opcode]
			if !ok || got != c.want {
				t.Fatalf("%s %s 0x%04X: table = %d (present %v), want %d", label, c.name, c.opcode, got, ok, c.want)
			}
		}
	}
	check("login-in", loginInboundLengths, login)
	check("char-in", charInboundLengths, char)
	check("map-in", mapInboundLengths, mapIn)
	check("out", outgoingLengths, outbound)
}

func TestZeroKeysMakeObfuscationIdentity(t *testing.T) {
	// clif_obfuscation.hpp sets packet_keys(0,0,0) for PACKETVER > 20180307,
	// so the opcode xor is a no-op and the key update stays 0. Assert the
	// arithmetic: any nonzero key would break every frame.
	key1, key2 := uint32(0), uint32(0)
	cmd := uint16(0x1234)
	decoded := cmd ^ uint16(((key1*key2+key2)>>16)&0x7FFF)
	if decoded != cmd {
		t.Fatalf("decoded opcode = 0x%04X, want 0x%04X", decoded, cmd)
	}
	if next := (uint32(cmd) * key1) + key2; next != 0 {
		t.Fatalf("next key = %d, want 0", next)
	}
}
