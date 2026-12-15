package protocol

import (
	"encoding/binary"
	"testing"
)

// TestM8OpcodesAgainstTheFork pins the M8 opcode values and sizes. The kafra
// trio is the correction that matters: the brief's 0x00F3/0x00F5/0x00F7 are
// overwritten by later blocks in clif_packetdb.hpp at PACKETVER 20250604, and
// the generator's last-wins rule resolves them to 0x08AC, 0x0874 and 0x0193.
func TestM8OpcodesAgainstTheFork(t *testing.T) {
	inbound := []struct {
		op   uint16
		want int
		why  string
	}{
		{HeaderCZContactNPC, 7, "CZ_CONTACTNPC, clif_packetdb.hpp:45"},
		{HeaderCZSelectMenu, 7, "CZ_SELECT_MENU, clif_packetdb.hpp:62"},
		{HeaderCZNextDialog, 6, "CZ_NEXT_DIALOG, clif_packetdb.hpp:63"},
		{HeaderCZInputEditDlg, 10, "CZ_INPUT_EDITDLG, clif_packetdb.hpp:128"},
		{HeaderCZCloseDialog, 6, "CZ_CLOSE_DIALOG, clif_packetdb.hpp:130"},
		{HeaderCZMoveToStorage, 8, "CZ_MOVE_ITEM_FROM_BODY_TO_STORE, clif_packetdb.hpp:1626"},
		{HeaderCZMoveFromStorage, 8, "CZ_MOVE_ITEM_FROM_STORE_TO_BODY, clif_packetdb.hpp:1618"},
		{HeaderCZCloseStorage, 2, "CZ_CLOSE_STORE, clif_packetdb.hpp:503"},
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
		{HeaderZCSayDialog, -1, "ZC_SAY_DIALOG, packets_struct.hpp:5486"},
		{HeaderZCWaitDialog, 6, "ZC_WAIT_DIALOG, packets_struct.hpp:5513"},
		{HeaderZCMenuList, -1, "ZC_MENU_LIST, packets.hpp:761"},
		{HeaderZCCloseDialog, 6, "ZC_CLOSE_DIALOG, packets.hpp:755"},
		{HeaderZCOpenEditDlg, 6, "ZC_OPEN_EDITDLG, packets.hpp:769"},
		{HeaderZCInventoryStart, -1, "ZC_INVENTORY_START, packets_struct.hpp:1219"},
		{HeaderZCInventoryEnd, 4, "ZC_INVENTORY_END, packets_struct.hpp:1236"},
		{HeaderZCItemListNormal, -1, "inventorylistnormalType == storageListNormalType 0x0B09, packets_struct.hpp:138, :168"},
		{HeaderZCItemListEquip, -1, "inventorylistequipType == storageListEquipType 0x0B39, packets_struct.hpp:149, :175"},
		{HeaderZCStoreItemCount, 6, "ZC_NOTIFY_STOREITEM_COUNTINFO, packets.hpp:1044"},
		{HeaderZCAddItemToStore, 58, "ZC_ADD_ITEM_TO_STORE 0x0B44, packets_struct.hpp:2367"},
		{HeaderZCDeleteItemFromStore, 8, "ZC_DELETE_ITEM_FROM_STORE, packets.hpp:1037"},
		{HeaderZCCloseStore, 2, "ZC_CLOSE_STORE, packets.hpp:1032"},
		{HeaderZCDeleteItemFromBody, 8, "ZC_DELETE_ITEM_FROM_BODY, packets.hpp:825"},
	}
	for _, c := range outbound {
		if got := outgoingLengths[c.op]; got != c.want {
			t.Fatalf("%s: 0x%04X length = %d, want %d", c.why, c.op, got, c.want)
		}
	}
}

// TestZCSayDialogLayout pins the message offset: clif_scriptmes writes
// `sizeof(struct) + strlen + 1`, and the struct is 8 bytes, so the text starts
// at wire offset 8 and the length field covers the terminator.
func TestZCSayDialogLayout(t *testing.T) {
	pkt, err := ZCSayDialog{NPCID: 0x01020304, Message: "hi"}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(pkt) != 8+2+1 {
		t.Fatalf("len = %d, want 11 (8 header + 2 text + NUL)", len(pkt))
	}
	if got := binary.LittleEndian.Uint16(pkt[2:]); got != 11 {
		t.Fatalf("declared length = %d, want 11", got)
	}
	if got := binary.LittleEndian.Uint32(pkt[4:]); got != 0x01020304 {
		t.Fatalf("npc id = 0x%X", got)
	}
	if got := string(pkt[8:10]); got != "hi" || pkt[10] != 0 {
		t.Fatalf("message = %q / %d, want \"hi\" then NUL", got, pkt[10])
	}
}

// TestZCMenuListIsColonSeparated pins that the entries travel joined by ':' in
// one string, which is what the client splits on.
func TestZCMenuListIsColonSeparated(t *testing.T) {
	pkt, err := ZCMenuList{NPCID: 7, Menu: "Yes:No"}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if got := cString(pkt[8:]); got != "Yes:No" {
		t.Fatalf("menu = %q, want Yes:No", got)
	}
}

// TestItemListRowLayouts pins the two row widths and the offsets the lists
// carry: NORMALITEM_INFO 34 and EQUIPITEM_INFO 68 bytes, measured with sizeof
// against the fork's packed structs (packets_struct.hpp:418, :457).
//
//nolint:gocyclo // one assertion per wire field; splitting hides the layout
func TestItemListRowLayouts(t *testing.T) {
	normal, err := ZCItemListNormal{InvType: InvTypeStorage, Items: []ItemRow{
		{Index: 1, ItemID: 501, Type: 0, Amount: 10, Identified: 1, WearState: 0x10},
	}}.Encode()
	if err != nil {
		t.Fatalf("normal Encode: %v", err)
	}
	if want := 4 + 1 + NormalItemInfoSize; len(normal) != want {
		t.Fatalf("normal list = %d bytes, want %d", len(normal), want)
	}
	if got := binary.LittleEndian.Uint16(normal[2:]); got != uint16(len(normal)) {
		t.Fatalf("declared length = %d, want %d", got, len(normal))
	}
	if normal[4] != InvTypeStorage {
		t.Fatalf("invType = %d, want %d", normal[4], InvTypeStorage)
	}
	if got := binary.LittleEndian.Uint16(normal[5:]); got != 1 {
		t.Fatalf("row index = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(normal[7:]); got != 501 {
		t.Fatalf("row item = %d, want 501", got)
	}
	if got := binary.LittleEndian.Uint16(normal[12:]); got != 10 {
		t.Fatalf("row amount = %d, want 10", got)
	}
	// WearState@9 is the item's own equip mask (clif_item_normal).
	if got := binary.LittleEndian.Uint32(normal[14:]); got != 0x10 {
		t.Fatalf("row wear state = 0x%X, want 0x10", got)
	}
	if got := normal[38]; got != 1 {
		t.Fatalf("row identified flag = %d, want 1", got)
	}

	equip, err := ZCItemListEquip{InvType: InvTypeInventory, Items: []ItemRow{
		{Index: 2, ItemID: 1201, Type: 5, Amount: 1, Identified: 1, Location: 2, WearState: 2, Sprite: 9},
	}}.Encode()
	if err != nil {
		t.Fatalf("equip Encode: %v", err)
	}
	if want := 4 + 1 + EquipItemInfoSize; len(equip) != want {
		t.Fatalf("equip list = %d bytes, want %d", len(equip), want)
	}
	if got := binary.LittleEndian.Uint16(equip[0:]); got != 0x0B39 {
		t.Fatalf("equip list opcode = 0x%04X, want 0x0B39 (inventorylistequipType)", got)
	}
	// location@7, WearState@11, wItemSpriteNumber@37, refine@65, flag@67.
	if got := binary.LittleEndian.Uint32(equip[12:]); got != 2 {
		t.Fatalf("row location = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint32(equip[16:]); got != 2 {
		t.Fatalf("row wear state = %d, want 2", got)
	}
	if got := binary.LittleEndian.Uint16(equip[42:]); got != 9 {
		t.Fatalf("row sprite = %d, want 9", got)
	}
	if got := equip[72]; got != 1 {
		t.Fatalf("row identified flag = %d, want 1", got)
	}
}

// TestZCAddItemToStoreLayout pins the 58-byte row offsets.
func TestZCAddItemToStoreLayout(t *testing.T) {
	pkt, err := ZCAddItemToStore{
		Index: 1, Amount: 10, ItemID: 501, Type: 0, Identified: 1, Damaged: 0, Refine: 0,
	}.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if len(pkt) != 58 {
		t.Fatalf("len = %d, want 58", len(pkt))
	}
	if got := binary.LittleEndian.Uint16(pkt[2:]); got != 1 {
		t.Fatalf("index = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(pkt[4:]); got != 10 {
		t.Fatalf("amount = %d, want 10", got)
	}
	if got := binary.LittleEndian.Uint32(pkt[8:]); got != 501 {
		t.Fatalf("item = %d, want 501", got)
	}
	if pkt[13] != 1 {
		t.Fatalf("identified = %d, want 1", pkt[13])
	}
}

// TestDecodeNpcPackets pins the three inbound shapes the dialog reads.
func TestDecodeNpcPackets(t *testing.T) {
	body := make([]byte, 5)
	binary.LittleEndian.PutUint32(body, 42)
	body[4] = 1
	if sel, err := DecodeCZSelectMenu(body); err != nil || sel.NPCID != 42 || sel.Choice != 1 {
		t.Fatalf("DecodeCZSelectMenu = %+v, %v", sel, err)
	}
	if contact, err := DecodeCZContactNPC(body); err != nil || contact.ID != 42 {
		t.Fatalf("DecodeCZContactNPC = %+v, %v", contact, err)
	}
	in := make([]byte, 8)
	binary.LittleEndian.PutUint32(in, 42)
	binary.LittleEndian.PutUint32(in[4:], 7)
	if got, err := DecodeCZInputEditDlg(in); err != nil || got.NPCID != 42 || got.Value != 7 {
		t.Fatalf("DecodeCZInputEditDlg = %+v, %v", got, err)
	}
	move := make([]byte, 6)
	binary.LittleEndian.PutUint16(move, 3)
	binary.LittleEndian.PutUint32(move[2:], 5)
	if got, err := DecodeCZStorageMove(move); err != nil || got.Index != 3 || got.Amount != 5 {
		t.Fatalf("DecodeCZStorageMove = %+v, %v", got, err)
	}
	if _, err := DecodeCZSelectMenu([]byte{1}); err == nil {
		t.Fatal("DecodeCZSelectMenu: want an error for a 1-byte body")
	}
}
