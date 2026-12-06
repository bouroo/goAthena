package protocol

// PacketVersion is the single client version this server speaks.
const PacketVersion = 20250604

// Fixed string sizes on the wire.
const (
	// NameLength is NAME_LENGTH: 23 bytes plus a NUL.
	NameLength = 24
	// MapNameLength is MAP_NAME_LENGTH: 11 bytes plus a NUL.
	MapNameLength = 12
	// MapNameLengthExt is MAP_NAME_LENGTH_EXT, the packed 16-byte map field.
	MapNameLengthExt = 16
	// WebAuthTokenLength is WEB_AUTH_TOKEN_LENGTH: 16 bytes plus a NUL.
	WebAuthTokenLength = 17
	// CharacterNameField is the CHARACTER_INFO name field width.
	CharacterNameField = 24
	// ExtensionField is the HC_ACCEPT_ENTER extension width.
	ExtensionField = 20
	// CharacterInfoSize is sizeof(CHARACTER_INFO) at this PACKETVER, verified
	// against the packed C struct.
	CharacterInfoSize = 175
)

// Opcodes used by the v1 flows. Every value was read from the PACKETVER
// 20250604 headers, not from a legacy table: several common opcodes were
// reassigned by later clients, so 0x0436 is FriendsListAdd at this version and
// CZ_ENTER is 0x0888.
const (
	// Login server, client to server.
	HeaderCALogin              uint16 = 0x0064
	HeaderCALogin2             uint16 = 0x01DD
	HeaderCALogin3             uint16 = 0x01FA
	HeaderCALogin4             uint16 = 0x027C
	HeaderCALoginPCBang        uint16 = 0x0277
	HeaderCALoginChannel       uint16 = 0x02B0
	HeaderCAConnectInfoChanged uint16 = 0x0200
	HeaderCAExeHashCheck       uint16 = 0x0204
	HeaderCAReqHash            uint16 = 0x01DB

	// Login server, server to client.
	HeaderACAckHash     uint16 = 0x01DC
	HeaderACAcceptLogin uint16 = 0x0AC4
	HeaderACRefuseLogin uint16 = 0x083E

	// Char server, client to server.
	HeaderCLReqConnect          uint16 = 0x0065
	HeaderCHSelectChar          uint16 = 0x0066
	HeaderCHMakeChar            uint16 = 0x0A39
	HeaderCHDeleteChar          uint16 = 0x01FB
	HeaderCHCharListReq         uint16 = 0x09A1
	HeaderCHReqIsValidName      uint16 = 0x028D
	HeaderCHReqChangeName       uint16 = 0x08FC
	HeaderCHReqChangeSlot       uint16 = 0x08D4
	HeaderCHSelectAccessibleMap uint16 = 0x0841
	HeaderPing                  uint16 = 0x0187

	// Char server, server to client.
	HeaderHCAcceptEnter    uint16 = 0x006B
	HeaderHCRefuseEnter    uint16 = 0x006C
	HeaderHCAcceptMakeChar uint16 = 0x0B6F
	HeaderHCRefuseMakeChar uint16 = 0x006E
	HeaderHCAcceptDelete   uint16 = 0x006F
	HeaderHCRefuseDelete   uint16 = 0x0070
	HeaderHCNotifyZoneSvr  uint16 = 0x0AC5
	HeaderHCAcceptEnter2   uint16 = 0x082D
	HeaderHCCharListNotify uint16 = 0x09A0
	HeaderHCBlockCharacter uint16 = 0x020D

	// Map server, client to server.
	HeaderCZEnter         uint16 = 0x0888
	HeaderCZRequestWalk   uint16 = 0x0881
	HeaderCZChangeDir     uint16 = 0x0897
	HeaderCZActionRequest uint16 = 0x088E
	HeaderCZTickSend      uint16 = 0x0363
	HeaderCZLoadEndAck    uint16 = 0x007D
	// HeaderCZRestart is the death/system menu answer (clif_parse_Restart,
	// src/map/clif.cpp:11859): type 0 respawns, type 1 goes to the character
	// list. It is one of the few client packets the fork keeps listening for
	// while the character is dead.
	HeaderCZRestart uint16 = 0x00B2

	// HeaderCZUseItem is CZ_USE_ITEM at this PACKETVER (0x0439, 8 bytes, the
	// inventory index at offset 2: clif_packetdb.hpp:1151,
	// `parseable_packet(0x0439,8,clif_parse_UseItem,2,4)`). 0x00A7, the
	// classic value, is registered earlier and overwritten by this block.
	HeaderCZUseItem uint16 = 0x0439
	// HeaderCZReqWearEquip is CZ_REQ_WEAR_EQUIP_V5 (0x0998, 8 bytes:
	// int16 opcode, uint16 index, uint32 position; packets.hpp:1503-1510).
	HeaderCZReqWearEquip uint16 = 0x0998
	// HeaderCZReqTakeoffEquip is CZ_REQ_TAKEOFF_EQUIP (0x00AB, 4 bytes:
	// int16 opcode, uint16 index; clif_packetdb.hpp:59).
	HeaderCZReqTakeoffEquip uint16 = 0x00AB

	// HeaderCZItemPickup asks for the floor item with this object id. The
	// opcode is the fork's last registration for clif_parse_TakeItem at
	// PACKETVER 20250604 (src/map/clif_packetdb.hpp:1631); 0x009F, the classic
	// value, belongs to clif_parse_UseItem here.
	HeaderCZItemPickup uint16 = 0x0933

	// Map server, server to client.
	HeaderZCAcceptEnter uint16 = 0x02EB
	// HeaderZCRefuseEnter is the fork's hand-rolled map-entry refusal: 0x006A,
	// 23 bytes, the error byte at offset 2 (clif_parse_WantToConnection,
	// src/map/clif.cpp:10688, packet(0x006a,23) in
	// src/map/clif_packetdb.hpp:16). rAthena never sends ZC_REFUSE_ENTER
	// 0x0074: clif_authrefuse exists at clif.cpp:782 with no call site, and
	// its codes mean mobile timeouts.
	HeaderZCRefuseEnter   uint16 = 0x006A
	HeaderZCNotifyMove    uint16 = 0x0087
	HeaderZCChangeDir     uint16 = 0x009C
	HeaderZCNotifyVanish  uint16 = 0x0080
	HeaderZCNpcAckMapMove uint16 = 0x0091
	HeaderSCNotifyBan     uint16 = 0x0081
	// HeaderZCLongLongParChange is the 64-bit status update, the only one
	// wide enough for experience (clif_longlongpar_change).
	HeaderZCLongLongParChange uint16 = 0x0ACB
	// HeaderZCNotifyTime answers CZ_TICK_SEND (clif_notify_time).
	HeaderZCNotifyTime uint16 = 0x007F
	// HeaderZCParChange is the 32-bit status update (clif_par_change).
	HeaderZCParChange uint16 = 0x00B0
	// HeaderZCLongParChange carries Zeny, which does not fit a
	// ZC_PAR_CHANGE count (clif_updatestatus, case SP_ZENY).
	HeaderZCLongParChange uint16 = 0x00B1
	// HeaderZCNotifyStandEntry is ZC_NOTIFY_STANDENTRY11 (packet_idle_unit),
	// a variable-length packet.
	HeaderZCNotifyStandEntry uint16 = 0x09FF
	// HeaderZCNotifyMoveEntry is ZC_NOTIFY_MOVEENTRY11 (packet_unit_walking),
	// the walking form of the same unit: clif_set_unit_walking sends it.
	HeaderZCNotifyMoveEntry uint16 = 0x09FD
	// HeaderZCNotifyAct carries the sit/stand and pickup animations
	// (clif_sitting, clif_standing and clif_takeitem).
	HeaderZCNotifyAct uint16 = 0x08C8
	// HeaderZCItemEntry is ZC_ITEM_ENTRY (0x9D, src/map/packets.hpp:2211):
	// an item on the floor, sent to one client at a time.
	HeaderZCItemEntry uint16 = 0x009D
	// HeaderZCItemFallEntry is ZC_ITEM_FALL_ENTRY (dropflooritemType,
	// 0xADD at PACKETVER >= 20180418, src/map/packets_struct.hpp:130): the
	// drop animation, sent to the whole area.
	HeaderZCItemFallEntry uint16 = 0x0ADD
	// HeaderZCItemDisappear is ZC_ITEM_DISAPPEAR (0xA1,
	// src/map/packets.hpp:612): removes a floor item from view.
	HeaderZCItemDisappear uint16 = 0x00A1
	// HeaderZCCoupleStatus is ZC_COUPLESTATUS (0x0141), the stat window's
	// base/plus pair (clif_couplestatus, src/map/clif.cpp:3611).
	HeaderZCCoupleStatus uint16 = 0x0141
	// HeaderZCItemPickupAck is ZC_ITEM_PICKUP_ACK (0xB41 at
	// PACKETVER_MAIN_NUM >= 20200916, src/map/packets_struct.hpp:583).
	HeaderZCItemPickupAck uint16 = 0x0B41
	// HeaderZCUseItemAck is ZC_USE_ITEM_ACK2 (0x01C8, useItemAckType at
	// PACKETVER >= 3, packets_struct.hpp:312): int16 opcode, int16 index,
	// uint32 itemId, uint32 AID, int16 amount, uint8 result = 15 bytes.
	HeaderZCUseItemAck uint16 = 0x01C8
	// HeaderZCReqWearEquipAck is ZC_REQ_WEAR_EQUIP_ACK at
	// PACKETVER_MAIN_NUM >= 20121205 (0x0999, packets_struct.hpp:1269-1276):
	// int16 opcode, uint16 index, uint32 wearLocation, uint16
	// wItemSpriteNumber, uint8 result = 11 bytes.
	HeaderZCReqWearEquipAck uint16 = 0x0999
	// HeaderZCReqTakeoffEquipAck is ZC_REQ_TAKEOFF_EQUIP_ACK at
	// PACKETVER >= 20130000 (0x099A, packets.hpp:1007-1013): uint16 opcode,
	// uint16 index, uint32 wearLocation, uint8 flag = 9 bytes. clif.cpp:4343
	// inverts the flag, so 0 means success on the wire.
	HeaderZCReqTakeoffEquipAck uint16 = 0x099A
	// HeaderZCStatus is ZC_STATUS (0x00BD, 44 bytes; packets.hpp:909-939):
	// the status window's stat, attack, defence, HIT/FLEE/CRIT and ASPD block.
	HeaderZCStatus uint16 = 0x00BD
)
