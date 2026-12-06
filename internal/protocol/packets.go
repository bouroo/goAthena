package protocol

import (
	"encoding/binary"
	"errors"
)

// This file holds the PACKETVER 20250604 wire layouts used by the v1 flows.
// Field offsets were read from the packed rAthena structs (offsetof/sizeof):
//
//   CA_LOGIN              55   version@2 userid@6 passwd@30 clienttype@54
//   AC_ACCEPT_LOGIN       64   login_id1@4 AID@8 login_id2@12 last_ip@16
//                              last_login@20 sex@46 token@47 servers@64
//   AC_ACCEPT_LOGIN_sub  160   ip@0 port@4 name@6 users@26 type@28 new@30
//   CH_SELECT_CHAR         3   slot@2
//   CH_MAKE_CHAR          36   name@2 slot@26 hair_color@27 hair_style@29
//                              job@31 sex@35
//   CH_DELETE_CHAR        56   CID@2 key@6
//   HC_ACCEPT_ENTER       27   total@4 premium_start@5 premium_end@6
//                              extension@7 characters@27
//   CHARACTER_INFO       175
//   HC_NOTIFY_ZONESVR    156   CID@2 mapname@6 ip@22 port@26 domain@28
//   ZC_ACCEPT_ENTER       13   startTime@2 posDir@6 xSize@9 ySize@10 font@11
//   ZC_NOTIFY_PLAYERMOVE  12   moveStartTime@2 moveData@6

// Little-endian throughout: rAthena reads and writes through host-endian
// casts (RFIFOL/WFIFOL), and every supported build is little-endian. Two
// fields are exceptions and are called out where they are written:
//   - char/map server IP is stored network-order (htonl) inside a uint32,
//   - port is re-swapped by ntows so it lands little-endian.

// CALogin is the 55-byte login request. Passwords travel plaintext on this
// packet; CA_LOGIN2 (0x01DD) carries a 16-byte MD5 digest instead.
type CALogin struct {
	Version    uint32
	Username   string // NAME_LENGTH field
	Password   string // NAME_LENGTH field
	ClientType uint8
}

// DecodeCALogin parses a CA_LOGIN body.
func DecodeCALogin(body []byte) (CALogin, error) {
	if len(body) != 53 {
		return CALogin{}, errors.New("protocol: CA_LOGIN body must be 53 bytes")
	}
	return CALogin{
		Version:    binary.LittleEndian.Uint32(body[0:]),
		Username:   cString(body[4 : 4+NameLength]),
		Password:   cString(body[4+NameLength : 4+2*NameLength]),
		ClientType: body[52],
	}, nil
}

// CALogin2 is the 47-byte MD5 login request.
type CALogin2 struct {
	Version     uint32
	Username    string
	PasswordMD5 [16]byte
	ClientType  uint8
}

// DecodeCALogin2 parses a CA_LOGIN2 body.
func DecodeCALogin2(body []byte) (CALogin2, error) {
	const size = 45
	if len(body) != size {
		return CALogin2{}, errors.New("protocol: CA_LOGIN2 body must be 45 bytes")
	}
	var p CALogin2
	p.Version = binary.LittleEndian.Uint32(body[0:])
	p.Username = cString(body[4 : 4+NameLength])
	copy(p.PasswordMD5[:], body[4+NameLength:4+NameLength+16])
	p.ClientType = body[44]
	return p, nil
}

// CALogin3 is the 48-byte login request with a client-info byte.
type CALogin3 struct {
	Version     uint32
	Username    string
	PasswordMD5 [16]byte
	ClientType  uint8
}

// DecodeCALogin3 parses the 46-byte body.
func DecodeCALogin3(body []byte) (CALogin3, error) {
	const size = 46
	if len(body) != size {
		return CALogin3{}, errors.New("protocol: CA_LOGIN3 body must be 46 bytes")
	}
	var p CALogin3
	p.Version = binary.LittleEndian.Uint32(body[0:])
	p.Username = cString(body[4 : 4+NameLength])
	copy(p.PasswordMD5[:], body[4+NameLength:4+NameLength+16])
	p.ClientType = body[44]
	return p, nil
}

// CALogin4 is the 60-byte login request with a MAC address field.
type CALogin4 struct {
	Version     uint32
	Username    string
	PasswordMD5 [16]byte
	ClientType  uint8
}

// DecodeCALogin4 parses the 58-byte body.
func DecodeCALogin4(body []byte) (CALogin4, error) {
	const size = 58
	if len(body) != size {
		return CALogin4{}, errors.New("protocol: CA_LOGIN4 body must be 58 bytes")
	}
	var p CALogin4
	p.Version = binary.LittleEndian.Uint32(body[0:])
	p.Username = cString(body[4 : 4+NameLength])
	copy(p.PasswordMD5[:], body[4+NameLength:4+NameLength+16])
	p.ClientType = body[44]
	return p, nil
}

// ACAckHash hands the client the session salt it must mix into a digest
// login. rAthena sends a 20-byte salt.
type ACAckHash struct{ Salt string }

// Encode writes the packet including its 2-byte opcode.
func (p ACAckHash) Encode() ([]byte, error) {
	out := make([]byte, 4+len(p.Salt))
	putLE16(out, HeaderACAckHash)
	putLE16(out[2:], uint16(len(out))) //nolint:gosec // the salt is at most 20 bytes
	copy(out[4:], p.Salt)
	return out, nil
}

// CharServer is one AC_ACCEPT_LOGIN_sub entry.
type CharServer struct {
	IP    [4]byte
	Port  uint16
	Name  string
	Users uint16
	Type  uint16
	New   uint16
}

// ACAcceptLogin is the login accept reply.
type ACAcceptLogin struct {
	LoginID1 uint32
	AID      uint32
	LoginID2 uint32
	Sex      uint8
	Token    string
	Servers  []CharServer
}

// Encode writes the packet including its 2-byte opcode.
func (p ACAcceptLogin) Encode() ([]byte, error) {
	if len(p.Token) >= WebAuthTokenLength {
		return nil, errors.New("protocol: web auth token too long")
	}
	out := make([]byte, 64+160*len(p.Servers))
	putLE16(out, HeaderACAcceptLogin)
	putLE16(out[2:], uint16(len(out))) //nolint:gosec // bounded by the server count
	binary.LittleEndian.PutUint32(out[4:], p.LoginID1)
	binary.LittleEndian.PutUint32(out[8:], p.AID)
	binary.LittleEndian.PutUint32(out[12:], p.LoginID2)
	// last_ip and last_login are written as zero: rAthena stopped filling them.
	out[46] = p.Sex
	putCString(out[47:47+WebAuthTokenLength], p.Token)
	for i, s := range p.Servers {
		base := 64 + 160*i
		copy(out[base:base+4], s.IP[:]) // network order
		binary.LittleEndian.PutUint16(out[base+4:], s.Port)
		putCString(out[base+6:base+6+20], s.Name)
		binary.LittleEndian.PutUint16(out[base+26:], s.Users)
		binary.LittleEndian.PutUint16(out[base+28:], s.Type)
		binary.LittleEndian.PutUint16(out[base+30:], s.New)
	}
	return out, nil
}

// ACRefuseLogin is sent on a failed login. UnblockTime is a display string
// only, 20 bytes.
type ACRefuseLogin struct {
	Error       uint32
	UnblockTime string
}

// Encode writes the packet including its 2-byte opcode.
func (p ACRefuseLogin) Encode() ([]byte, error) {
	out := make([]byte, 26)
	putLE16(out, HeaderACRefuseLogin)
	binary.LittleEndian.PutUint32(out[2:], p.Error)
	putCString(out[6:26], p.UnblockTime)
	return out, nil
}

// CLReqConnect is the first packet a client sends to the char server. It
// carries the credentials the login server handed out in AC_ACCEPT_LOGIN:
// account id, the two login ids and the account sex. The char server checks
// them against the session the login role minted.
type CLReqConnect struct {
	AccountID uint32
	LoginID1  uint32
	LoginID2  uint32
	Sex       uint8
}

// DecodeCLReqConnect parses the 15-byte body. The two bytes between the login
// ids and the sex are unused by the fork (chclif_parse_reqtoconnect skips
// them), so they are not decoded.
func DecodeCLReqConnect(body []byte) (CLReqConnect, error) {
	if len(body) != 15 {
		return CLReqConnect{}, errors.New("protocol: CL_REQ_CONNECT body must be 15 bytes")
	}
	return CLReqConnect{
		AccountID: binary.LittleEndian.Uint32(body[0:]),
		LoginID1:  binary.LittleEndian.Uint32(body[4:]),
		LoginID2:  binary.LittleEndian.Uint32(body[8:]),
		Sex:       body[14],
	}, nil
}

// CHSelectChar selects a character slot.
type CHSelectChar struct{ Slot uint8 }

// DecodeCHSelectChar parses the 3-byte packet.
func DecodeCHSelectChar(body []byte) (CHSelectChar, error) {
	if len(body) != 1 {
		return CHSelectChar{}, errors.New("protocol: CH_SELECT_CHAR body must be 1 byte")
	}
	return CHSelectChar{Slot: body[0]}, nil
}

// CHMakeChar is a character creation request.
type CHMakeChar struct {
	Name      string
	Slot      uint8
	HairColor uint16
	HairStyle uint16
	Job       uint32
	Sex       uint8
}

// DecodeCHMakeChar parses the 36-byte packet.
func DecodeCHMakeChar(body []byte) (CHMakeChar, error) {
	if len(body) != 34 {
		return CHMakeChar{}, errors.New("protocol: CH_MAKE_CHAR body must be 34 bytes")
	}
	return CHMakeChar{
		Name:      cString(body[0:NameLength]),
		Slot:      body[24],
		HairColor: binary.LittleEndian.Uint16(body[25:]),
		HairStyle: binary.LittleEndian.Uint16(body[27:]),
		Job:       binary.LittleEndian.Uint32(body[29:]),
		Sex:       body[33],
	}, nil
}

// CHDeleteChar asks the char server to delete a character.
type CHDeleteChar struct {
	CID uint32
	Key string
}

// DecodeCHDeleteChar parses the 56-byte packet.
func DecodeCHDeleteChar(body []byte) (CHDeleteChar, error) {
	if len(body) != 54 {
		return CHDeleteChar{}, errors.New("protocol: CH_DELETE_CHAR body must be 54 bytes")
	}
	return CHDeleteChar{CID: binary.LittleEndian.Uint32(body[0:]), Key: cString(body[4:54])}, nil
}

// CharacterInfo is one CHARACTER_INFO entry (175 bytes) in HC_ACCEPT_ENTER.
type CharacterInfo struct {
	ID           uint32
	Exp          int64
	Money        int32
	JobExp       int64
	JobLevel     int32
	BodyState    int32
	HealthState  int32
	EffectState  int32
	Virtue       int32
	Honor        int32
	JobPoint     int16
	HP           int64
	MaxHP        int64
	SP           int64
	MaxSP        int64
	Speed        int16
	Job          int16
	Head         int16
	Body         int16
	Weapon       int16
	Level        int16
	SPPoint      int16
	Accessory    int16
	Shield       int16
	Accessory2   int16
	Accessory3   int16
	HeadPalette  int16
	BodyPalette  int16
	Name         string
	Str          uint8
	Agi          uint8
	Vit          uint8
	Int          uint8
	Dex          uint8
	Luk          uint8
	Slot         uint8
	HairColor    uint8
	MapName      string
	DelRevDate   int32
	RobePalette  int32
	SlotChangeCt int32
	NameChangeCt int32
	Sex          uint8
}

// Append encodes the entry into dst at CharacterInfoSize bytes.
func (c CharacterInfo) Append(dst []byte) {
	binary.LittleEndian.PutUint32(dst[0:], c.ID)
	binary.LittleEndian.PutUint64(dst[4:], uint64(c.Exp))           //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint32(dst[12:], uint32(c.Money))        //nolint:gosec // same
	binary.LittleEndian.PutUint64(dst[16:], uint64(c.JobExp))       //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[24:], uint32(c.JobLevel))     //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[28:], uint32(c.BodyState))    //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[32:], uint32(c.HealthState))  //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[36:], uint32(c.EffectState))  //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[40:], uint32(c.Virtue))       //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[44:], uint32(c.Honor))        //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[48:], uint16(c.JobPoint))     //nolint:gosec // same
	binary.LittleEndian.PutUint64(dst[50:], uint64(c.HP))           //nolint:gosec // same
	binary.LittleEndian.PutUint64(dst[58:], uint64(c.MaxHP))        //nolint:gosec // same
	binary.LittleEndian.PutUint64(dst[66:], uint64(c.SP))           //nolint:gosec // same
	binary.LittleEndian.PutUint64(dst[74:], uint64(c.MaxSP))        //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[82:], uint16(c.Speed))        //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[84:], uint16(c.Job))          //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[86:], uint16(c.Head))         //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[88:], uint16(c.Body))         //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[90:], uint16(c.Weapon))       //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[92:], uint16(c.Level))        //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[94:], uint16(c.SPPoint))      //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[96:], uint16(c.Accessory))    //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[98:], uint16(c.Shield))       //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[100:], uint16(c.Accessory2))  //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[102:], uint16(c.Accessory3))  //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[104:], uint16(c.HeadPalette)) //nolint:gosec // same
	binary.LittleEndian.PutUint16(dst[106:], uint16(c.BodyPalette)) //nolint:gosec // same
	putCString(dst[108:108+CharacterNameField], c.Name)
	dst[132] = c.Str
	dst[133] = c.Agi
	dst[134] = c.Vit
	dst[135] = c.Int
	dst[136] = c.Dex
	dst[137] = c.Luk
	dst[138] = c.Slot
	dst[139] = c.HairColor
	putCString(dst[142:142+16], c.MapName)
	binary.LittleEndian.PutUint32(dst[158:], uint32(c.DelRevDate))   //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[162:], uint32(c.RobePalette))  //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[166:], uint32(c.SlotChangeCt)) //nolint:gosec // same
	binary.LittleEndian.PutUint32(dst[170:], uint32(c.NameChangeCt)) //nolint:gosec // same
	dst[174] = c.Sex
}

// HCAcceptEnter is the character-list reply.
type HCAcceptEnter struct {
	Total        uint8
	PremiumStart uint8
	PremiumEnd   uint8
	Characters   []CharacterInfo
}

// Encode writes the packet including its 2-byte opcode.
func (p HCAcceptEnter) Encode() ([]byte, error) {
	out := make([]byte, 27+CharacterInfoSize*len(p.Characters))
	putLE16(out, HeaderHCAcceptEnter)
	putLE16(out[2:], uint16(len(out))) //nolint:gosec // bounded by the slot count
	out[4] = p.Total
	out[5] = p.PremiumStart
	out[6] = p.PremiumEnd
	// extension[20] stays zero.
	for i, c := range p.Characters {
		c.Append(out[27+i*CharacterInfoSize:])
	}
	return out, nil
}

// HCRefuseEnter reports why the char server refused the session.
type HCRefuseEnter struct{ Error uint8 }

// Encode writes the packet including its 2-byte opcode.
func (p HCRefuseEnter) Encode() ([]byte, error) {
	return []byte{byte(HeaderHCRefuseEnter), 0x00, p.Error}, nil
}

// HCAcceptMakeChar answers a successful creation with the full entry.
type HCAcceptMakeChar struct{ Character CharacterInfo }

// Encode writes the packet including its 2-byte opcode.
func (p HCAcceptMakeChar) Encode() ([]byte, error) {
	out := make([]byte, 2+CharacterInfoSize)
	putLE16(out, HeaderHCAcceptMakeChar)
	p.Character.Append(out[2:])
	return out, nil
}

// HCRefuseMakeChar reports a creation failure.
type HCRefuseMakeChar struct{ Error uint8 }

// Encode writes the packet including its 2-byte opcode.
func (p HCRefuseMakeChar) Encode() ([]byte, error) {
	return []byte{byte(HeaderHCRefuseMakeChar), 0x00, p.Error}, nil
}

// HCAcceptDelete acknowledges a deletion.
type HCAcceptDelete struct{}

// Encode writes the packet including its 2-byte opcode.
func (HCAcceptDelete) Encode() ([]byte, error) {
	return []byte{byte(HeaderHCAcceptDelete), 0x00}, nil
}

// HCRefuseDelete re-asks for the birthdate key when it does not match.
type HCRefuseDelete struct{ Error uint8 }

// Encode writes the packet including its 2-byte opcode.
func (p HCRefuseDelete) Encode() ([]byte, error) {
	return []byte{byte(HeaderHCRefuseDelete), 0x00, p.Error}, nil
}

// HCNotifyZoneSvr sends the client to a map server.
type HCNotifyZoneSvr struct {
	CID     uint32
	MapName string
	IP      [4]byte
	Port    uint16
	Domain  string
}

// Encode writes the packet including its 2-byte opcode.
func (p HCNotifyZoneSvr) Encode() ([]byte, error) {
	out := make([]byte, 156)
	putLE16(out, HeaderHCNotifyZoneSvr)
	binary.LittleEndian.PutUint32(out[2:], p.CID)
	putCString(out[6:6+MapNameLengthExt], p.MapName)
	copy(out[22:26], p.IP[:]) // network order
	binary.LittleEndian.PutUint16(out[26:], p.Port)
	putCString(out[28:156], p.Domain)
	return out, nil
}

// CZEnter is the client's request to enter a map.
type CZEnter struct {
	AccountID  uint32
	CharID     uint32
	AuthCode   uint32
	ClientTick uint32
	Sex        uint8
}

// DecodeCZEnter parses the 19-byte packet.
func DecodeCZEnter(body []byte) (CZEnter, error) {
	if len(body) != 17 {
		return CZEnter{}, errors.New("protocol: CZ_ENTER body must be 17 bytes")
	}
	return CZEnter{
		AccountID:  binary.LittleEndian.Uint32(body[0:]),
		CharID:     binary.LittleEndian.Uint32(body[4:]),
		AuthCode:   binary.LittleEndian.Uint32(body[8:]),
		ClientTick: binary.LittleEndian.Uint32(body[12:]),
		Sex:        body[16],
	}, nil
}

// CZRequestWalk is a walk request: the destination cell is bit-packed into
// three bytes as 10-bit x, 10-bit y and 4-bit direction (RBUFPOS in clif.cpp).
type CZRequestWalk struct {
	X   uint16
	Y   uint16
	Dir uint8
}

// DecodeCZRequestWalk parses the 5-byte packet.
func DecodeCZRequestWalk(body []byte) (CZRequestWalk, error) {
	if len(body) != 3 {
		return CZRequestWalk{}, errors.New("protocol: CZ_REQUEST_MOVE body must be 3 bytes")
	}
	return CZRequestWalk{
		X:   uint16(body[0])<<2 | uint16(body[1])>>6,
		Y:   uint16(body[1]&0x3F)<<4 | uint16(body[2])>>4,
		Dir: body[2] & 0x0F,
	}, nil
}

// CZChangeDir reports a client-side facing change.
type CZChangeDir struct {
	HeadDir uint16
	Dir     uint8
}

// DecodeCZChangeDir parses the 5-byte packet: head direction at offset 2 and
// body direction at offset 4 (packet_db positions 2 and 4).
func DecodeCZChangeDir(body []byte) (CZChangeDir, error) {
	if len(body) != 3 {
		return CZChangeDir{}, errors.New("protocol: CZ_CHANGE_DIRECTION body must be 3 bytes")
	}
	return CZChangeDir{HeadDir: uint16(body[0]), Dir: body[2]}, nil
}

// CZActionRequest is a basic attack or skill request.
type CZActionRequest struct {
	TargetID uint32
	Action   uint8 // 0 = attack, other values are skill ids in skill packets
}

// DecodeCZActionRequest parses the 7-byte packet.
func DecodeCZActionRequest(body []byte) (CZActionRequest, error) {
	if len(body) != 5 {
		return CZActionRequest{}, errors.New("protocol: CZ_ACTION_REQUEST body must be 5 bytes")
	}
	return CZActionRequest{TargetID: binary.LittleEndian.Uint32(body[0:]), Action: body[4]}, nil
}

// ZCAcceptEnter places the client on the map.
type ZCAcceptEnter struct {
	StartTime uint32
	X         uint8
	Y         uint8
	Dir       uint8
	Font      uint16
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCAcceptEnter) Encode() ([]byte, error) {
	out := make([]byte, 13)
	putLE16(out, HeaderZCAcceptEnter)
	binary.LittleEndian.PutUint32(out[2:], p.StartTime)
	out[6] = p.X
	out[7] = p.Y
	out[8] = p.Dir
	out[9] = 16 // xSize: the client's default grid
	out[10] = 16
	binary.LittleEndian.PutUint16(out[11:], p.Font)
	return out, nil
}

// ZCRefuseEnter rejects a map entry.
type ZCRefuseEnter struct{ Error uint8 }

// Encode writes the packet including its 2-byte opcode.
func (p ZCRefuseEnter) Encode() ([]byte, error) {
	return []byte{byte(HeaderZCRefuseEnter), 0x00, p.Error}, nil
}

// ZCNotifyMove tells nearby clients that the player is walking.
type ZCNotifyMove struct {
	MoveStartTime uint32
	// Path is the packed 6-byte moveData field: x, y, then 3-bit steps.
	Path [6]byte
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCNotifyMove) Encode() ([]byte, error) {
	out := make([]byte, 12)
	putLE16(out, HeaderZCNotifyMove)
	binary.LittleEndian.PutUint32(out[2:], p.MoveStartTime)
	copy(out[6:], p.Path[:])
	return out, nil
}

// ZCChangeDir tells nearby clients that an actor turned.
type ZCChangeDir struct {
	ID      uint32
	HeadDir uint16
	Dir     uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCChangeDir) Encode() ([]byte, error) {
	out := make([]byte, 9)
	putLE16(out, HeaderZCChangeDir)
	binary.LittleEndian.PutUint32(out[2:], p.ID)
	binary.LittleEndian.PutUint16(out[6:], p.HeadDir)
	out[8] = p.Dir
	return out, nil
}

// ZCNotifyVanish removes an actor from the client's view.
type ZCNotifyVanish struct {
	ID   uint32
	Type uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCNotifyVanish) Encode() ([]byte, error) {
	out := make([]byte, 7)
	putLE16(out, HeaderZCNotifyVanish)
	binary.LittleEndian.PutUint32(out[2:], p.ID)
	out[6] = p.Type
	return out, nil
}

// HCACceptEnter2 tells the client how the character slots are laid out. It
// precedes the character list at PACKETVER >= 20130000.
//
// Layout: normal@4 premium@5 billing@6 producible@7 total@8, extension[20]@9.
type HCACceptEnter2 struct {
	Normal     uint8
	Premium    uint8
	Billing    uint8
	Producible uint8
	Total      uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p HCACceptEnter2) Encode() ([]byte, error) {
	out := make([]byte, 29)
	putLE16(out, HeaderHCAcceptEnter2)
	putLE16(out[2:], uint16(len(out))) //nolint:gosec // the packet is 29 bytes
	out[4] = p.Normal
	out[5] = p.Premium
	out[6] = p.Billing
	out[7] = p.Producible
	out[8] = p.Total
	// extension[20] stays zero.
	return out, nil
}

// HCCharListNotify tells the client how many pages the character list has.
type HCCharListNotify struct{ Total uint32 }

// Encode writes the packet including its 2-byte opcode.
func (p HCCharListNotify) Encode() ([]byte, error) {
	out := make([]byte, 6)
	putLE16(out, HeaderHCCharListNotify)
	binary.LittleEndian.PutUint32(out[2:], p.Total)
	return out, nil
}

// BlockedCharacter is one entry of HC_BLOCK_CHARACTER.
type BlockedCharacter struct {
	CID uint32
	// UnblockTime is the display string, 20 bytes.
	UnblockTime string
}

// HCBlockCharacter lists the characters that are temporarily blocked. The
// packet is always sent, with an empty list when no character is blocked.
type HCBlockCharacter struct{ Characters []BlockedCharacter }

// Encode writes the packet including its 2-byte opcode.
func (p HCBlockCharacter) Encode() ([]byte, error) {
	out := make([]byte, 4+24*len(p.Characters))
	putLE16(out, HeaderHCBlockCharacter)
	putLE16(out[2:], uint16(len(out))) //nolint:gosec // the list is bounded by the character count
	for i, c := range p.Characters {
		base := 4 + 24*i
		binary.LittleEndian.PutUint32(out[base:], c.CID)
		putCString(out[base+4:base+24], c.UnblockTime)
	}
	return out, nil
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

// putCString writes s into a fixed field, truncating to leave room for the NUL.
func putCString(b []byte, s string) {
	n := copy(b, s)
	for i := n; i < len(b); i++ {
		b[i] = 0
	}
	if n == len(b) {
		b[len(b)-1] = 0
	}
}
