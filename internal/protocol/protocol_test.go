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
	// clif_authok packs PosDir with WBUFPOS; a raw x/y byte pair would be a
	// silent teleport on a real client.
	if !bytes.Equal(b[6:9], []byte{37, 138, 4}) {
		t.Fatalf("posDir = %v, want {37 138 4} (x=150 y=160 dir=4)", b[6:9])
	}
	if x, y, dir := UnpackPosDir(b[6:9]); x != 150 || y != 160 || dir != 4 {
		t.Fatalf("UnpackPosDir = %d/%d/%d, want 150/160/4", x, y, dir)
	}
	if b[9] != 5 || b[10] != 5 {
		t.Fatalf("xSize/ySize = %d/%d, want 5/5", b[9], b[10])
	}
	if got := binary.LittleEndian.Uint16(b[11:]); got != 0 {
		t.Fatalf("font = %d", got)
	}
}

// The bit patterns below were produced by compiling WBUFPOS/WBUFPOS2 out of
// src/map/clif.cpp and running them on the same inputs.
func TestPackingMatchesClifMacros(t *testing.T) {
	cases := []struct {
		x, y uint16
		dir  uint8
		want [3]byte
	}{
		{100, 200, 7, [3]byte{25, 12, 135}},
		{53, 111, 0, [3]byte{13, 70, 240}},
		{300, 350, 15, [3]byte{75, 21, 239}},
	}
	for _, c := range cases {
		var got [3]byte
		PackPosDir(got[:], c.x, c.y, c.dir)
		if got != c.want {
			t.Fatalf("WBUFPOS(%d,%d,%d) = %v, want %v", c.x, c.y, c.dir, got, c.want)
		}
		x, y, dir := UnpackPosDir(got[:])
		if x != c.x || y != c.y || dir != c.dir {
			t.Fatalf("RBUFPOS(%v) = %d/%d/%d", got, x, y, dir)
		}
	}

	var move [6]byte
	PackMoveData(move[:], 100, 200, 107, 203, 8, 8)
	if want := [6]byte{25, 12, 129, 172, 203, 136}; move != want {
		t.Fatalf("WBUFPOS2 = %v, want %v", move, want)
	}
	x0, y0, x1, y1, sx0, sy0 := UnpackMoveData(move[:])
	if x0 != 100 || y0 != 200 || x1 != 107 || y1 != 203 || sx0 != 8 || sy0 != 8 {
		t.Fatalf("UnpackMoveData = %d,%d -> %d,%d steps %d,%d", x0, y0, x1, y1, sx0, sy0)
	}
}

func TestZCParChangeLayout(t *testing.T) {
	b, err := ZCParChange{Var: SPMaxHP, Value: -3}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 8 || binary.LittleEndian.Uint16(b) != HeaderZCParChange {
		t.Fatalf("header = %v", b)
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != 6 {
		t.Fatalf("varID = %d, want SP_MAXHP=6", got)
	}
	if got := int32(binary.LittleEndian.Uint32(b[4:])); got != -3 { //nolint:gosec // signed round-trip
		t.Fatalf("count = %d, want -3", got)
	}

	long, err := ZCLongParChange{Var: SPZeny, Value: 123456}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(long) != 8 || binary.LittleEndian.Uint16(long) != HeaderZCLongParChange {
		t.Fatalf("longpar header = %v", long)
	}
	if got := binary.LittleEndian.Uint16(long[2:]); got != 20 {
		t.Fatalf("varID = %d, want SP_ZENY=20", got)
	}
	if got := int32(binary.LittleEndian.Uint32(long[4:])); got != 123456 { //nolint:gosec // signed round-trip
		t.Fatalf("amount = %d", got)
	}
}

func TestZCLongLongParChangeLayout(t *testing.T) {
	b, err := ZCLongLongParChange{Var: SPBaseExp, Value: 1 << 40}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 12 {
		t.Fatalf("len = %d, want 12", len(b))
	}
	if got := binary.LittleEndian.Uint16(b); got != HeaderZCLongLongParChange {
		t.Fatalf("opcode = 0x%04X, want 0x0ACB", got)
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != 1 {
		t.Fatalf("varID = %d, want SP_BASEEXP=1", got)
	}
	if got := int64(binary.LittleEndian.Uint64(b[4:])); got != 1<<40 { //nolint:gosec // signed round-trip
		t.Fatalf("amount = %d, want 2^40 (a 32-bit field would truncate it)", got)
	}
	// The negative case must survive too: the client reads an int64.
	neg, err := ZCLongLongParChange{Var: SPJobExp, Value: -5}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if got := int64(binary.LittleEndian.Uint64(neg[4:])); got != -5 { //nolint:gosec // signed round-trip
		t.Fatalf("amount = %d, want -5", got)
	}
}

func TestZCNotifyTimeLayout(t *testing.T) {
	b, err := ZCNotifyTime{Time: 0x11223344}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 6 || binary.LittleEndian.Uint16(b) != HeaderZCNotifyTime {
		t.Fatalf("header = %v", b)
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 0x11223344 {
		t.Fatalf("time = %#x", got)
	}
}

func TestZCNotifyActLayout(t *testing.T) {
	b, err := ZCNotifyAct{SrcID: 2000001, Type: ActSitDown}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 34 {
		t.Fatalf("len = %d, want 34", len(b))
	}
	if got := binary.LittleEndian.Uint16(b); got != HeaderZCNotifyAct {
		t.Fatalf("opcode = 0x%04X", got)
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 2000001 {
		t.Fatalf("srcID = %d", got)
	}
	// Every field between srcID and type is zero for a sit/stand notification.
	if b[6] != 0 || b[10] != 0 || b[26] != 0 || b[27] != 0 || b[28] != 0 {
		t.Fatalf("sit/stand must leave target/tick/damage/div zero: %v", b[6:29])
	}
	if b[29] != 2 {
		t.Fatalf("type = %d, want DMG_SIT_DOWN=2", b[29])
	}
	if b[30] != 0 || b[33] != 0 {
		t.Fatalf("damage2 must stay zero: %v", b[30:34])
	}
}

// TestZCStandEntryLayout pins every offset of packet_idle_unit at PACKETVER
// 20250604. The offsets were read from the packed struct with offsetof.
func TestZCStandEntryLayout(t *testing.T) {
	p := ZCStandEntry{
		ID: 1, GID: 2, Speed: 3, BodyState: 4, HealthState: 5, EffectState: 6,
		Job: 7, Head: 8, Weapon: 9, Shield: 10, Accessory: 11, Accessory2: 12,
		Accessory3: 13, HeadPalette: 14, BodyPalette: 15, HeadDir: 16, Robe: 17,
		GuildID: 18, GEmblemVer: 19, Honor: 20, Virtue: 21, IsPKModeOn: 22, Sex: 1,
		X: 150, Y: 160, Dir: 3, XSize: 5, YSize: 5, State: 2, Level: 23, Font: 24,
		MaxHP: 25, HP: 26, IsBoss: 27, Body: 28, Name: "Hero",
	}
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != StandEntrySize {
		t.Fatalf("len = %d, want %d", len(b), StandEntrySize)
	}
	if got := binary.LittleEndian.Uint16(b); got != HeaderZCNotifyStandEntry {
		t.Fatalf("opcode = 0x%04X", got)
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != uint16(len(b)) {
		t.Fatalf("packetLength = %d, want %d", got, len(b))
	}
	body := b[4:]
	checks := []struct {
		name string
		off  int
		got  uint64
		want uint64
	}{
		{"objecttype", 0, uint64(body[0]), 0},
		{"AID", 1, uint64(binary.LittleEndian.Uint32(body[1:])), 1},
		{"GID", 5, uint64(binary.LittleEndian.Uint32(body[5:])), 2},
		{"speed", 9, uint64(binary.LittleEndian.Uint16(body[9:])), 3},
		{"bodyState", 11, uint64(binary.LittleEndian.Uint16(body[11:])), 4},
		{"healthState", 13, uint64(binary.LittleEndian.Uint16(body[13:])), 5},
		{"effectState", 15, uint64(binary.LittleEndian.Uint32(body[15:])), 6},
		{"job", 19, uint64(binary.LittleEndian.Uint16(body[19:])), 7},
		{"head", 21, uint64(binary.LittleEndian.Uint16(body[21:])), 8},
		{"weapon", 23, uint64(binary.LittleEndian.Uint32(body[23:])), 9},
		{"shield", 27, uint64(binary.LittleEndian.Uint32(body[27:])), 10},
		{"accessory", 31, uint64(binary.LittleEndian.Uint16(body[31:])), 11},
		{"accessory2", 33, uint64(binary.LittleEndian.Uint16(body[33:])), 12},
		{"accessory3", 35, uint64(binary.LittleEndian.Uint16(body[35:])), 13},
		{"headpalette", 37, uint64(binary.LittleEndian.Uint16(body[37:])), 14},
		{"bodypalette", 39, uint64(binary.LittleEndian.Uint16(body[39:])), 15},
		{"headDir", 41, uint64(binary.LittleEndian.Uint16(body[41:])), 16},
		{"robe", 43, uint64(binary.LittleEndian.Uint16(body[43:])), 17},
		{"GUID", 45, uint64(binary.LittleEndian.Uint32(body[45:])), 18},
		{"GEmblemVer", 49, uint64(binary.LittleEndian.Uint16(body[49:])), 19},
		{"honor", 51, uint64(binary.LittleEndian.Uint16(body[51:])), 20},
		{"virtue", 53, uint64(binary.LittleEndian.Uint32(body[53:])), 21},
		{"isPKModeON", 57, uint64(body[57]), 22},
		{"sex", 58, uint64(body[58]), 1},
		{"xSize", 62, uint64(body[62]), 5},
		{"ySize", 63, uint64(body[63]), 5},
		{"state", 64, uint64(body[64]), 2},
		{"clevel", 65, uint64(binary.LittleEndian.Uint16(body[65:])), 23},
		{"font", 67, uint64(binary.LittleEndian.Uint16(body[67:])), 24},
		{"maxHP", 69, uint64(binary.LittleEndian.Uint32(body[69:])), 25},
		{"HP", 73, uint64(binary.LittleEndian.Uint32(body[73:])), 26},
		{"isBoss", 77, uint64(body[77]), 27},
		{"body", 78, uint64(binary.LittleEndian.Uint16(body[78:])), 28},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Fatalf("%s at %d = %d, want %d", c.name, c.off, c.got, c.want)
		}
	}
	if x, y, dir := UnpackPosDir(body[59:62]); x != 150 || y != 160 || dir != 3 {
		t.Fatalf("PosDir = %d/%d/%d, want 150/160/3", x, y, dir)
	}
	if got := cString(body[80:104]); got != "Hero" {
		t.Fatalf("name = %q at offset 84 (80 after the opcode)", got)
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
		{"ZC_REFUSE_ENTER_0x006A", HeaderZCRefuseEnter, RefuseEnterSize},
		{"ZC_NOTIFY_MOVE", HeaderZCNotifyMove, 12},
		{"ZC_CHANGE_DIR", HeaderZCChangeDir, 9},
		{"ZC_NOTIFY_VANISH", HeaderZCNotifyVanish, 7},
		{"ZC_NPCACK_MAPMOVE", HeaderZCNpcAckMapMove, 22},
		{"SC_NOTIFY_BAN", HeaderSCNotifyBan, 3},
		{"ZC_NOTIFY_TIME", HeaderZCNotifyTime, 6},
		{"ZC_PAR_CHANGE", HeaderZCParChange, 8},
		{"ZC_LONGPAR_CHANGE", HeaderZCLongParChange, 8},
		{"ZC_LONGLONGPAR_CHANGE", HeaderZCLongLongParChange, 12},
		{"ZC_NOTIFY_ACT", HeaderZCNotifyAct, 34},
		{"ZC_NOTIFY_STANDENTRY11", HeaderZCNotifyStandEntry, -1},
		{"ZC_COUPLESTATUS", HeaderZCCoupleStatus, 14},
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

// TestZCMoveEntryLayout pins packet_unit_walking at PACKETVER 20250604. The
// offsets were measured with offsetof against the fork's packed struct
// (sizeof 114): objecttype@4 AID@5 GID@9 speed@13 bodyState@15 healthState@17
// effectState@19 job@23 head@25 weapon@27 shield@31 accessory@35
// moveStartTime@37 accessory2@41 accessory3@43 headpalette@45 bodypalette@47
// headDir@49 robe@51 GUID@53 GEmblemVer@57 honor@59 virtue@61 isPKModeON@65
// sex@66 MoveData@67 xSize@73 ySize@74 clevel@75 font@77 maxHP@79 HP@83
// isBoss@87 body@88 name@90.
//
//nolint:gocyclo // one assertion per wire field
func TestZCMoveEntryLayout(t *testing.T) {
	p := ZCMoveEntry{
		ObjectType: 5, ID: 1, GID: 2, Speed: 3, BodyState: 4, HealthState: 5,
		EffectState: 6, Job: 7, Head: 8, Weapon: 9, Shield: 10, Accessory: 11,
		MoveStartTime: 12, Accessory2: 13, Accessory3: 14, HeadPalette: 15,
		BodyPalette: 16, HeadDir: 17, Robe: 18, GuildID: 19, GEmblemVer: 20,
		Honor: 21, Virtue: 22, IsPKModeOn: 23, Sex: 24,
		FromX: 150, FromY: 160, ToX: 151, ToY: 160,
		XSize: 0, YSize: 0, Level: 25, Font: 26, MaxHP: -1, HP: -1,
		IsBoss: 1, Body: 27, Name: "Poring",
	}
	b, err := p.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != MoveEntrySize {
		t.Fatalf("len = %d, want %d", len(b), MoveEntrySize)
	}
	if got := binary.LittleEndian.Uint16(b); got != HeaderZCNotifyMoveEntry {
		t.Fatalf("opcode = 0x%04X", got)
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != uint16(len(b)) {
		t.Fatalf("packetLength = %d, want %d", got, len(b))
	}
	body := b[4:]
	checks := []struct {
		name string
		got  uint64
		want uint64
	}{
		{"objecttype", uint64(body[0]), 5},
		{"AID", uint64(binary.LittleEndian.Uint32(body[1:])), 1},
		{"GID", uint64(binary.LittleEndian.Uint32(body[5:])), 2},
		{"speed", uint64(binary.LittleEndian.Uint16(body[9:])), 3},
		{"bodyState", uint64(binary.LittleEndian.Uint16(body[11:])), 4},
		{"healthState", uint64(binary.LittleEndian.Uint16(body[13:])), 5},
		{"effectState", uint64(binary.LittleEndian.Uint32(body[15:])), 6},
		{"job", uint64(binary.LittleEndian.Uint16(body[19:])), 7},
		{"head", uint64(binary.LittleEndian.Uint16(body[21:])), 8},
		{"weapon", uint64(binary.LittleEndian.Uint32(body[23:])), 9},
		{"shield", uint64(binary.LittleEndian.Uint32(body[27:])), 10},
		{"accessory", uint64(binary.LittleEndian.Uint16(body[31:])), 11},
		{"moveStartTime", uint64(binary.LittleEndian.Uint32(body[33:])), 12},
		{"accessory2", uint64(binary.LittleEndian.Uint16(body[37:])), 13},
		{"accessory3", uint64(binary.LittleEndian.Uint16(body[39:])), 14},
		{"headpalette", uint64(binary.LittleEndian.Uint16(body[41:])), 15},
		{"bodypalette", uint64(binary.LittleEndian.Uint16(body[43:])), 16},
		{"headDir", uint64(binary.LittleEndian.Uint16(body[45:])), 17},
		{"robe", uint64(binary.LittleEndian.Uint16(body[47:])), 18},
		{"GUID", uint64(binary.LittleEndian.Uint32(body[49:])), 19},
		{"GEmblemVer", uint64(binary.LittleEndian.Uint16(body[53:])), 20},
		{"honor", uint64(binary.LittleEndian.Uint16(body[55:])), 21},
		{"virtue", uint64(binary.LittleEndian.Uint32(body[57:])), 22},
		{"isPKModeON", uint64(body[61]), 23},
		{"sex", uint64(body[62]), 24},
		{"xSize", uint64(body[69]), 0},
		{"ySize", uint64(body[70]), 0},
		{"clevel", uint64(binary.LittleEndian.Uint16(body[71:])), 25},
		{"font", uint64(binary.LittleEndian.Uint16(body[73:])), 26},
		{"isBoss", uint64(body[83]), 1},
		{"body", uint64(binary.LittleEndian.Uint16(body[84:])), 27},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Fatalf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
	if got := int32(binary.LittleEndian.Uint32(body[75:])); got != -1 { //nolint:gosec // signed round-trip
		t.Fatalf("maxHP = %d, want -1", got)
	}
	if got := int32(binary.LittleEndian.Uint32(body[79:])); got != -1 { //nolint:gosec // signed round-trip
		t.Fatalf("HP = %d, want -1", got)
	}
	x0, y0, x1, y1, sx, sy := UnpackMoveData(body[63:69])
	if x0 != 150 || y0 != 160 || x1 != 151 || y1 != 160 || sx != 8 || sy != 8 {
		t.Fatalf("MoveData = %d,%d -> %d,%d (%d/%d)", x0, y0, x1, y1, sx, sy)
	}
	if got := cString(body[86:110]); got != "Poring" {
		t.Fatalf("name = %q", got)
	}
}

// TestZCItemEntryLayout pins PACKET_ZC_ITEM_ENTRY (sizeof 19).
func TestZCItemEntryLayout(t *testing.T) {
	b, err := ZCItemEntry{
		AID: 7, ItemID: 909, Identify: 1, X: 150, Y: 160, Amount: 2, SubX: 8, SubY: 8,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 19 || binary.LittleEndian.Uint16(b) != HeaderZCItemEntry {
		t.Fatalf("len = %d, opcode = 0x%04X", len(b), binary.LittleEndian.Uint16(b))
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 7 {
		t.Fatalf("AID = %d", got)
	}
	if got := binary.LittleEndian.Uint32(b[6:]); got != 909 {
		t.Fatalf("itemId = %d", got)
	}
	if b[10] != 1 {
		t.Fatalf("identify = %d", b[10])
	}
	if got := binary.LittleEndian.Uint16(b[11:]); got != 150 {
		t.Fatalf("x = %d", got)
	}
	if got := binary.LittleEndian.Uint16(b[13:]); got != 160 {
		t.Fatalf("y = %d", got)
	}
	if got := binary.LittleEndian.Uint16(b[15:]); got != 2 {
		t.Fatalf("amount = %d", got)
	}
	if b[17] != 8 || b[18] != 8 {
		t.Fatalf("sub = %d/%d", b[17], b[18])
	}
}

// TestZCItemFallEntryLayout pins packet_dropflooritem (sizeof 24).
func TestZCItemFallEntryLayout(t *testing.T) {
	b, err := ZCItemFallEntry{
		AID: 7, ItemID: 909, ItemType: 3, Identify: 1, X: 150, Y: 160,
		SubX: 8, SubY: 8, Amount: 2,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 24 || binary.LittleEndian.Uint16(b) != HeaderZCItemFallEntry {
		t.Fatalf("len = %d, opcode = 0x%04X", len(b), binary.LittleEndian.Uint16(b))
	}
	if got := binary.LittleEndian.Uint32(b[2:]); got != 7 {
		t.Fatalf("ITAID = %d", got)
	}
	if got := binary.LittleEndian.Uint32(b[6:]); got != 909 {
		t.Fatalf("ITID = %d", got)
	}
	if got := binary.LittleEndian.Uint16(b[10:]); got != 3 {
		t.Fatalf("type = %d", got)
	}
	if b[12] != 1 {
		t.Fatalf("IsIdentified = %d", b[12])
	}
	if got := binary.LittleEndian.Uint16(b[13:]); got != 150 {
		t.Fatalf("xPos = %d", got)
	}
	if got := binary.LittleEndian.Uint16(b[15:]); got != 160 {
		t.Fatalf("yPos = %d", got)
	}
	if b[17] != 8 || b[18] != 8 {
		t.Fatalf("sub = %d/%d", b[17], b[18])
	}
	if got := binary.LittleEndian.Uint16(b[19:]); got != 2 {
		t.Fatalf("count = %d", got)
	}
}

// TestZCItemPickupAckLayout pins PACKET_ZC_ITEM_PICKUP_ACK (sizeof 70).
func TestZCItemPickupAckLayout(t *testing.T) {
	b, err := ZCItemPickupAck{
		Index: 3, Amount: 2, ItemID: 909, Identified: 1, Type: 3, Result: 0,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(b) != 70 || binary.LittleEndian.Uint16(b) != HeaderZCItemPickupAck {
		t.Fatalf("len = %d, opcode = 0x%04X", len(b), binary.LittleEndian.Uint16(b))
	}
	if got := binary.LittleEndian.Uint16(b[2:]); got != 3 {
		t.Fatalf("index = %d", got)
	}
	if got := binary.LittleEndian.Uint16(b[4:]); got != 2 {
		t.Fatalf("count = %d", got)
	}
	if got := binary.LittleEndian.Uint32(b[6:]); got != 909 {
		t.Fatalf("nameid = %d", got)
	}
	if b[10] != 1 {
		t.Fatalf("IsIdentified = %d", b[10])
	}
	if b[32] != 3 {
		t.Fatalf("type = %d", b[32])
	}
	if b[33] != 0 {
		t.Fatalf("result = %d, want 0 (success)", b[33])
	}
}

// TestCZItemPickupDecode checks the inbound 0x0933 shape.
func TestCZItemPickupDecode(t *testing.T) {
	body := []byte{7, 0, 0, 0}
	p, err := DecodeCZItemPickup(body)
	if err != nil {
		t.Fatalf("DecodeCZItemPickup: %v", err)
	}
	if p.ID != 7 {
		t.Fatalf("id = %d, want 7", p.ID)
	}
	if _, err := DecodeCZItemPickup([]byte{1, 2}); err == nil {
		t.Fatal("want an error for a 2-byte body")
	}
}

// TestM5OpcodesAtThisPacketver pins the four opcodes M5 added against the
// fork's own registration, so a generated-table refresh cannot silently move
// them: 0x0933 is the inbound CZ_ITEM_PICKUP at PACKETVER 20250604
// (clif_packetdb.hpp:1631, the last clif_parse_TakeItem registration), and the
// three outbound ones are the item and walk entries.
func TestM5OpcodesAtThisPacketver(t *testing.T) {
	if got := mapInboundLengths[HeaderCZItemPickup]; got != 6 {
		t.Fatalf("CZ_ITEM_PICKUP (0x%04X) length = %d, want 6", HeaderCZItemPickup, got)
	}
	for _, c := range []struct {
		op   uint16
		want int
		why  string
	}{
		{HeaderZCNotifyMoveEntry, -1, "ZC_NOTIFY_MOVEENTRY11, variable length (clif_packetdb.hpp:1735)"},
		{HeaderZCItemFallEntry, 24, "dropflooritemType, sizeof 24 (packets_struct.hpp:130)"},
		{HeaderZCItemEntry, 19, "ZC_ITEM_ENTRY, sizeof 19 (packets_struct.hpp:2349)"},
		{HeaderZCItemPickupAck, 70, "ZC_ITEM_PICKUP_ACK, sizeof 70 (packets_struct.hpp:583)"},
	} {
		if got := outgoingLengths[c.op]; got != c.want {
			t.Fatalf("0x%04X (%s) length = %d, want %d", c.op, c.why, got, c.want)
		}
	}
}

// TestZCNotifyActDamageLayout pins the damage form of PACKET_ZC_NOTIFY_ACT
// (0x08C8, src/map/packets.hpp:1413, sizeof 34): srcID@2 targetID@6
// serverTick@10 srcSpeed@14 dmgSpeed@18 damage@22 isSPDamage@26 div@27 type@29
// damage2@30. The sit/stand and pickup forms leave every field zero but SrcID
// and Type, so the damage form is the one that proves the whole struct.
func TestZCNotifyActDamageLayout(t *testing.T) {
	pkt, err := ZCNotifyAct{
		SrcID: 0x01020304, TargetID: 0x05060708,
		ServerTick: 1234, SrcSpeed: 482, DmgSpeed: 480,
		Damage: 37, IsSPDamage: 0, Div: 1, Type: ActCritical, Damage2: 0,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(pkt) != 34 {
		t.Fatalf("len = %d, want sizeof 34", len(pkt))
	}
	fields := []struct {
		off  int
		got  uint32
		want uint32
	}{
		{2, binary.LittleEndian.Uint32(pkt[2:]), 0x01020304},
		{6, binary.LittleEndian.Uint32(pkt[6:]), 0x05060708},
		{10, binary.LittleEndian.Uint32(pkt[10:]), 1234},
		{14, binary.LittleEndian.Uint32(pkt[14:]), 482},
		{18, binary.LittleEndian.Uint32(pkt[18:]), 480},
		{22, binary.LittleEndian.Uint32(pkt[22:]), 37},
		{30, binary.LittleEndian.Uint32(pkt[30:]), 0},
	}
	for _, f := range fields {
		if f.got != f.want {
			t.Errorf("offset %d = %d, want %d", f.off, f.got, f.want)
		}
	}
	if pkt[26] != 0 {
		t.Errorf("isSPDamage@26 = %d, want 0", pkt[26])
	}
	if got := binary.LittleEndian.Uint16(pkt[27:]); got != 1 {
		t.Errorf("div@27 = %d, want 1", got)
	}
	if pkt[29] != ActCritical {
		t.Errorf("type@29 = %d, want ActCritical %d", pkt[29], ActCritical)
	}
	// The damage-type enum values the map role sends (src/map/clif.hpp:691).
	for _, c := range []struct {
		name string
		got  uint8
		want uint8
	}{
		{"DMG_NORMAL", ActDamage, 0},
		{"DMG_PICKUP_ITEM", ActPickupItem, 1},
		{"DMG_SIT_DOWN", ActSitDown, 2},
		{"DMG_STAND_UP", ActStandUp, 3},
		{"DMG_CRITICAL", ActCritical, 10},
	} {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

// TestZCNpcAckMapMoveLayout pins PACKET_ZC_NPCACK_MAPMOVE (0x0091,
// src/map/packets.hpp:696, sizeof 22): mapName[16]@2 x@18 y@20, with the .gat
// extension the fork's mapindex_getmapname_ext adds.
func TestZCNpcAckMapMoveLayout(t *testing.T) {
	pkt, err := ZCNpcAckMapMove{MapName: "prontera.gat", X: 156, Y: 191}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(pkt) != 22 {
		t.Fatalf("len = %d, want 22", len(pkt))
	}
	if got := binary.LittleEndian.Uint16(pkt); got != HeaderZCNpcAckMapMove {
		t.Fatalf("opcode = 0x%04X, want 0x0091", got)
	}
	if got := string(bytes.TrimRight(pkt[2:18], "\x00")); got != "prontera.gat" {
		t.Fatalf("mapName = %q, want prontera.gat", got)
	}
	if got := binary.LittleEndian.Uint16(pkt[18:]); got != 156 {
		t.Fatalf("x = %d, want 156", got)
	}
	if got := binary.LittleEndian.Uint16(pkt[20:]); got != 191 {
		t.Fatalf("y = %d, want 191", got)
	}
	// A name longer than the field is truncated, never overflowed.
	long, err := ZCNpcAckMapMove{MapName: "abcdefghijklmnopqrstuvwxyz"}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if got := len(string(bytes.TrimRight(long[2:18], "\x00"))); got != 15 {
		t.Fatalf("truncated name length = %d, want 15 (16-byte field, NUL kept)", got)
	}
}

// TestZCNpcAckServerMoveLayout pins PACKET_ZC_NPCACK_SERVERMOVE at PACKETVER
// 20250604 (0x0AC7, 156 bytes, src/map/packets.hpp:706-715) against a concrete
// byte sequence.
//
// The two address fields are deliberately asymmetric in the fork's sender
// (clif_changemapserver, src/map/clif.cpp:2170-2189):
//
//	packet.ip   = htonl(ip);
//	packet.port = ntows(htons(port)); // [!] LE byte order here [!]
//
// ip arrives host-order with the first octet in the high byte
// (MAKEIP(127,0,0,1) == 0x7F000001, src/common/socket.hpp:186) and htonl puts
// it on the wire big-endian: 7F 00 00 01.
//
// port = 5122 = 0x1402. ntows is a plain byte swap
// (src/common/socket.cpp:1684-1687), and on a little-endian host so is htons,
// so the two swaps cancel and the host value 0x1402 is what sits in the packed
// uint16 — whose little-endian pair is 02 14. On a big-endian host htons is the
// identity and ntows swaps once, giving 0x1402 in memory and therefore 14 02 on
// the wire; that is the only host where the bytes differ, and the client expects
// 02 14 (it is the same field shape HC_NOTIFY_ZONESVR uses,
// src/char/char_clif.cpp:910). This test pins the wire form, computed for the
// little-endian hosts this tree runs on.
//
//nolint:gocyclo // one assertion per wire field
func TestZCNpcAckServerMoveLayout(t *testing.T) {
	pkt, err := ZCNpcAckServerMove{
		MapName: "prontera.gat", X: 156, Y: 191,
		IP: [4]byte{127, 0, 0, 1}, Port: 5122,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(pkt) != 156 {
		t.Fatalf("len = %d, want 156", len(pkt))
	}
	if got := binary.LittleEndian.Uint16(pkt); got != HeaderZCNpcAckServerMove {
		t.Fatalf("opcode = 0x%04X, want 0x0AC7", got)
	}
	// The map name is NUL-padded to the 16-byte field at 2..18.
	want := make([]byte, 16)
	copy(want, "prontera.gat")
	if !bytes.Equal(pkt[2:18], want) {
		t.Fatalf("mapName field = %q, want %q NUL-padded", pkt[2:18], want)
	}
	if pkt[18] != 156 || pkt[19] != 0 {
		t.Fatalf("x bytes = % X, want 9C 00 (156 little-endian)", pkt[18:20])
	}
	if pkt[20] != 191 || pkt[21] != 0 {
		t.Fatalf("y bytes = % X, want BF 00 (191 little-endian)", pkt[20:22])
	}
	// network order, per htonl(MakeIP(127,0,0,1)).
	if !bytes.Equal(pkt[22:26], []byte{127, 0, 0, 1}) {
		t.Fatalf("ip bytes = % X, want 7F 00 00 01 (htonl of 0x7F000001)", pkt[22:26])
	}
	// little-endian, per ntows(htons(5122)) on a little-endian host.
	if !bytes.Equal(pkt[26:28], []byte{0x02, 0x14}) {
		t.Fatalf("port bytes = % X, want 02 14 (5122 = 0x1402, little-endian)", pkt[26:28])
	}
	// The domain is empty at this PACKETVER: safestrncpy(packet.domain, "", …).
	if !bytes.Equal(pkt[28:156], make([]byte, 128)) {
		t.Fatalf("domain field is not 128 NUL bytes: % X", pkt[28:156])
	}
	if got := outgoingLengths[HeaderZCNpcAckServerMove]; got != 156 {
		t.Fatalf("outgoing length = %d, want 156", got)
	}
}

// TestZCNpcAckServerMovePortOrderIsNotBigEndian is the M6 defect class: a port
// written big-endian would land as 14 02 and the client would dial 0x0214.
func TestZCNpcAckServerMovePortOrderIsNotBigEndian(t *testing.T) {
	pkt, err := ZCNpcAckServerMove{MapName: "prontera.gat", Port: 5121}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !bytes.Equal(pkt[26:28], []byte{0x01, 0x14}) {
		t.Fatalf("port 5121 bytes = % X, want 01 14 (0x1401 little-endian)", pkt[26:28])
	}
}

// TestCZRestartDecodes pins CZ_RESTART (0x00B2, 3 bytes: opcode + type,
// clif_packetdb.hpp:61 and clif.cpp:11859).
func TestCZRestartDecodes(t *testing.T) {
	rs, err := DecodeCZRestart([]byte{0})
	if err != nil || rs.Type != 0 {
		t.Fatalf("DecodeCZRestart(0) = %+v, %v; want type 0", rs, err)
	}
	if _, err := DecodeCZRestart([]byte{0, 0}); err == nil {
		t.Fatal("DecodeCZRestart accepted a 2-byte body")
	}
	if got := mapInboundLengths[HeaderCZRestart]; got != 3 {
		t.Fatalf("CZ_RESTART length = %d, want 3", got)
	}
}

// TestM7OpcodesAgainstTheFork pins the M7 opcodes and their sizes against the
// fork's own registration: CZ_USE_ITEM 0x0439 (clif_packetdb.hpp:1151, 8
// bytes), CZ_REQ_WEAR_EQUIP 0x0998 (packets.hpp:1503, 8), CZ_REQ_TAKEOFF_EQUIP
// 0x00AB (clif_packetdb.hpp:59, 4) and the three acks + ZC_STATUS, whose
// sizes were read with sizeof from the packed structs.
func TestM7OpcodesAgainstTheFork(t *testing.T) {
	inbound := []struct {
		op   uint16
		want int
		why  string
	}{
		{HeaderCZUseItem, 8, "CZ_USE_ITEM, clif_packetdb.hpp:1151"},
		{HeaderCZReqWearEquip, 8, "CZ_REQ_WEAR_EQUIP_V5, packets.hpp:1503"},
		{HeaderCZReqTakeoffEquip, 4, "CZ_REQ_TAKEOFF_EQUIP, clif_packetdb.hpp:59"},
	}
	for _, c := range inbound {
		if got := mapInboundLengths[c.op]; got != c.want {
			t.Fatalf("%s: 0x%04X length = %d, want %d", c.why, c.op, got, c.want)
		}
	}
	outbound := []struct {
		op   uint16
		want int
		why  string
	}{
		{HeaderZCUseItemAck, 15, "ZC_USE_ITEM_ACK2, packets_struct.hpp:2577"},
		{HeaderZCReqWearEquipAck, 11, "ZC_REQ_WEAR_EQUIP_ACK, packets_struct.hpp:1269"},
		{HeaderZCReqTakeoffEquipAck, 9, "ZC_REQ_TAKEOFF_EQUIP_ACK, packets.hpp:1007"},
		{HeaderZCStatus, StatusSize, "ZC_STATUS, packets.hpp:909"},
	}
	for _, c := range outbound {
		if got := outgoingLengths[c.op]; got != c.want {
			t.Fatalf("%s: 0x%04X length = %d, want %d", c.why, c.op, got, c.want)
		}
	}
}

// TestZCStatusLayout pins the 44-byte ZC_STATUS field by field: point@2, the
// six (value, need) byte pairs at 4, the fourteen int16 from 16, ASPD at 40.
func TestZCStatusLayout(t *testing.T) {
	pkt, err := ZCStatus{
		Point:  7,
		Stats:  [6]uint8{9, 8, 7, 6, 5, 4},
		Need:   [6]uint8{1, 2, 3, 4, 5, 6},
		Attack: 11, Refining: 12, MaxMatk: 13, MinMatk: 14,
		ItemDef: 15, PlusDef: 16, MDef: 17, PlusMDef: 18,
		Hit: 19, Flee: 20, PlusFlee: 21, Crit: 22, ASPD: 482, PlusASPD: 0,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(pkt) != StatusSize {
		t.Fatalf("len = %d, want %d", len(pkt), StatusSize)
	}
	if got := binary.LittleEndian.Uint16(pkt[0:]); got != HeaderZCStatus {
		t.Fatalf("opcode = 0x%04X", got)
	}
	if got := binary.LittleEndian.Uint16(pkt[2:]); got != 7 {
		t.Fatalf("point = %d, want 7", got)
	}
	for i := range 6 {
		if got := pkt[4+2*i]; got != uint8(9-i) {
			t.Errorf("stat %d = %d, want %d", i, got, 9-i)
		}
		if got := pkt[5+2*i]; got != uint8(i+1) {
			t.Errorf("need %d = %d, want %d", i, got, i+1)
		}
	}
	for i, want := range []int16{11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 482, 0} {
		off := 16 + 2*i
		if got := int16(binary.LittleEndian.Uint16(pkt[off:])); got != want { //nolint:gosec // round-trip
			t.Errorf("derived[%d] at %d = %d, want %d", i, off, got, want)
		}
	}
}

// TestM7AckLayouts pins the three acks: the use-item ack writes the client
// index at 2, the item and AID as uint32 and the amount before the result; the
// equip ack writes a uint32 wear location at 4; the unequip ack's flag is 0 on
// success because clif_unequipitemack inverts it (clif.cpp:4343).
//
//nolint:gocyclo // one assertion per wire field
func TestM7AckLayouts(t *testing.T) {
	use, err := ZCUseItemAck{Index: 3, ItemID: 501, AID: 2000000, Amount: 9, Result: 1}.Encode()
	if err != nil {
		t.Fatalf("ZCUseItemAck: %v", err)
	}
	if len(use) != 15 {
		t.Fatalf("ZC_USE_ITEM_ACK = %d bytes, want 15", len(use))
	}
	if got := binary.LittleEndian.Uint16(use[2:]); got != 3 {
		t.Errorf("use index = %d, want 3", got)
	}
	if got := binary.LittleEndian.Uint32(use[4:]); got != 501 {
		t.Errorf("use itemId = %d, want 501", got)
	}
	if got := binary.LittleEndian.Uint32(use[8:]); got != 2000000 {
		t.Errorf("use AID = %d, want 2000000", got)
	}
	if got := binary.LittleEndian.Uint16(use[12:]); got != 9 {
		t.Errorf("use amount = %d, want 9", got)
	}
	if use[14] != 1 {
		t.Errorf("use result = %d, want 1", use[14])
	}

	wear, err := ZCReqWearEquipAck{Index: 4, Location: 0x10, Sprite: 0, Result: EquipAckOK}.Encode()
	if err != nil {
		t.Fatalf("ZCReqWearEquipAck: %v", err)
	}
	if len(wear) != 11 {
		t.Fatalf("ZC_REQ_WEAR_EQUIP_ACK = %d bytes, want 11", len(wear))
	}
	if got := binary.LittleEndian.Uint16(wear[2:]); got != 4 {
		t.Errorf("equip index = %d, want 4", got)
	}
	if got := binary.LittleEndian.Uint32(wear[4:]); got != 0x10 {
		t.Errorf("equip wearLocation = 0x%X, want 0x10 (uint32 at offset 4)", got)
	}
	if wear[10] != EquipAckOK {
		t.Errorf("equip result = %d, want %d", wear[10], EquipAckOK)
	}

	takeoff, err := ZCReqTakeoffEquipAck{Index: 4, Location: 0x10}.Encode()
	if err != nil {
		t.Fatalf("ZCReqTakeoffEquipAck: %v", err)
	}
	if len(takeoff) != 9 {
		t.Fatalf("ZC_REQ_TAKEOFF_EQUIP_ACK = %d bytes, want 9", len(takeoff))
	}
	if takeoff[8] != 0 {
		t.Errorf("unequip flag = %d, want 0 for success (inverted at clif.cpp:4343)", takeoff[8])
	}
	failed, err := ZCReqTakeoffEquipAck{Index: 4, Failed: true}.Encode()
	if err != nil {
		t.Fatalf("ZCReqTakeoffEquipAck: %v", err)
	}
	if failed[8] != 1 {
		t.Errorf("refused unequip flag = %d, want 1", failed[8])
	}
}

// TestM7InboundDecoders round-trips the three client packets.
func TestM7InboundDecoders(t *testing.T) {
	use := make([]byte, 6)
	binary.LittleEndian.PutUint16(use, 5)
	binary.LittleEndian.PutUint32(use[2:], 2000000)
	got, err := DecodeCZUseItem(use)
	if err != nil || got.Index != 5 {
		t.Fatalf("DecodeCZUseItem = %+v (err %v), want index 5", got, err)
	}
	if _, err := DecodeCZUseItem(use[:4]); err == nil {
		t.Fatal("want an error for a 4-byte CZ_USE_ITEM body")
	}

	wear := make([]byte, 6)
	binary.LittleEndian.PutUint16(wear, 4)
	binary.LittleEndian.PutUint32(wear[2:], 0x10)
	gotWear, err := DecodeCZReqWearEquip(wear)
	if err != nil || gotWear.Index != 4 || gotWear.Position != 0x10 {
		t.Fatalf("DecodeCZReqWearEquip = %+v (err %v), want index 4 position 0x10", gotWear, err)
	}

	takeoff := make([]byte, 2)
	binary.LittleEndian.PutUint16(takeoff, 4)
	gotOff, err := DecodeCZReqTakeoffEquip(takeoff)
	if err != nil || gotOff.Index != 4 {
		t.Fatalf("DecodeCZReqTakeoffEquip = %+v (err %v), want index 4", gotOff, err)
	}
}

// TestDecodeRawLoginVariants pins the three logclif_parse_reqauth_raw shapes:
// CA_LOGIN, CA_LOGIN_PCBANG (ip[16] and mac[13] appended) and CA_LOGIN_CHANNEL
// (is_gravity appended too). The shared head is identical; a wrong body size
// is an error.
//
//nolint:gocyclo // one assertion per field and per variant
func TestDecodeRawLoginVariants(t *testing.T) {
	base := make([]byte, 53)
	binary.LittleEndian.PutUint32(base, 20250604)
	copy(base[4:], "hero")
	copy(base[4+NameLength:], "secret")
	base[52] = 7

	login, err := DecodeCALogin(base)
	if err != nil || login.Username != "hero" || login.Password != "secret" || login.ClientType != 7 {
		t.Fatalf("DecodeCALogin = %+v, %v", login, err)
	}

	pcb := make([]byte, 82)
	copy(pcb, base)
	copy(pcb[53:], "10.1.2.3")
	copy(pcb[69:], "aa:bb:cc:dd") // 11 bytes, inside the 13-byte field
	got, err := DecodeCALoginPCBang(pcb)
	if err != nil {
		t.Fatalf("DecodeCALoginPCBang: %v", err)
	}
	if got.Username != "hero" || got.Password != "secret" || got.ClientType != 7 ||
		got.IP != "10.1.2.3" || got.MAC != "aa:bb:cc:dd" {
		t.Fatalf("DecodeCALoginPCBang = %+v", got)
	}

	ch := make([]byte, 83)
	copy(ch, pcb)
	ch[82] = 1
	gotCh, err := DecodeCALoginChannel(ch)
	if err != nil {
		t.Fatalf("DecodeCALoginChannel: %v", err)
	}
	if gotCh.Username != "hero" || gotCh.Password != "secret" || gotCh.IsGravity != 1 {
		t.Fatalf("DecodeCALoginChannel = %+v", gotCh)
	}

	if _, err := DecodeCALoginPCBang(base); err == nil {
		t.Fatal("DecodeCALoginPCBang accepted a CA_LOGIN-sized body")
	}
	if _, err := DecodeCALoginChannel(pcb); err == nil {
		t.Fatal("DecodeCALoginChannel accepted a PCBANG-sized body")
	}
}
