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
	HeaderCHDeleteChar3Reserved uint16 = 0x0827
	HeaderCHDeleteChar3         uint16 = 0x0829
	HeaderCHDeleteChar3Cancel   uint16 = 0x082B
	HeaderPing                  uint16 = 0x0187

	// Char server, server to client.
	HeaderHCAcceptEnter         uint16 = 0x006B
	HeaderHCRefuseEnter         uint16 = 0x006C
	HeaderHCAcceptMakeChar      uint16 = 0x0B6F
	HeaderHCRefuseMakeChar      uint16 = 0x006E
	HeaderHCAcceptDelete        uint16 = 0x006F
	HeaderHCRefuseDelete        uint16 = 0x0070
	HeaderHCNotifyZoneSvr       uint16 = 0x0AC5
	HeaderHCDeleteChar3Reserved uint16 = 0x0828
	HeaderHCDeleteChar3         uint16 = 0x082A
	HeaderHCDeleteChar3Cancel   uint16 = 0x082C
	HeaderHCAcceptEnter2        uint16 = 0x082D
	HeaderHCCharListNotify      uint16 = 0x09A0
	HeaderHCBlockCharacter      uint16 = 0x020D
	// HeaderHCAckCharInfoPerPage is HC_ACK_CHARINFO_PER_PAGE at
	// PACKETVER_MAIN_NUM >= 20201007 (0x0B72, src/common/packets.hpp:602-607).
	HeaderHCAckCharInfoPerPage  uint16 = 0x0B72
	HeaderHCAckIsValidName      uint16 = 0x028E
	HeaderHCAckChangeName       uint16 = 0x08FD
	HeaderHCAckChangeSlot       uint16 = 0x0B70
	HeaderHCNotifyAccessibleMap uint16 = 0x0840

	// Map server, client to server.
	HeaderCZEnter              uint16 = 0x0888
	HeaderCZRequestWalk        uint16 = 0x0881
	HeaderCZChangeDir          uint16 = 0x0897
	HeaderCZActionRequest      uint16 = 0x088E
	HeaderCZTickSend           uint16 = 0x0363
	HeaderCZLoadEndAck         uint16 = 0x007D
	HeaderCZBlockingPlayCancel uint16 = 0x0447
	HeaderCZCashPointItemList  uint16 = 0x08C9
	HeaderCZPingLive           uint16 = 0x0B1C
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
	// HeaderZCNpcAckServerMove is ZC_NPCACK_SERVERMOVE_DOMAIN at PACKETVER
	// >= 20170315: 0x0AC7, 156 bytes (src/map/packets.hpp:706-715). The
	// pre-20170315 form is 0x0092 with no domain field; at 20250604 the
	// domain arm is the live one.
	HeaderZCNpcAckServerMove uint16 = 0x0AC7
	HeaderSCNotifyBan        uint16 = 0x0081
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
	// HeaderZCNotifyEffect is ZC_NOTIFY_EFFECT (0x019B, 10 bytes: aid u32,
	// effectId u32; src/map/packets.hpp:1120-1125), which clif_misceffect
	// sends to AREA for a level-up.
	HeaderZCNotifyEffect uint16 = 0x019B
	// --- M8: NPC dialog, kafra storage, warps ---

	// HeaderCZContactNPC is CZ_CONTACTNPC (0x0090, 7 bytes: int16 opcode,
	// uint32 AID, uint8 type; packets_struct.hpp:5412-5417), the click on an
	// NPC's object id.
	HeaderCZContactNPC uint16 = 0x0090
	// HeaderCZSelectMenu is CZ_SELECT_MENU (0x00B8, 7 bytes: uint32 npcID,
	// uint8 choice; clif_packetdb.hpp:62). The choice is 1-based and 255 is
	// the cancel button (clif_parse_NpcSelectMenu, clif.cpp:13339).
	HeaderCZSelectMenu uint16 = 0x00B8
	// HeaderCZNextDialog is CZ_NEXT_DIALOG (0x00B9, 6 bytes: uint32 npcID;
	// clif_packetdb.hpp:63).
	HeaderCZNextDialog uint16 = 0x00B9
	// HeaderCZInputEditDlg is CZ_INPUT_EDITDLG (0x0143, 10 bytes: uint32
	// npcID, int32 value; clif_packetdb.hpp:128).
	HeaderCZInputEditDlg uint16 = 0x0143
	// HeaderCZCloseDialog is CZ_CLOSE_DIALOG (0x0146, 6 bytes: uint32 npcID;
	// clif_packetdb.hpp:130).
	HeaderCZCloseDialog uint16 = 0x0146

	// HeaderCZMoveToStorage is CZ_MOVE_ITEM_FROM_BODY_TO_STORE at this
	// PACKETVER. The brief's 0x00F3 is registered as clif_parse_GlobalMessage
	// by a later block, and the generator's last-wins rule resolves the
	// opcode to 0x08AC (clif_packetdb.hpp:1626). 8 bytes: uint16 index,
	// int32 amount.
	HeaderCZMoveToStorage uint16 = 0x08AC
	// HeaderCZMoveFromStorage is CZ_MOVE_ITEM_FROM_STORE_TO_BODY at this
	// PACKETVER: 0x00F5 is clif_parse_TakeItem here and the last registration
	// is 0x0874 (clif_packetdb.hpp:1618). 8 bytes: uint16 index, int32 amount.
	HeaderCZMoveFromStorage uint16 = 0x0874
	// HeaderCZCloseStorage is CZ_CLOSE_STORE at this PACKETVER: 0x00F7 is
	// clif_parse_MoveFromKafra here and the close registration survives at
	// 0x0193 (clif_packetdb.hpp:503). 2 bytes: opcode only.
	HeaderCZCloseStorage uint16 = 0x0193

	// HeaderZCSayDialog is ZC_SAY_DIALOG (0x00B4, variable: uint32 npcID then
	// the message; clif_scriptmes, clif.cpp:2470-2481,
	// packets_struct.hpp:5486). The fork sends this, not 0x0972: PACKETVER
	// 20250604 is below the >= 20220504 branch that reassigns it.
	HeaderZCSayDialog uint16 = 0x00B4
	// HeaderZCWaitDialog is ZC_WAIT_DIALOG (0x00B5, 6 bytes: uint32 npcID;
	// packets_struct.hpp:5513, clif_scriptnext).
	HeaderZCWaitDialog uint16 = 0x00B5
	// HeaderZCMenuList is ZC_MENU_LIST (0x00B7, variable: uint32 npcID then
	// the colon-separated menu; packets.hpp:761-767, clif_scriptmenu
	// clif.cpp:2630).
	HeaderZCMenuList uint16 = 0x00B7
	// HeaderZCCloseDialog is ZC_CLOSE_DIALOG (0x00B6, 6 bytes: uint32 npcID;
	// packets.hpp:755-759, clif_scriptclose).
	HeaderZCCloseDialog uint16 = 0x00B6
	// HeaderZCOpenEditDlg is ZC_OPEN_EDITDLG (0x0142, 6 bytes: uint32 npcID;
	// packets.hpp:769-773, clif_scriptinput).
	HeaderZCOpenEditDlg uint16 = 0x0142

	// HeaderZCInventoryStart / HeaderZCInventoryEnd frame every inventory and
	// storage list at PACKETVER_MAIN_NUM >= 20181002 (clif_inventoryStart,
	// clif.cpp:3020; 0x0B08 and 0x0B0B).
	HeaderZCInventoryStart uint16 = 0x0B08
	HeaderZCInventoryEnd   uint16 = 0x0B0B
	// HeaderZCItemListNormal is inventorylistnormalType == storageListNormalType
	// at this PACKETVER: 0x0B09 (packets_struct.hpp:138, :168), variable length
	// with an invType byte and NORMALITEM_INFO rows.
	HeaderZCItemListNormal uint16 = 0x0B09
	// HeaderZCItemListEquip is inventorylistequipType == storageListEquipType
	// at PACKETVER_MAIN_NUM >= 20200916: 0x0B39 (packets_struct.hpp:149, :175),
	// EQUIPITEM_INFO rows. The earlier 0x0B0A (and 0x0B0A's storage twin) is
	// the 20181002..20200915 arm, not the live one.
	HeaderZCItemListEquip uint16 = 0x0B39
	// HeaderZCStoreItemCount is ZC_NOTIFY_STOREITEM_COUNTINFO (0x00F2,
	// 6 bytes: amount u16, max u16; packets.hpp:1044).
	HeaderZCStoreItemCount uint16 = 0x00F2
	// HeaderZCAddItemToStore is ZC_ADD_ITEM_TO_STORE at
	// PACKETVER_MAIN_NUM >= 20200916: 0x0B44, 58 bytes
	// (packets_struct.hpp:2367).
	HeaderZCAddItemToStore uint16 = 0x0B44
	// HeaderZCDeleteItemFromStore is ZC_DELETE_ITEM_FROM_STORE (0x00F6,
	// 8 bytes: index u16, amount u32; packets.hpp:1037).
	HeaderZCDeleteItemFromStore uint16 = 0x00F6
	// HeaderZCCloseStore is ZC_CLOSE_STORE (0x00F8, 2 bytes;
	// packets.hpp:1032).
	HeaderZCCloseStore uint16 = 0x00F8
	// HeaderZCDeleteItemFromBody is ZC_DELETE_ITEM_FROM_BODY (0x07FA,
	// 8 bytes: deleteType i16, index u16, count i16; packets.hpp:825),
	// which clif_delitem sends with reason 4 when an item moved to storage.
	HeaderZCDeleteItemFromBody uint16 = 0x07FA
)
