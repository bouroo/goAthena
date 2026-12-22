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
	HeaderHCAcceptEnter:         -1,
	HeaderHCRefuseEnter:         3,
	HeaderHCAcceptMakeChar:      2 + CharacterInfoSize, // 177
	HeaderHCRefuseMakeChar:      3,
	HeaderHCAcceptDelete:        2,
	HeaderHCRefuseDelete:        3,
	HeaderHCNotifyZoneSvr:       156,
	HeaderHCDeleteChar3Reserved: 14,
	HeaderHCDeleteChar3:         10,
	HeaderHCDeleteChar3Cancel:   10,
	HeaderHCAcceptEnter2:        29,
	HeaderHCCharListNotify:      6,
	HeaderHCBlockCharacter:      -1,
	HeaderHCAckCharInfoPerPage:  -1,
	HeaderHCAckIsValidName:      4,
	HeaderHCAckChangeName:       6,
	HeaderHCAckChangeSlot:       8,
	HeaderHCNotifyAccessibleMap: -1,

	// Map server.
	HeaderZCAcceptEnter:   13,
	HeaderZCRefuseEnter:   23,
	HeaderZCNotifyMove:    12,
	HeaderZCChangeDir:     9,
	HeaderZCNotifyVanish:  7,
	HeaderZCNpcAckMapMove: 22,
	// ZC_NPCACK_SERVERMOVE_DOMAIN: 2 opcode + 16 map + 2 x + 2 y + 4 ip +
	// 2 port + 128 domain = 156 (PACKET_ZC_NPCACK_SERVERMOVE,
	// src/map/packets.hpp:706-715, PACKETVER >= 20170315 arm).
	HeaderZCNpcAckServerMove: 156,
	HeaderSCNotifyBan:        3,
	HeaderZCNotifyTime:       6,
	HeaderZCParChange:        8,
	HeaderZCLongParChange:    8,
	// ZC_LONGLONGPAR_CHANGE is fixed: int16 opcode, uint16 varID, int64
	// amount. PACKETVER_MAIN_NUM >= 20170906 declares no length field.
	HeaderZCLongLongParChange: 12,
	HeaderZCNotifyAct:         34,
	// ZC_COUPLESTATUS is int16 opcode, uint32 statusType, int32 defaultStatus,
	// int32 plusStatus: 14 bytes (PACKET_ZC_COUPLESTATUS, sizeof 14,
	// src/map/packets_struct.hpp:390).
	HeaderZCCoupleStatus: 14,
	// ZC_NOTIFY_STANDENTRY11 and ZC_NOTIFY_MOVEENTRY11 carry their own
	// length: 108 and 114 bytes of the packed unit structs.
	HeaderZCNotifyStandEntry: -1,
	HeaderZCNotifyMoveEntry:  -1,
	HeaderZCItemEntry:        19,
	HeaderZCItemFallEntry:    24,
	HeaderZCItemDisappear:    6,
	HeaderZCItemPickupAck:    70,
	// ZC_STATUS is 44 bytes: 2 opcode + 2 point + 12 stat/need bytes + 14 i16.
	HeaderZCStatus: StatusSize,
	// ZC_NOTIFY_EFFECT is 10 bytes: 2 opcode + 4 aid + 4 effectId.
	HeaderZCNotifyEffect: 10,
	// ZC_USE_ITEM_ACK2 (15), ZC_REQ_WEAR_EQUIP_ACK (11) and
	// ZC_REQ_TAKEOFF_EQUIP_ACK (9), each measured with sizeof against the
	// fork's packed structs.
	HeaderZCUseItemAck:         15,
	HeaderZCReqWearEquipAck:    11,
	HeaderZCReqTakeoffEquipAck: 9,

	// M8: dialog, warp and storage. Sizes are sizeof of the fork's packed
	// structs at PACKETVER 20250604 (compiled probe).
	// ZC_SAY_DIALOG and ZC_MENU_LIST carry a uint16 length at @2 and the
	// message after the 4-byte header.
	HeaderZCSayDialog:   -1,
	HeaderZCWaitDialog:  6,
	HeaderZCMenuList:    -1,
	HeaderZCCloseDialog: 6,
	HeaderZCOpenEditDlg: 6,
	// The storage burst: an inventory-start frame per list, the rows, then
	// the end frame and the count line.
	HeaderZCInventoryStart:      -1,
	HeaderZCInventoryEnd:        4,
	HeaderZCItemListNormal:      -1,
	HeaderZCItemListEquip:       -1,
	HeaderZCStoreItemCount:      6,
	HeaderZCAddItemToStore:      58,
	HeaderZCDeleteItemFromStore: 8,
	HeaderZCCloseStore:          2,
	HeaderZCDeleteItemFromBody:  8,
}
