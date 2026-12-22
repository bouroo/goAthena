package protocol

// Table selects which inbound opcode space applies. rAthena keeps three
// separate client-packet databases — one per server role — and the same opcode
// number means different things (or nothing) in each, so framing cannot be
// decoded without knowing the role.
type Table int

// The three inbound tables.
const (
	TableLogin Table = iota
	TableChar
	TableMap
)

// loginInboundLengths is the login server's client-packet table
// (LoginPacketDatabase in src/login/loginclif.cpp), with wire lengths from
// sizeof of the packed structs at PACKETVER 20250604.
var loginInboundLengths = map[uint16]int{
	HeaderCALogin:              55,
	HeaderCALogin2:             47,
	HeaderCAReqHash:            2,
	HeaderCAConnectInfoChanged: 26,
	HeaderCAExeHashCheck:       18,
	HeaderCALoginPCBang:        84,
	HeaderCALoginChannel:       85,
	HeaderCALogin3:             48,
	HeaderCALogin4:             60,
}

// charInboundLengths is the char server's client-packet table
// (CharPacketDatabase in src/char/char_clif.cpp).
var charInboundLengths = map[uint16]int{
	HeaderCLReqConnect:          17,
	HeaderCHSelectChar:          3,
	HeaderCHMakeChar:            36,
	HeaderCHDeleteChar:          56,
	HeaderCHCharListReq:         2,
	HeaderCHReqIsValidName:      34,
	HeaderCHReqChangeName:       30,
	HeaderCHReqChangeSlot:       8,
	HeaderCHSelectAccessibleMap: 4,
	HeaderCHDeleteChar3Reserved: 6,
	HeaderCHDeleteChar3:         12,
	HeaderCHDeleteChar3Cancel:   6,
	HeaderPing:                  6,
}

// Inbound returns the opcode table for a role. A nil table (an out-of-range
// Table value) rejects every opcode rather than framing blindly.
func Inbound(t Table) map[uint16]int {
	switch t {
	case TableLogin:
		return loginInboundLengths
	case TableChar:
		return charInboundLengths
	case TableMap:
		return mapInboundLengths
	}
	return nil
}
