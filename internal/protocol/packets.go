package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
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
//   CA_LOGIN_PCBANG       84   CA_LOGIN plus ip[16]@55 mac[13]@71
//   CA_LOGIN_CHANNEL      85   CA_LOGIN_PCBANG plus is_gravity@84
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

// CALoginPCBang is CA_LOGIN_PCBANG (0x0277): the CA_LOGIN shape plus the
// client's ip[16] and mac[13] (PACKET_CA_LOGIN_PCBANG, packets.hpp:390-399).
// rAthena's logclif_parse_reqauth_raw reads only username, password and
// clienttype, so the extra fields travel unread (loginclif.cpp:266-283).
type CALoginPCBang struct {
	CALogin
	IP  string // 16 bytes
	MAC string // 13 bytes
}

// DecodeCALoginPCBang parses a CA_LOGIN_PCBANG body (82 bytes: 53 shared plus
// ip[16] and mac[13]).
func DecodeCALoginPCBang(body []byte) (CALoginPCBang, error) {
	const ipLen, macLen = 16, 13
	if len(body) != rawLoginSize+ipLen+macLen {
		return CALoginPCBang{}, fmt.Errorf("protocol: CA_LOGIN_PCBANG body must be %d bytes", rawLoginSize+ipLen+macLen)
	}
	tail := body[rawLoginSize:]
	return CALoginPCBang{
		CALogin: decodeRawLogin(body),
		IP:      cString(tail[:ipLen]),
		MAC:     cString(tail[ipLen : ipLen+macLen]),
	}, nil
}

// CALoginChannel is CA_LOGIN_CHANNEL (0x02B0): CA_LOGIN_PCBANG plus the
// is_gravity byte (PACKET_CA_LOGIN_CHANNEL, packets.hpp:454-463).
type CALoginChannel struct {
	CALoginPCBang
	IsGravity uint8
}

// DecodeCALoginChannel parses a CA_LOGIN_CHANNEL body (83 bytes).
func DecodeCALoginChannel(body []byte) (CALoginChannel, error) {
	const ipLen, macLen = 16, 13
	// The tail after the shared head: ip[16], mac[13], is_gravity.
	size := rawLoginSize + ipLen + macLen + 1
	if len(body) != size {
		return CALoginChannel{}, fmt.Errorf("protocol: CA_LOGIN_CHANNEL body must be %d bytes", size)
	}
	tail := body[rawLoginSize:size]
	return CALoginChannel{
		CALoginPCBang: CALoginPCBang{
			CALogin: decodeRawLogin(body),
			IP:      cString(tail[:ipLen]),
			MAC:     cString(tail[ipLen : ipLen+macLen]),
		},
		IsGravity: tail[ipLen+macLen],
	}, nil
}

// rawLoginSize is the CA_LOGIN body width: version@0, name@4, password@28 and
// clienttype@52.
const rawLoginSize = 53

// decodeRawLogin reads the fields every clear-text login packet shares: the
// version, the name, the password and the client type. Each variant validates
// its own width first and reads its tail after this head.
func decodeRawLogin(body []byte) CALogin {
	return CALogin{
		Version:    binary.LittleEndian.Uint32(body[0:]),
		Username:   cString(body[4 : 4+NameLength]),
		Password:   cString(body[4+NameLength : 4+2*NameLength]),
		ClientType: body[52],
	}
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
	putOpcode(out, HeaderACAckHash)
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
	putOpcode(out, HeaderACAcceptLogin)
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
	putOpcode(out, HeaderACRefuseLogin)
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
	putOpcode(out, HeaderHCAcceptEnter)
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

// HCAckCharInfoPerPage is HC_ACK_CHARINFO_PER_PAGE (0x0B72 at PACKETVER
// 20250604), the answer to CH_CHARLIST_REQ (0x09A1).
type HCAckCharInfoPerPage struct {
	Characters []CharacterInfo
}

// Encode writes the packet including its 2-byte opcode and 2-byte length.
func (p HCAckCharInfoPerPage) Encode() ([]byte, error) {
	out := make([]byte, 4+CharacterInfoSize*len(p.Characters))
	putOpcode(out, HeaderHCAckCharInfoPerPage)
	putLE16(out[2:], uint16(len(out))) //nolint:gosec // bounded by the slot count
	for i, c := range p.Characters {
		c.Append(out[4+i*CharacterInfoSize:])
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
	putOpcode(out, HeaderHCAcceptMakeChar)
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

// CHDeleteChar3Reserved is the first step of the 3-step deletion flow (0x0827).
type CHDeleteChar3Reserved struct{ CID uint32 }

// DecodeCHDeleteChar3Reserved parses the 4-byte body.
func DecodeCHDeleteChar3Reserved(body []byte) (CHDeleteChar3Reserved, error) {
	if len(body) != 4 {
		return CHDeleteChar3Reserved{}, errors.New("protocol: CH_DELETE_CHAR3_RESERVED body must be 4 bytes")
	}
	return CHDeleteChar3Reserved{CID: binary.LittleEndian.Uint32(body[0:])}, nil
}

// HCDeleteChar3Reserved is the answer to CH_DELETE_CHAR3_RESERVED (0x0828, 14 bytes).
type HCDeleteChar3Reserved struct {
	CID    uint32
	Result int32
	Date   uint32
}

// Encode writes the packet including its 2-byte opcode.
func (p HCDeleteChar3Reserved) Encode() ([]byte, error) {
	out := make([]byte, 14)
	putOpcode(out, HeaderHCDeleteChar3Reserved)
	binary.LittleEndian.PutUint32(out[2:], p.CID)
	binary.LittleEndian.PutUint32(out[6:], uint32(p.Result)) //nolint:gosec // wire i32
	binary.LittleEndian.PutUint32(out[10:], p.Date)
	return out, nil
}

// CHDeleteChar3 confirms a reserved character deletion with YYMMDD birthdate (0x0829).
type CHDeleteChar3 struct {
	CID       uint32
	Birthdate string
}

// DecodeCHDeleteChar3 parses the 10-byte body.
func DecodeCHDeleteChar3(body []byte) (CHDeleteChar3, error) {
	if len(body) != 10 {
		return CHDeleteChar3{}, errors.New("protocol: CH_DELETE_CHAR3 body must be 10 bytes")
	}
	return CHDeleteChar3{
		CID:       binary.LittleEndian.Uint32(body[0:]),
		Birthdate: cString(body[4:10]),
	}, nil
}

// HCDeleteChar3 is the answer to CH_DELETE_CHAR3 (0x082A, 10 bytes).
type HCDeleteChar3 struct {
	CID    uint32
	Result int32
}

// Encode writes the packet including its 2-byte opcode.
func (p HCDeleteChar3) Encode() ([]byte, error) {
	out := make([]byte, 10)
	putOpcode(out, HeaderHCDeleteChar3)
	binary.LittleEndian.PutUint32(out[2:], p.CID)
	binary.LittleEndian.PutUint32(out[6:], uint32(p.Result)) //nolint:gosec // wire i32
	return out, nil
}

// CHDeleteChar3Cancel cancels a reserved character deletion (0x082B).
type CHDeleteChar3Cancel struct{ CID uint32 }

// DecodeCHDeleteChar3Cancel parses the 4-byte body.
func DecodeCHDeleteChar3Cancel(body []byte) (CHDeleteChar3Cancel, error) {
	if len(body) != 4 {
		return CHDeleteChar3Cancel{}, errors.New("protocol: CH_DELETE_CHAR3_CANCEL body must be 4 bytes")
	}
	return CHDeleteChar3Cancel{CID: binary.LittleEndian.Uint32(body[0:])}, nil
}

// HCDeleteChar3Cancel is the answer to CH_DELETE_CHAR3_CANCEL (0x082C, 10 bytes).
type HCDeleteChar3Cancel struct {
	CID    uint32
	Result int32
}

// Encode writes the packet including its 2-byte opcode.
func (p HCDeleteChar3Cancel) Encode() ([]byte, error) {
	out := make([]byte, 10)
	putOpcode(out, HeaderHCDeleteChar3Cancel)
	binary.LittleEndian.PutUint32(out[2:], p.CID)
	binary.LittleEndian.PutUint32(out[6:], uint32(p.Result)) //nolint:gosec // wire i32
	return out, nil
}

// CHReqIsValidName asks whether a new character name is valid (0x028D).
type CHReqIsValidName struct {
	AID     uint32
	CID     uint32
	NewName string
}

// DecodeCHReqIsValidName parses the 32-byte body.
func DecodeCHReqIsValidName(body []byte) (CHReqIsValidName, error) {
	if len(body) != 32 {
		return CHReqIsValidName{}, errors.New("protocol: CH_REQ_IS_VALID_CHARNAME body must be 32 bytes")
	}
	return CHReqIsValidName{
		AID:     binary.LittleEndian.Uint32(body[0:]),
		CID:     binary.LittleEndian.Uint32(body[4:]),
		NewName: cString(body[8 : 8+NameLength]),
	}, nil
}

// HCAckIsValidName answers CH_REQ_IS_VALID_CHARNAME (0x028E, 4 bytes).
type HCAckIsValidName struct{ Result uint16 }

// Encode writes the packet including its 2-byte opcode.
func (p HCAckIsValidName) Encode() ([]byte, error) {
	out := make([]byte, 4)
	putOpcode(out, HeaderHCAckIsValidName)
	binary.LittleEndian.PutUint16(out[2:], p.Result)
	return out, nil
}

// CHReqChangeName requests a character rename (0x08FC).
type CHReqChangeName struct {
	CID     uint32
	NewName string
}

// DecodeCHReqChangeName parses the 28-byte body.
func DecodeCHReqChangeName(body []byte) (CHReqChangeName, error) {
	if len(body) != 28 {
		return CHReqChangeName{}, errors.New("protocol: CH_REQ_CHANGE_CHARNAME body must be 28 bytes")
	}
	return CHReqChangeName{
		CID:     binary.LittleEndian.Uint32(body[0:]),
		NewName: cString(body[4 : 4+NameLength]),
	}, nil
}

// HCAckChangeName answers CH_REQ_CHANGE_CHARNAME (0x08FD, 6 bytes).
type HCAckChangeName struct{ Result uint32 }

// Encode writes the packet including its 2-byte opcode.
func (p HCAckChangeName) Encode() ([]byte, error) {
	out := make([]byte, 6)
	putOpcode(out, HeaderHCAckChangeName)
	binary.LittleEndian.PutUint32(out[2:], p.Result)
	return out, nil
}

// CHReqChangeSlot asks to move a character to another slot (0x08D4).
type CHReqChangeSlot struct {
	From      uint16
	To        uint16
	Remaining uint16
}

// DecodeCHReqChangeSlot parses the 6-byte body.
func DecodeCHReqChangeSlot(body []byte) (CHReqChangeSlot, error) {
	if len(body) != 6 {
		return CHReqChangeSlot{}, errors.New("protocol: CH_REQ_CHANGE_CHARACTER_SLOT body must be 6 bytes")
	}
	return CHReqChangeSlot{
		From:      binary.LittleEndian.Uint16(body[0:]),
		To:        binary.LittleEndian.Uint16(body[2:]),
		Remaining: binary.LittleEndian.Uint16(body[4:]),
	}, nil
}

// HCAckChangeSlot answers CH_REQ_CHANGE_CHARACTER_SLOT (0x0B70, 8 bytes).
type HCAckChangeSlot struct {
	Reason uint16
	Moves  uint16
}

// Encode writes the packet including its 2-byte opcode and packetLength.
func (p HCAckChangeSlot) Encode() ([]byte, error) {
	out := make([]byte, 8)
	putOpcode(out, HeaderHCAckChangeSlot)
	binary.LittleEndian.PutUint16(out[2:], 8)
	binary.LittleEndian.PutUint16(out[4:], p.Reason)
	binary.LittleEndian.PutUint16(out[6:], p.Moves)
	return out, nil
}

// AccessibleMap is one entry in HC_NOTIFY_ACCESSIBLE_MAPNAME (0x0840).
type AccessibleMap struct {
	Status int32
	Map    string
}

// HCNotifyAccessibleMap lists fallback maps when a character's map server is down (0x0840).
type HCNotifyAccessibleMap struct{ Maps []AccessibleMap }

// Encode writes the variable-length packet including its 2-byte opcode and length.
func (p HCNotifyAccessibleMap) Encode() ([]byte, error) {
	const entrySize = 4 + MapNameLengthExt
	total := 4 + len(p.Maps)*entrySize
	out := make([]byte, total)
	putOpcode(out, HeaderHCNotifyAccessibleMap)
	binary.LittleEndian.PutUint16(out[2:], uint16(total)) //nolint:gosec // bounded map list
	for i, m := range p.Maps {
		off := 4 + i*entrySize
		binary.LittleEndian.PutUint32(out[off:], uint32(m.Status)) //nolint:gosec // wire i32
		putCString(out[off+4:off+entrySize], m.Map)
	}
	return out, nil
}

// CHSelectAccessibleMap picks a fallback map from HC_NOTIFY_ACCESSIBLE_MAPNAME (0x0841).
type CHSelectAccessibleMap struct {
	Slot      uint8
	MapNumber uint8
}

// DecodeCHSelectAccessibleMap parses the 2-byte body.
func DecodeCHSelectAccessibleMap(body []byte) (CHSelectAccessibleMap, error) {
	if len(body) != 2 {
		return CHSelectAccessibleMap{}, errors.New("protocol: CH_SELECT_ACCESSIBLE_MAPNAME body must be 2 bytes")
	}
	return CHSelectAccessibleMap{
		Slot:      body[0],
		MapNumber: body[1],
	}, nil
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
	putOpcode(out, HeaderHCNotifyZoneSvr)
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

// CZItemPickup asks for the floor item with this object id (CZ_ITEM_PICKUP,
// 0x0933 at this PACKETVER: 6 bytes, the id at offset 2).
type CZItemPickup struct{ ID uint32 }

// DecodeCZItemPickup parses the 4-byte body.
func DecodeCZItemPickup(body []byte) (CZItemPickup, error) {
	if len(body) != 4 {
		return CZItemPickup{}, errors.New("protocol: CZ_ITEM_PICKUP body must be 4 bytes")
	}
	return CZItemPickup{ID: binary.LittleEndian.Uint32(body)}, nil
}

// CZRestart is the 1-byte CZ_RESTART body. Type 0 means respawn, 1 goes back to
// the character list (clif_parse_Restart, src/map/clif.cpp:11859).
type CZRestart struct {
	Type uint8
}

// DecodeCZRestart parses the 3-byte packet body.
func DecodeCZRestart(body []byte) (CZRestart, error) {
	if len(body) != 1 {
		return CZRestart{}, errors.New("protocol: CZ_RESTART body must be 1 byte")
	}
	return CZRestart{Type: body[0]}, nil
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

// ZCAcceptEnter places the client on the map. X, Y and Dir ride the 3-byte
// PosDir field, packed by WBUFPOS in clif_authok.
type ZCAcceptEnter struct {
	StartTime uint32
	X         uint16
	Y         uint16
	Dir       uint8
	Font      uint16
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCAcceptEnter) Encode() ([]byte, error) {
	out := make([]byte, 13)
	putOpcode(out, HeaderZCAcceptEnter)
	binary.LittleEndian.PutUint32(out[2:], p.StartTime)
	PackPosDir(out[6:9], p.X, p.Y, p.Dir)
	out[9] = 5 // xSize: the fork writes 5 and the client ignores it
	out[10] = 5
	binary.LittleEndian.PutUint16(out[11:], p.Font)
	return out, nil
}

// ZCRefuseEnter rejects a map entry with 0x006A: 23 bytes, the error byte at
// offset 2, and zero everywhere else. rAthena hand-builds exactly that in
// clif_parse_WantToConnection (src/map/clif.cpp:10688): WFIFOW(fd,0)=0x6a,
// WFIFOB(fd,2)=err, WFIFOSET(fd, packet_len(0x6a)). Codes, from
// clif_parse_WantToConnection_sub: 2 invalid account, 3 invalid char,
// 6 invalid sex.
//
// It is not ZC_REFUSE_ENTER (0x0074): the fork defines clif_authrefuse
// (src/map/clif.cpp:782) but never calls it, and its codes mean mobile
// timeouts rather than a failed CZ_ENTER.
type ZCRefuseEnter struct{ Error uint8 }

// RefuseEnterSize is packet_len(0x6a): 23 bytes, verified with sizeof against
// the fork's table.
const RefuseEnterSize = 23

// Encode writes the packet including its 2-byte opcode.
func (p ZCRefuseEnter) Encode() ([]byte, error) {
	body := make([]byte, RefuseEnterSize-2)
	body[0] = p.Error
	return EncodeFrame(HeaderZCRefuseEnter, body)
}

// ZCCoupleStatus is ZC_COUPLESTATUS: one stat's stored value and its bonus, as
// the status window shows them. Layout from PACKET_ZC_COUPLESTATUS,
// sizeof 14 (src/map/packets_struct.hpp:390): opcode, statusType@2 (uint32),
// defaultStatus@6 (int32), plusStatus@10 (int32).
type ZCCoupleStatus struct {
	Type uint32
	Base int32
	Plus int32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCCoupleStatus) Encode() ([]byte, error) {
	body := make([]byte, 12)
	binary.LittleEndian.PutUint32(body[0:], p.Type)
	binary.LittleEndian.PutUint32(body[4:], uint32(p.Base)) //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint32(body[8:], uint32(p.Plus)) //nolint:gosec // same
	return EncodeFrame(HeaderZCCoupleStatus, body)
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
	putOpcode(out, HeaderZCNotifyMove)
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
	putOpcode(out, HeaderZCChangeDir)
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
	putOpcode(out, HeaderZCNotifyVanish)
	binary.LittleEndian.PutUint32(out[2:], p.ID)
	out[6] = p.Type
	return out, nil
}

// PackPosDir writes the 3-byte PosDir field: 10-bit x, 10-bit y, 4-bit dir.
// It is WBUFPOS from src/map/clif.cpp:175, bit for bit.
//
//nolint:gosec // G115: every conversion drops the bits the field does not carry
func PackPosDir(dst []byte, x, y uint16, dir uint8) {
	dst[0] = byte(x >> 2)
	dst[1] = byte(x<<6) | byte((y>>4)&0x3f)
	dst[2] = byte(y<<4) | dir&0x0f
}

// UnpackPosDir is the inverse of PackPosDir (RBUFPOS in clif.cpp).
func UnpackPosDir(src []byte) (x, y uint16, dir uint8) {
	x = uint16(src[0])<<2 | uint16(src[1])>>6
	y = uint16(src[1]&0x3f)<<4 | uint16(src[2])>>4
	return x, y, src[2] & 0x0f
}

// PackMoveData writes the 6-byte moveData field of ZC_NOTIFY_PLAYERMOVE: the
// walker's cell, the destination cell, and the per-axis step nibbles. It is
// WBUFPOS2 from src/map/clif.cpp:182, bit for bit.
//
//nolint:gosec // G115: every conversion drops the bits the field does not carry
func PackMoveData(dst []byte, x0, y0, x1, y1 uint16, sx0, sy0 uint8) {
	dst[0] = byte(x0 >> 2)
	dst[1] = byte(x0<<6) | byte((y0>>4)&0x3f)
	dst[2] = byte(y0<<4) | byte((x1>>6)&0x0f)
	dst[3] = byte(x1<<2) | byte((y1>>8)&0x03)
	dst[4] = byte(y1)
	dst[5] = sx0<<4 | sy0&0x0f
}

// UnpackMoveData is the inverse of PackMoveData: the source cell, the
// destination cell and the two step nibbles.
func UnpackMoveData(src []byte) (x0, y0, x1, y1 uint16, sx0, sy0 uint8) {
	x0 = uint16(src[0])<<2 | uint16(src[1])>>6
	y0 = uint16(src[1]&0x3f)<<4 | uint16(src[2])>>4
	x1 = uint16(src[2]&0x0f)<<6 | uint16(src[3])>>2
	y1 = uint16(src[3]&0x03)<<8 | uint16(src[4])
	return x0, y0, x1, y1, src[5] >> 4, src[5] & 0x0f
}

// ZCParChange updates one 32-bit status value.
type ZCParChange struct {
	Var   uint16
	Value int32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCParChange) Encode() ([]byte, error) {
	out := make([]byte, 8)
	putOpcode(out, HeaderZCParChange)
	binary.LittleEndian.PutUint16(out[2:], p.Var)
	binary.LittleEndian.PutUint32(out[4:], uint32(p.Value)) //nolint:gosec // two's complement by design
	return out, nil
}

// ZCLongParChange updates one 32-bit status value that ZC_PAR_CHANGE cannot
// carry: clif_updatestatus sends Zeny with it.
type ZCLongParChange struct {
	Var   uint16
	Value int32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCLongParChange) Encode() ([]byte, error) {
	out := make([]byte, 8)
	putOpcode(out, HeaderZCLongParChange)
	binary.LittleEndian.PutUint16(out[2:], p.Var)
	binary.LittleEndian.PutUint32(out[4:], uint32(p.Value)) //nolint:gosec // two's complement by design
	return out, nil
}

// ZCLongLongParChange updates one 64-bit status value: experience is wider than
// the 32-bit par change. Layout from PACKET_ZC_LONGLONGPAR_CHANGE at
// PACKETVER_MAIN_NUM >= 20170906: opcode, varID u16, amount i64, so 12 bytes.
type ZCLongLongParChange struct {
	Var   uint16
	Value int64
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCLongLongParChange) Encode() ([]byte, error) {
	out := make([]byte, 12)
	putOpcode(out, HeaderZCLongLongParChange)
	binary.LittleEndian.PutUint16(out[2:], p.Var)
	binary.LittleEndian.PutUint64(out[4:], uint64(p.Value)) //nolint:gosec // two's complement by design
	return out, nil
}

// ZCNotifyTime carries the server tick the client asked for.
type ZCNotifyTime struct{ Time uint32 }

// Encode writes the packet including its 2-byte opcode.
func (p ZCNotifyTime) Encode() ([]byte, error) {
	out := make([]byte, 6)
	putOpcode(out, HeaderZCNotifyTime)
	binary.LittleEndian.PutUint32(out[2:], p.Time)
	return out, nil
}

// The ZC_NOTIFY_ACT type values this tree sends, from e_damage_type
// (src/map/clif.hpp:691): clif_damage's DMG_NORMAL and DMG_CRITICAL,
// clif_takeitem's DMG_PICKUP_ITEM, clif_sitting's DMG_SIT_DOWN and
// clif_standing's DMG_STAND_UP. A miss is DMG_NORMAL with damage 0 and div 1,
// which is what clif_damage does for ATK_FLEE.
const (
	ActDamage     uint8 = 0  // DMG_NORMAL
	ActPickupItem uint8 = 1  // DMG_PICKUP_ITEM
	ActSitDown    uint8 = 2  // DMG_SIT_DOWN
	ActStandUp    uint8 = 3  // DMG_STAND_UP
	ActCritical   uint8 = 10 // DMG_CRITICAL
)

// ZCNotifyAct is the 34-byte PACKET_ZC_NOTIFY_ACT. The sit/stand notification
// fills only SrcID and Type; every other field stays zero.
type ZCNotifyAct struct {
	SrcID      uint32
	TargetID   uint32
	ServerTick int32
	SrcSpeed   int32
	DmgSpeed   int32
	Damage     int32
	IsSPDamage int8
	Div        uint16
	Type       uint8
	Damage2    int32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCNotifyAct) Encode() ([]byte, error) {
	out := make([]byte, 34)
	putOpcode(out, HeaderZCNotifyAct)
	binary.LittleEndian.PutUint32(out[2:], p.SrcID)
	binary.LittleEndian.PutUint32(out[6:], p.TargetID)
	binary.LittleEndian.PutUint32(out[10:], uint32(p.ServerTick)) //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint32(out[14:], uint32(p.SrcSpeed))   //nolint:gosec // same
	binary.LittleEndian.PutUint32(out[18:], uint32(p.DmgSpeed))   //nolint:gosec // same
	binary.LittleEndian.PutUint32(out[22:], uint32(p.Damage))     //nolint:gosec // same
	out[26] = byte(p.IsSPDamage)                                  //nolint:gosec // one byte on the wire
	binary.LittleEndian.PutUint16(out[27:], p.Div)
	out[29] = p.Type
	binary.LittleEndian.PutUint32(out[30:], uint32(p.Damage2)) //nolint:gosec // same
	return out, nil
}

// ZCStandEntry is ZC_NOTIFY_STANDENTRY11 (packet_idle_unit). Offsets below are
// from the packed struct at PACKETVER 20250604: objecttype@4 (first body byte;
// 0x0 PC_TYPE, 0x5 NPC_MOB_TYPE from clif_bl_type, src/map/clif.cpp:345) AID@5
// GID@9 speed@13 bodyState@15 healthState@17 effectState@19 job@23 head@25
// weapon@27 shield@31 accessory@35 accessory2@37 accessory3@39 headpalette@41
// bodypalette@43 headDir@45 robe@47 GUID@49 GEmblemVer@53 honor@55 virtue@57
// isPKModeON@61 sex@62 PosDir@63 xSize@66 ySize@67 state@68 clevel@69 font@71
// maxHP@73 HP@77 isBoss@81 body@82 name@84, sizeof 108.
type ZCStandEntry struct {
	// ObjectType is clif_bl_type's byte: 0 for a player, 5 for a mob.
	ObjectType  uint8
	ID          uint32 // AID, the entity id
	GID         uint32 // char id for a player
	Speed       uint16
	BodyState   uint16
	HealthState uint16
	EffectState int32
	Job         uint16
	Head        uint16
	Weapon      uint32
	Shield      uint32
	Accessory   uint16
	Accessory2  uint16
	Accessory3  uint16
	HeadPalette uint16
	BodyPalette uint16
	HeadDir     uint16
	Robe        uint16
	GuildID     uint32
	GEmblemVer  uint16
	Honor       uint16
	Virtue      int32
	IsPKModeOn  uint8
	Sex         uint8
	X           uint16
	Y           uint16
	Dir         uint8
	XSize       uint8
	YSize       uint8
	State       uint8
	Level       uint16
	Font        uint16
	MaxHP       int32
	HP          int32
	IsBoss      uint8
	Body        uint16
	Name        string
}

// StandEntrySize is sizeof(packet_idle_unit) at PACKETVER 20250604.
const StandEntrySize = 108

// Encode writes the packet including its 2-byte opcode and the length prefix.
func (p ZCStandEntry) Encode() ([]byte, error) {
	body := make([]byte, StandEntrySize-4)
	body[0] = p.ObjectType
	binary.LittleEndian.PutUint32(body[1:], p.ID)
	binary.LittleEndian.PutUint32(body[5:], p.GID)
	binary.LittleEndian.PutUint16(body[9:], p.Speed)
	binary.LittleEndian.PutUint16(body[11:], p.BodyState)
	binary.LittleEndian.PutUint16(body[13:], p.HealthState)
	binary.LittleEndian.PutUint32(body[15:], uint32(p.EffectState)) //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint16(body[19:], p.Job)
	binary.LittleEndian.PutUint16(body[21:], p.Head)
	binary.LittleEndian.PutUint32(body[23:], p.Weapon)
	binary.LittleEndian.PutUint32(body[27:], p.Shield)
	binary.LittleEndian.PutUint16(body[31:], p.Accessory)
	binary.LittleEndian.PutUint16(body[33:], p.Accessory2)
	binary.LittleEndian.PutUint16(body[35:], p.Accessory3)
	binary.LittleEndian.PutUint16(body[37:], p.HeadPalette)
	binary.LittleEndian.PutUint16(body[39:], p.BodyPalette)
	binary.LittleEndian.PutUint16(body[41:], p.HeadDir)
	binary.LittleEndian.PutUint16(body[43:], p.Robe)
	binary.LittleEndian.PutUint32(body[45:], p.GuildID)
	binary.LittleEndian.PutUint16(body[49:], p.GEmblemVer)
	binary.LittleEndian.PutUint16(body[51:], p.Honor)
	binary.LittleEndian.PutUint32(body[53:], uint32(p.Virtue)) //nolint:gosec // two's complement by design
	body[57] = p.IsPKModeOn
	body[58] = p.Sex
	PackPosDir(body[59:62], p.X, p.Y, p.Dir)
	body[62] = p.XSize
	body[63] = p.YSize
	body[64] = p.State
	binary.LittleEndian.PutUint16(body[65:], p.Level)
	binary.LittleEndian.PutUint16(body[67:], p.Font)
	binary.LittleEndian.PutUint32(body[69:], uint32(p.MaxHP)) //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint32(body[73:], uint32(p.HP))    //nolint:gosec // same
	body[77] = p.IsBoss
	binary.LittleEndian.PutUint16(body[78:], p.Body)
	putCString(body[80:80+NameLength], p.Name)
	return EncodeFrame(HeaderZCNotifyStandEntry, body)
}

// ZCMoveEntry is ZC_NOTIFY_MOVEENTRY11 (packet_unit_walking), the walking form
// of the unit entry: clif_set_unit_walking sends it instead of the idle entry
// when the actor is mid-path. Offsets are from the packed struct at PACKETVER
// 20250604, measured with offsetof: opcode@0, packetLength@2, objecttype@4,
// AID@5 GID@9 speed@13 bodyState@15 healthState@17 effectState@19 job@23 head@25
// weapon@27 shield@31 accessory@35 moveStartTime@37 accessory2@41 accessory3@43
// headpalette@45 bodypalette@47 headDir@49 robe@51 GUID@53 GEmblemVer@57
// honor@59 virtue@61 isPKModeON@65 sex@66 MoveData@67 xSize@73 ySize@74
// clevel@75 font@77 maxHP@79 HP@83 isBoss@87 body@88 name@90, sizeof 114.
type ZCMoveEntry struct {
	ObjectType    uint8
	ID            uint32
	GID           uint32
	Speed         uint16
	BodyState     uint16
	HealthState   uint16
	EffectState   int32
	Job           uint16
	Head          uint16
	Weapon        uint32
	Shield        uint32
	Accessory     uint16
	MoveStartTime uint32
	Accessory2    uint16
	Accessory3    uint16
	HeadPalette   uint16
	BodyPalette   uint16
	HeadDir       uint16
	Robe          uint16
	GuildID       uint32
	GEmblemVer    uint16
	Honor         uint16
	Virtue        int32
	IsPKModeOn    uint8
	Sex           uint8
	// FromX/FromY and ToX/ToY are the two ends of the step, packed by
	// WBUFPOS2 (PackMoveData); the client interpolates between them.
	FromX, FromY uint16
	ToX, ToY     uint16
	XSize        uint8
	YSize        uint8
	Level        uint16
	Font         uint16
	MaxHP        int32
	HP           int32
	IsBoss       uint8
	Body         uint16
	Name         string
}

// MoveEntrySize is sizeof(packet_unit_walking) at PACKETVER 20250604.
const MoveEntrySize = 114

// Encode writes the packet including its 2-byte opcode and the length prefix.
func (p ZCMoveEntry) Encode() ([]byte, error) {
	body := make([]byte, MoveEntrySize-4)
	body[0] = p.ObjectType
	binary.LittleEndian.PutUint32(body[1:], p.ID)
	binary.LittleEndian.PutUint32(body[5:], p.GID)
	binary.LittleEndian.PutUint16(body[9:], p.Speed)
	binary.LittleEndian.PutUint16(body[11:], p.BodyState)
	binary.LittleEndian.PutUint16(body[13:], p.HealthState)
	binary.LittleEndian.PutUint32(body[15:], uint32(p.EffectState)) //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint16(body[19:], p.Job)
	binary.LittleEndian.PutUint16(body[21:], p.Head)
	binary.LittleEndian.PutUint32(body[23:], p.Weapon)
	binary.LittleEndian.PutUint32(body[27:], p.Shield)
	binary.LittleEndian.PutUint16(body[31:], p.Accessory)
	binary.LittleEndian.PutUint32(body[33:], p.MoveStartTime)
	binary.LittleEndian.PutUint16(body[37:], p.Accessory2)
	binary.LittleEndian.PutUint16(body[39:], p.Accessory3)
	binary.LittleEndian.PutUint16(body[41:], p.HeadPalette)
	binary.LittleEndian.PutUint16(body[43:], p.BodyPalette)
	binary.LittleEndian.PutUint16(body[45:], p.HeadDir)
	binary.LittleEndian.PutUint16(body[47:], p.Robe)
	binary.LittleEndian.PutUint32(body[49:], p.GuildID)
	binary.LittleEndian.PutUint16(body[53:], p.GEmblemVer)
	binary.LittleEndian.PutUint16(body[55:], p.Honor)
	binary.LittleEndian.PutUint32(body[57:], uint32(p.Virtue)) //nolint:gosec // two's complement by design
	body[61] = p.IsPKModeOn
	body[62] = p.Sex
	PackMoveData(body[63:69], p.FromX, p.FromY, p.ToX, p.ToY, 8, 8)
	body[69] = p.XSize
	body[70] = p.YSize
	binary.LittleEndian.PutUint16(body[71:], p.Level)
	binary.LittleEndian.PutUint16(body[73:], p.Font)
	binary.LittleEndian.PutUint32(body[75:], uint32(p.MaxHP)) //nolint:gosec // two's complement by design
	binary.LittleEndian.PutUint32(body[79:], uint32(p.HP))    //nolint:gosec // same
	body[83] = p.IsBoss
	binary.LittleEndian.PutUint16(body[84:], p.Body)
	putCString(body[86:86+NameLength], p.Name)
	return EncodeFrame(HeaderZCNotifyMoveEntry, body)
}

// ZCItemEntry is ZC_ITEM_ENTRY (0x009D): one floor item, sent to one client.
// Offsets from PACKET_ZC_ITEM_ENTRY at PACKETVER 20250604: AID@2 itemId@6
// identify@10 x@11 y@13 amount@15 subX@17 subY@18, sizeof 19.
type ZCItemEntry struct {
	AID      uint32
	ItemID   uint32
	Identify uint8
	X, Y     uint16
	Amount   uint16
	SubX     uint8
	SubY     uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCItemEntry) Encode() ([]byte, error) {
	body := make([]byte, 17)
	binary.LittleEndian.PutUint32(body[0:], p.AID)
	binary.LittleEndian.PutUint32(body[4:], p.ItemID)
	body[8] = p.Identify
	binary.LittleEndian.PutUint16(body[9:], p.X)
	binary.LittleEndian.PutUint16(body[11:], p.Y)
	binary.LittleEndian.PutUint16(body[13:], p.Amount)
	body[15] = p.SubX
	body[16] = p.SubY
	return EncodeFrame(HeaderZCItemEntry, body)
}

// ZCItemFallEntry is ZC_ITEM_FALL_ENTRY (dropflooritemType, 0x0ADD): the drop
// animation, sent to the area. Offsets from packet_dropflooritem at PACKETVER
// 20250604: ITAID@2 ITID@6 type@10 IsIdentified@12 xPos@13 yPos@15 subX@17
// subY@18 count@19 showdropeffect@21 dropeffectmode@22, sizeof 24.
type ZCItemFallEntry struct {
	AID        uint32
	ItemID     uint32
	ItemType   uint16
	Identify   uint8
	X, Y       uint16
	SubX       uint8
	SubY       uint8
	Amount     uint16
	ShowEffect uint8
	EffectMode uint16
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCItemFallEntry) Encode() ([]byte, error) {
	body := make([]byte, 22)
	binary.LittleEndian.PutUint32(body[0:], p.AID)
	binary.LittleEndian.PutUint32(body[4:], p.ItemID)
	binary.LittleEndian.PutUint16(body[8:], p.ItemType)
	body[10] = p.Identify
	binary.LittleEndian.PutUint16(body[11:], p.X)
	binary.LittleEndian.PutUint16(body[13:], p.Y)
	body[15] = p.SubX
	body[16] = p.SubY
	binary.LittleEndian.PutUint16(body[17:], p.Amount)
	body[19] = p.ShowEffect
	binary.LittleEndian.PutUint16(body[20:], p.EffectMode)
	return EncodeFrame(HeaderZCItemFallEntry, body)
}

// ZCItemDisappear is ZC_ITEM_DISAPPEAR (0x00A1): a floor item left the
// client's view. packetType@0, itemAid@2, sizeof 6.
type ZCItemDisappear struct{ AID uint32 }

// Encode writes the packet including its 2-byte opcode.
func (p ZCItemDisappear) Encode() ([]byte, error) {
	body := make([]byte, 4)
	binary.LittleEndian.PutUint32(body, p.AID)
	return EncodeFrame(HeaderZCItemDisappear, body)
}

// ZCItemPickupAck is ZC_ITEM_PICKUP_ACK (0x0B41), the answer to
// CZ_ITEM_PICKUP; result 0 is success and 6 is the fork's refusal
// (clif_additem's fail argument, src/map/clif.cpp:12054). Offsets from
// PACKET_ZC_ITEM_PICKUP_ACK at PACKETVER_MAIN_NUM 20250604: index@2 count@4
// nameid@6 identified@10 damaged@11 slot@12 (4x uint32) location@28 type@32
// result@33 HireExpireDate@34 bindOnEquipType@38 option_data@40 (5 x 5 bytes)
// favorite@65 look@66 refiningLevel@68 grade@69, sizeof 70.
type ZCItemPickupAck struct {
	Index      uint16
	Amount     uint16
	ItemID     uint32
	Identified uint8
	Damaged    uint8
	Location   uint32
	Type       uint8
	Result     uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCItemPickupAck) Encode() ([]byte, error) {
	body := make([]byte, 68)
	binary.LittleEndian.PutUint16(body[0:], p.Index)
	binary.LittleEndian.PutUint16(body[2:], p.Amount)
	binary.LittleEndian.PutUint32(body[4:], p.ItemID)
	body[8] = p.Identified
	body[9] = p.Damaged
	// slot[4] at 10 stays zero: no cards.
	binary.LittleEndian.PutUint32(body[26:], p.Location)
	body[30] = p.Type
	body[31] = p.Result
	return EncodeFrame(HeaderZCItemPickupAck, body)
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
	putOpcode(out, HeaderHCAcceptEnter2)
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
	putOpcode(out, HeaderHCCharListNotify)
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
	putOpcode(out, HeaderHCBlockCharacter)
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

// ZCNpcAckMapMove is PACKET_ZC_NPCACK_MAPMOVE (0x0091, src/map/packets.hpp:696):
// the client is moved to another cell or map without a reconnect, which is how
// clif_changemap answers a warp and a respawn. The map name field is
// MAP_NAME_LENGTH_EXT (16, src/common/mmo.hpp:164) and wants the `.gat`
// extension, which mapindex_getmapname_ext appends (src/common/mapindex.cpp:45).
type ZCNpcAckMapMove struct {
	MapName string
	X, Y    uint16
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCNpcAckMapMove) Encode() ([]byte, error) {
	out := make([]byte, 22)
	putOpcode(out, HeaderZCNpcAckMapMove)
	putCString(out[2:18], p.MapName)
	binary.LittleEndian.PutUint16(out[18:], p.X)
	binary.LittleEndian.PutUint16(out[20:], p.Y)
	return out, nil
}

// ZCNpcAckServerMove is PACKET_ZC_NPCACK_SERVERMOVE at PACKETVER 20250604
// (0x0AC7, 156 bytes, src/map/packets.hpp:706-715): the client is told to
// leave this map server and connect to another, which is what clif_changemapserver
// sends after the char server acknowledged the move (src/map/clif.cpp:2170-2189).
//
// # Byte order
//
// The two address fields are NOT symmetric, and the fork's own sender says so:
//
//	packet.ip   = htonl(ip);
//	packet.port = ntows(htons(port)); // [!] LE byte order here [!]
//
// ip is a host-order uint32 whose most significant byte is the first octet
// (MAKEIP(127,0,0,1) == 0x7F000001, src/common/socket.hpp:186). htonl turns
// that into the 4 network-order bytes on either host:
//
//	0x7F000001 -> 7F 00 00 01
//
// so ip is written big-endian.
//
// port is swapped twice. ntows (src/common/socket.cpp:1684) is a plain
// byte swap, and so is htons from the host's point of view:
//
//	port = 5122 (0x1402)
//	htons(0x1402) on a little-endian host = 0x0214
//	ntows(0x0214)                         = 0x1402   (identity, by construction)
//
// and the packed uint16 then sits in memory as the little-endian pair of that
// value, 02 14. On a big-endian host htons is the identity and ntows swaps
// once, landing on the same two bytes. The wire form is therefore the
// little-endian encoding of the port number — the same shape
// HC_NOTIFY_ZONESVR uses for the char handoff (src/char/char_clif.cpp:910).
// A big-endian write here would send 14 02 and make the client dial port 0x0214.
//
// Domain is empty at this PACKETVER: safestrncpy(packet.domain, "", …).
type ZCNpcAckServerMove struct {
	MapName string
	X, Y    uint16
	IP      [4]byte
	Port    uint16
	Domain  string
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCNpcAckServerMove) Encode() ([]byte, error) {
	out := make([]byte, 156)
	putOpcode(out, HeaderZCNpcAckServerMove)
	putCString(out[2:18], p.MapName)
	binary.LittleEndian.PutUint16(out[18:], p.X)
	binary.LittleEndian.PutUint16(out[20:], p.Y)
	copy(out[22:26], p.IP[:]) // network order, per htonl above
	binary.LittleEndian.PutUint16(out[26:], p.Port)
	putCString(out[28:156], p.Domain)
	return out, nil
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

// CZUseItem is CZ_USE_ITEM at this PACKETVER (0x0439, 8 bytes): the inventory
// index at offset 2 and the account id at 4, which the fork folds into
// `n = RFIFOW(...)-2` (clif_parse_UseItem, src/map/clif.cpp:12094).
type CZUseItem struct{ Index uint16 }

// DecodeCZUseItem parses the 6-byte body.
func DecodeCZUseItem(body []byte) (CZUseItem, error) {
	if len(body) != 6 {
		return CZUseItem{}, errors.New("protocol: CZ_USE_ITEM body must be 6 bytes")
	}
	return CZUseItem{Index: binary.LittleEndian.Uint16(body)}, nil
}

// CZReqWearEquip is CZ_REQ_WEAR_EQUIP_V5 (0x0998): int16 opcode, uint16 index,
// uint32 position (PACKET_CZ_REQ_WEAR_EQUIP, src/map/packets.hpp:1503-1510).
// Index is the client-side slot; the server slot is index-2
// (clif_parse_EquipItem's server_index).
type CZReqWearEquip struct {
	Index    uint16
	Position uint32
}

// DecodeCZReqWearEquip parses the 6-byte body.
func DecodeCZReqWearEquip(body []byte) (CZReqWearEquip, error) {
	if len(body) != 6 {
		return CZReqWearEquip{}, errors.New("protocol: CZ_REQ_WEAR_EQUIP body must be 6 bytes")
	}
	return CZReqWearEquip{
		Index:    binary.LittleEndian.Uint16(body),
		Position: binary.LittleEndian.Uint32(body[2:]),
	}, nil
}

// CZReqTakeoffEquip is CZ_REQ_TAKEOFF_EQUIP (0x00AB): int16 opcode, uint16
// index at offset 2 (clif_packetdb.hpp:59). Index is the client-side slot.
type CZReqTakeoffEquip struct{ Index uint16 }

// DecodeCZReqTakeoffEquip parses the 2-byte body.
func DecodeCZReqTakeoffEquip(body []byte) (CZReqTakeoffEquip, error) {
	if len(body) != 2 {
		return CZReqTakeoffEquip{}, errors.New("protocol: CZ_REQ_TAKEOFF_EQUIP body must be 2 bytes")
	}
	return CZReqTakeoffEquip{Index: binary.LittleEndian.Uint16(body)}, nil
}

// ZCUseItemAck is ZC_USE_ITEM_ACK2 (0x01C8, 15 bytes) from
// PACKET_ZC_USE_ITEM_ACK (src/map/packets_struct.hpp:2577-2589): int16 index,
// uint32 itemId, uint32 AID, int16 amount, uint8 result. clif_useitemack writes
// `index + 2` (client_index) at offset 2.
type ZCUseItemAck struct {
	Index  uint16
	ItemID uint32
	AID    uint32
	Amount uint16
	Result uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCUseItemAck) Encode() ([]byte, error) {
	body := make([]byte, 13)
	binary.LittleEndian.PutUint16(body[0:], p.Index)
	binary.LittleEndian.PutUint32(body[2:], p.ItemID)
	binary.LittleEndian.PutUint32(body[6:], p.AID)
	binary.LittleEndian.PutUint16(body[10:], p.Amount)
	body[12] = p.Result
	return EncodeFrame(HeaderZCUseItemAck, body)
}

// The ZC_REQ_WEAR_EQUIP_ACK result values for this PACKETVER
// (clif_equipitemack_flag, src/map/clif.hpp:525-532): the flag is not inverted,
// 0 is success.
const (
	EquipAckOK       uint8 = 0
	EquipAckLowLevel uint8 = 1
	EquipAckFail     uint8 = 2
)

// ZCReqWearEquipAck is ZC_REQ_WEAR_EQUIP_ACK (0x0999, 11 bytes) at
// PACKETVER_MAIN_NUM >= 20121205 (src/map/packets_struct.hpp:1269-1276): int16
// index, uint32 wearLocation, uint16 wItemSpriteNumber, uint8 result.
// clif_equipitemack writes the client index and the item's view sprite only
// when the slot is EQP_VISIBLE.
type ZCReqWearEquipAck struct {
	Index    uint16
	Location uint32
	Sprite   uint16
	Result   uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCReqWearEquipAck) Encode() ([]byte, error) {
	body := make([]byte, 9)
	binary.LittleEndian.PutUint16(body[0:], p.Index)
	binary.LittleEndian.PutUint32(body[2:], p.Location)
	binary.LittleEndian.PutUint16(body[6:], p.Sprite)
	body[8] = p.Result
	return EncodeFrame(HeaderZCReqWearEquipAck, body)
}

// ZCReqTakeoffEquipAck is ZC_REQ_TAKEOFF_EQUIP_ACK (0x099A, 9 bytes) at
// PACKETVER >= 20130000 (src/map/packets.hpp:1007-1013): uint16 opcode, uint16
// index, uint32 wearLocation, uint8 flag. clif_unequipitemack inverts success
// at clif.cpp:4343 for PACKETVER >= 20110824, so the wire flag is !ok — 0 when
// the item came off.
type ZCReqTakeoffEquipAck struct {
	Index    uint16
	Location uint32
	Failed   bool
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCReqTakeoffEquipAck) Encode() ([]byte, error) {
	body := make([]byte, 7)
	binary.LittleEndian.PutUint16(body[0:], p.Index)
	binary.LittleEndian.PutUint32(body[2:], p.Location)
	if p.Failed {
		body[6] = 1
	}
	return EncodeFrame(HeaderZCReqTakeoffEquipAck, body)
}

// ZCStatus is ZC_STATUS (0x00BD, 44 bytes), clif_initialstatus's stat window
// block (src/map/packets.hpp:909-939; sender src/map/clif.cpp:4120-4165):
// point u16, then for STR/AGI/VIT/INT/DEX/LUK a stored value and the status
// points the next one costs, then fourteen int16 — attPower, refiningPower,
// max/min matk, itemdef/plusdef, mdef/plusmdef, hit, flee, plusflee, crit,
// aspd, plusaspd.
type ZCStatus struct {
	Point uint16
	// Stats are the six stored values; Need is pc_need_status_point of one.
	Stats [6]uint8
	Need  [6]uint8
	// The derived block, in wire order.
	Attack   int16
	Refining int16
	MaxMatk  int16
	MinMatk  int16
	ItemDef  int16
	PlusDef  int16
	MDef     int16
	PlusMDef int16
	Hit      int16
	Flee     int16
	PlusFlee int16
	Crit     int16
	ASPD     int16
	PlusASPD int16
}

// StatusSize is sizeof(PACKET_ZC_STATUS) at PACKETVER 20250604.
const StatusSize = 44

// Encode writes the packet including its 2-byte opcode.
func (p ZCStatus) Encode() ([]byte, error) {
	body := make([]byte, StatusSize-2)
	binary.LittleEndian.PutUint16(body[0:], p.Point)
	for i := range 6 {
		body[2+2*i] = p.Stats[i]
		body[3+2*i] = p.Need[i]
	}
	derived := []int16{
		p.Attack, p.Refining, p.MaxMatk, p.MinMatk, p.ItemDef, p.PlusDef,
		p.MDef, p.PlusMDef, p.Hit, p.Flee, p.PlusFlee, p.Crit, p.ASPD, p.PlusASPD,
	}
	for i, v := range derived {
		binary.LittleEndian.PutUint16(body[14+2*i:], uint16(v)) //nolint:gosec // two's complement by design
	}
	return EncodeFrame(HeaderZCStatus, body)
}
