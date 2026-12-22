package protocol

import (
	"encoding/binary"
	"errors"
)

// This file holds the M8 wire layouts: the NPC dialog, the kafra storage list
// and its per-item add/remove answers, and the inbound kafra requests. Every
// offset was read out of the fork's packed structs at PACKETVER 20250604
// (compiled offsetof/sizeof probe), not transcribed from a legacy table.

// CZContactNPC is CZ_CONTACTNPC (0x0090): the AID of the clicked NPC and a
// type byte the fork ignores (packets_struct.hpp:5412).
type CZContactNPC struct {
	ID   uint32
	Type uint8
}

// DecodeCZContactNPC parses the body after the opcode.
func DecodeCZContactNPC(body []byte) (CZContactNPC, error) {
	if len(body) != 5 {
		return CZContactNPC{}, errors.New("protocol: CZ_CONTACTNPC body must be 5 bytes")
	}
	return CZContactNPC{ID: binary.LittleEndian.Uint32(body), Type: body[4]}, nil
}

// CZSelectMenu is CZ_SELECT_MENU (0x00B8): the NPC's id and the choice byte.
// The choice is 1-based and 0xFF is the cancel button
// (clif_parse_NpcSelectMenu, src/map/clif.cpp:13339).
type CZSelectMenu struct {
	NPCID  uint32
	Choice uint8
}

// DecodeCZSelectMenu parses the body after the opcode.
func DecodeCZSelectMenu(body []byte) (CZSelectMenu, error) {
	if len(body) != 5 {
		return CZSelectMenu{}, errors.New("protocol: CZ_SELECT_MENU body must be 5 bytes")
	}
	return CZSelectMenu{NPCID: binary.LittleEndian.Uint32(body), Choice: body[4]}, nil
}

// CZNPCID is the body of CZ_NEXT_DIALOG (0x00B9), CZ_CLOSE_DIALOG (0x0146)
// and CZ_CLOSE_STORE (0x0193, which carries no body at all: see
// DecodeCZNPCOrEmpty).
type CZNPCID struct{ NPCID uint32 }

// DecodeCZNPCID parses a 4-byte NPC id body.
func DecodeCZNPCID(body []byte) (CZNPCID, error) {
	if len(body) != 4 {
		return CZNPCID{}, errors.New("protocol: this packet's body must be 4 bytes")
	}
	return CZNPCID{NPCID: binary.LittleEndian.Uint32(body)}, nil
}

// CZInputEditDlg is CZ_INPUT_EDITDLG (0x0143): the NPC's id and the number the
// client typed (packets_struct.hpp, PACKET_CZ_INPUT_EDITDLG).
type CZInputEditDlg struct {
	NPCID uint32
	Value int32
}

// DecodeCZInputEditDlg parses the body after the opcode.
func DecodeCZInputEditDlg(body []byte) (CZInputEditDlg, error) {
	if len(body) != 8 {
		return CZInputEditDlg{}, errors.New("protocol: CZ_INPUT_EDITDLG body must be 8 bytes")
	}
	return CZInputEditDlg{
		NPCID: binary.LittleEndian.Uint32(body),
		Value: int32(binary.LittleEndian.Uint32(body[4:])), //nolint:gosec // signed by design
	}, nil
}

// CZStorageMove is CZ_MOVE_ITEM_FROM_BODY_TO_STORE (0x08AC) and
// CZ_MOVE_ITEM_FROM_STORE_TO_BODY (0x0874): the client's item index and the
// amount, both at the same offsets for the two directions
// (clif_parse_MoveToKafra / clif_parse_MoveFromKafra, src/map/clif.cpp:13638).
//
// The index bases differ: to-store is an inventory index (server slot + 2) and
// from-store a storage index (server slot + 1), which the caller converts.
type CZStorageMove struct {
	Index  uint16
	Amount int32
}

// DecodeCZStorageMove parses a kafra move body.
func DecodeCZStorageMove(body []byte) (CZStorageMove, error) {
	if len(body) != 6 {
		return CZStorageMove{}, errors.New("protocol: kafra move body must be 6 bytes")
	}
	return CZStorageMove{
		Index:  binary.LittleEndian.Uint16(body),
		Amount: int32(binary.LittleEndian.Uint32(body[2:])), //nolint:gosec // signed by design
	}, nil
}

// ZCSayDialog is ZC_SAY_DIALOG (0x00B4): the NPC's id then the message, NUL
// terminated. The fork's clif_scriptmes writes `sizeof(struct) + strlen + 1`,
// so the length field already covers the terminator and the message starts at
// offset 8 of the whole packet (body offset 4).
type ZCSayDialog struct {
	NPCID   uint32
	Message string
}

// Encode writes the packet including the opcode and the length prefix.
func (p ZCSayDialog) Encode() ([]byte, error) { return p.encode() }

func (p ZCSayDialog) encode() ([]byte, error) {
	body := make([]byte, 4+len(p.Message)+1)
	binary.LittleEndian.PutUint32(body, p.NPCID)
	copy(body[4:], p.Message)
	return EncodeFrame(HeaderZCSayDialog, body)
}

// ZCMenuList is ZC_MENU_LIST (0x00B7): the NPC's id then the entries joined by
// ':' (clif_scriptmenu builds the string from the script's argument list).
type ZCMenuList struct {
	NPCID uint32
	Menu  string
}

// Encode writes the packet including the opcode and the length prefix.
func (p ZCMenuList) Encode() ([]byte, error) {
	body := make([]byte, 4+len(p.Menu)+1)
	binary.LittleEndian.PutUint32(body, p.NPCID)
	copy(body[4:], p.Menu)
	return EncodeFrame(HeaderZCMenuList, body)
}

// ZCDialogButton is the shared 6-byte body of ZC_WAIT_DIALOG (0x00B5),
// ZC_CLOSE_DIALOG (0x00B6) and ZC_OPEN_EDITDLG (0x0142): opcode then the NPC's
// id (packets_struct.hpp:5513, packets.hpp:755, :769).
type ZCDialogButton struct {
	Header uint16
	NPCID  uint32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCDialogButton) Encode() ([]byte, error) {
	out := make([]byte, 6)
	putOpcode(out, p.Header)
	binary.LittleEndian.PutUint32(out[2:], p.NPCID)
	return out, nil
}

// ZCInventoryStart is ZC_INVENTORY_START (0x0B08): the list's type byte and its
// display name. clif_inventoryStart writes a 5-byte header plus the name and
// its terminator, and puts the total length at offset 2.
type ZCInventoryStart struct {
	InvType uint8
	Name    string
}

// Encode writes the packet including the opcode and the length prefix.
func (p ZCInventoryStart) Encode() ([]byte, error) {
	// EncodeFrame puts the length prefix in, so body[0] lands at the struct's
	// invType@4 and the name at @5 (clif_inventoryStart, clif.cpp:3020).
	body := make([]byte, 1+len(p.Name)+1)
	body[0] = p.InvType
	copy(body[1:], p.Name)
	return EncodeFrame(HeaderZCInventoryStart, body)
}

// Inventory types (e_inventory_type, src/map/clif.cpp:99): the same byte rides
// ZC_INVENTORY_START, the list packets and ZC_INVENTORY_END.
const (
	// InvTypeInventory is INVTYPE_INVENTORY.
	InvTypeInventory uint8 = 0
	// InvTypeStorage is INVTYPE_STORAGE, the kafra window.
	InvTypeStorage uint8 = 2
)

// ZCInventoryEnd closes a list (0x0B0B, 4 bytes: type then a zero flag).
type ZCInventoryEnd struct{ InvType uint8 }

// Encode writes the packet including its 2-byte opcode.
func (p ZCInventoryEnd) Encode() ([]byte, error) {
	out := make([]byte, 4)
	putOpcode(out, HeaderZCInventoryEnd)
	out[2] = p.InvType
	return out, nil
}

// ItemRow is one item as the list packets carry it. The wire uses two different
// row shapes: NORMALITEM_INFO for stackable items and EQUIPITEM_INFO for the
// rest (itemdb_isstackable2, src/map/itemdb.cpp:4934: weapon, armor, pet egg,
// pet armor, shadow gear and charm are not stackable).
type ItemRow struct {
	// Index is the client's slot: client_index is the server's inventory slot
	// + 2, client_storage_index the server's storage slot + 1
	// (src/map/clif.cpp:122-136).
	Index      uint16
	ItemID     uint32
	Type       uint8
	Amount     uint16
	Identified uint8
	Damaged    uint8
	// WearState is the item's own `id->equip` mask, the slots the database
	// says it may occupy (clif_item_normal/clif_item_equip's `p->WearState`).
	WearState uint32
	// Location is EQUIPITEM_INFO's `location`, which clif_inventorylist
	// fills from pc_equippoint: the slots this character may wear it in.
	Location uint32
	// Sprite is wItemSpriteNumber, the item's View when its mask intersects
	// EQP_VISIBLE (clif_item_equip).
	Sprite uint16
	Refine uint8
	// Equippable selects the EQUIPITEM_INFO row.
	Equippable bool
}

// Row sizes of the two item row types at PACKETVER 20250604 (compiled sizeof).
const (
	NormalItemInfoSize = 34
	EquipItemInfoSize  = 68
)

// ZCItemListNormal is inventorylistnormalType == storageListNormalType
// (0x0B09): one variable-length packet of stackable rows.
type ZCItemListNormal struct {
	InvType uint8
	Items   []ItemRow
}

// Encode writes the packet including the opcode and the length prefix.
func (p ZCItemListNormal) Encode() ([]byte, error) {
	body := make([]byte, 1+NormalItemInfoSize*len(p.Items))
	body[0] = p.InvType
	for i, it := range p.Items {
		row := body[1+i*NormalItemInfoSize:]
		binary.LittleEndian.PutUint16(row, it.Index)
		binary.LittleEndian.PutUint32(row[2:], it.ItemID)
		row[6] = it.Type
		binary.LittleEndian.PutUint16(row[7:], it.Amount)
		binary.LittleEndian.PutUint32(row[9:], it.WearState)
		// The card slots@13 and HireExpireDate@29 stay zero: v1 carries no
		// cards and rents nothing.
		row[33] = it.Identified // Flag: IsIdentified bit
	}
	return EncodeFrame(HeaderZCItemListNormal, body)
}

// ZCItemListEquip is inventorylistequipType == storageListEquipType (0x0B39 at
// PACKETVER_MAIN_NUM >= 20200916): one variable-length packet of equippable
// rows.
type ZCItemListEquip struct {
	InvType uint8
	Items   []ItemRow
}

// Encode writes the packet including the opcode and the length prefix.
func (p ZCItemListEquip) Encode() ([]byte, error) {
	body := make([]byte, 1+EquipItemInfoSize*len(p.Items))
	body[0] = p.InvType
	for i, it := range p.Items {
		row := body[1+i*EquipItemInfoSize:]
		binary.LittleEndian.PutUint16(row, it.Index)
		binary.LittleEndian.PutUint32(row[2:], it.ItemID)
		row[6] = it.Type
		binary.LittleEndian.PutUint32(row[7:], it.Location)
		binary.LittleEndian.PutUint32(row[11:], it.WearState)
		// The card slots@15, HireExpireDate@31 and bindOnEquipType@35 stay
		// zero; wItemSpriteNumber@37 is the visible slot's sprite.
		binary.LittleEndian.PutUint16(row[37:], it.Sprite)
		// option_count@39 is 0: v1 has no random options.
		row[65] = it.Refine
		row[67] = it.Identified // Flag: IsIdentified bit
	}
	return EncodeFrame(HeaderZCItemListEquip, body)
}

// ZCStoreItemCount is ZC_NOTIFY_STOREITEM_COUNTINFO (0x00F2): the used slots
// and the capacity, which the window draws as "n/max".
type ZCStoreItemCount struct {
	Amount uint16
	Max    uint16
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCStoreItemCount) Encode() ([]byte, error) {
	out := make([]byte, 6)
	putOpcode(out, HeaderZCStoreItemCount)
	binary.LittleEndian.PutUint16(out[2:], p.Amount)
	binary.LittleEndian.PutUint16(out[4:], p.Max)
	return out, nil
}

// ZCAddItemToStore is ZC_ADD_ITEM_TO_STORE (0x0B44): one row appeared in
// storage. Offsets: index@2 amount@4 itemId@8 itemType@12 identified@13
// damaged@14 cards@15 (4x u32) options@31 (5 x 5) refine@56 grade@57.
type ZCAddItemToStore struct {
	Index      uint16
	Amount     int32
	ItemID     uint32
	Type       uint8
	Identified uint8
	Damaged    uint8
	Refine     uint8
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCAddItemToStore) Encode() ([]byte, error) {
	out := make([]byte, 58)
	putOpcode(out, HeaderZCAddItemToStore)
	binary.LittleEndian.PutUint16(out[2:], p.Index)
	binary.LittleEndian.PutUint32(out[4:], uint32(p.Amount)) //nolint:gosec // signed by design
	binary.LittleEndian.PutUint32(out[8:], p.ItemID)
	out[12], out[13], out[14] = p.Type, p.Identified, p.Damaged
	out[56] = p.Refine
	return out, nil
}

// ZCDeleteItemFromStore is ZC_DELETE_ITEM_FROM_STORE (0x00F6): a storage row
// shrank or vanished.
type ZCDeleteItemFromStore struct {
	Index  uint16
	Amount int32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCDeleteItemFromStore) Encode() ([]byte, error) {
	out := make([]byte, 8)
	putOpcode(out, HeaderZCDeleteItemFromStore)
	binary.LittleEndian.PutUint16(out[2:], p.Index)
	binary.LittleEndian.PutUint32(out[4:], uint32(p.Amount)) //nolint:gosec // signed by design
	return out, nil
}

// ZCCloseStore is ZC_CLOSE_STORE (0x00F8): the window closes.
type ZCCloseStore struct{}

// Encode writes the packet including its 2-byte opcode.
func (ZCCloseStore) Encode() ([]byte, error) {
	out := make([]byte, 2)
	putOpcode(out, HeaderZCCloseStore)
	return out, nil
}

// DeleteReasonStorage is ZC_DELETE_ITEM_FROM_BODY's "moved to storage" reason
// (clif_delitem's deleteType 4, src/map/clif.cpp:2907).
const DeleteReasonStorage int16 = 4

// ZCDeleteItemFromBody is 0x07FA: the inventory slot lost `count` items.
//
// The index is the client's inventory slot (server index + 2), the reason is
// the deleteType field.
type ZCDeleteItemFromBody struct {
	Reason int16
	Index  uint16
	Count  int16
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCDeleteItemFromBody) Encode() ([]byte, error) {
	out := make([]byte, 8)
	putOpcode(out, HeaderZCDeleteItemFromBody)
	binary.LittleEndian.PutUint16(out[2:], uint16(p.Reason)) //nolint:gosec // signed by design
	binary.LittleEndian.PutUint16(out[4:], p.Index)
	binary.LittleEndian.PutUint16(out[6:], uint16(p.Count)) //nolint:gosec // signed by design
	return out, nil
}

// e_notify_effect values the map role sends (src/map/clif.hpp:805-812).
const (
	// NotifyEffectBaseLevelUp is NOTIFYEFFECT_BASE_LEVEL_UP.
	NotifyEffectBaseLevelUp uint32 = 0
	// NotifyEffectJobLevelUp is NOTIFYEFFECT_JOB_LEVEL_UP.
	NotifyEffectJobLevelUp uint32 = 1
)

// ZCNotifyEffect is PACKET_ZC_NOTIFY_EFFECT (0x019B, 10 bytes: aid@2 and
// effectId@6; src/map/packets.hpp:1120-1125). clif_misceffect sends it with
// AREA, so the whole view sees the level-up sparkle.
type ZCNotifyEffect struct {
	AID      uint32
	EffectID uint32
}

// Encode writes the packet including its 2-byte opcode.
func (p ZCNotifyEffect) Encode() ([]byte, error) {
	out := make([]byte, 10)
	putOpcode(out, HeaderZCNotifyEffect)
	binary.LittleEndian.PutUint32(out[2:], p.AID)
	binary.LittleEndian.PutUint32(out[6:], p.EffectID)
	return out, nil
}
