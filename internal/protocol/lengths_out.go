package protocol

// outgoingLengths is the server-to-client side of the opcode space. rAthena's
// client packet database (clif_packetdb.hpp) only lists packets the client
// sends, so these lengths are read from the packed structs the map, char and
// login servers write (sizeof at PACKETVER 20250604), not from that table.
// -1 marks a variable-length packet that carries its own uint16 length.
var outgoingLengths = map[uint16]int{
	// Login server.
	HeaderACAcceptLogin: -1,
	HeaderACRefuseLogin: 26,
	HeaderACAckHash:     -1,

	// Char server.
	HeaderHCAcceptEnter:    -1,
	HeaderHCRefuseEnter:    3,
	HeaderHCAcceptMakeChar: 2 + CharacterInfoSize, // 177
	HeaderHCRefuseMakeChar: 3,
	HeaderHCAcceptDelete:   2,
	HeaderHCRefuseDelete:   3,
	HeaderHCNotifyZoneSvr:  156,
	HeaderHCAcceptEnter2:   29,
	HeaderHCCharListNotify: 6,
	HeaderHCBlockCharacter: -1,

	// Map server.
	HeaderZCAcceptEnter:   13,
	HeaderZCRefuseEnter:   3,
	HeaderZCNotifyMove:    12,
	HeaderZCChangeDir:     9,
	HeaderZCNotifyVanish:  7,
	HeaderZCNpcAckMapMove: 22,
	HeaderSCNotifyBan:     3,
	HeaderZCNotifyTime:    6,
	HeaderZCParChange:     8,
	HeaderZCLongParChange: 8,
	// ZC_LONGLONGPAR_CHANGE is fixed: int16 opcode, uint16 varID, int64
	// amount. PACKETVER_MAIN_NUM >= 20170906 declares no length field.
	HeaderZCLongLongParChange: 12,
	HeaderZCNotifyAct:         34,
	// ZC_NOTIFY_STANDENTRY11 carries its own length. Its body is the packed
	// packet_idle_unit, 108 bytes of fixed fields plus name[24].
	HeaderZCNotifyStandEntry: -1,
}
