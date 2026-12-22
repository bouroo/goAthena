package world

import (
	"github.com/bouroo/goAthena/internal/data"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is the item list half of the map role: the inventory and
// equipment panes the client draws from the load-end burst and from the kafra
// window. The fork builds both from one helper each (clif_inventorylist and
// clif_storagelist, src/map/clif.cpp:3062 and :3159): clif_item_normal fills a
// NORMALITEM_INFO row for a stackable item, clif_item_equip an EQUIPITEM_INFO
// row for the rest.

// eqpVisible is EQP_VISIBLE at PACKETVER >= 20110111: the slots whose sprite
// the client draws from wItemSpriteNumber (src/map/pc.hpp:1152).
const eqpVisible uint32 = 0x000001 | 0x000100 | 0x000200 | 0x000004 | 0x000400 | 0x000800 | 0x001000 | 0x002000

// sendInventoryList is clif_inventorylist as clif_parse_LoadEndAck calls it: the
// inventory-start frame, the stackable rows, the equippable rows and the end
// frame, all with INVTYPE_INVENTORY, sent to the entering client before the
// stand entry.
func (s *Server) sendInventoryList(sess *gonet.Session, rows []persistence.Item) error {
	pkts, err := itemListPackets(s.Items, protocol.InvTypeInventory, "", rows, invIndex(2))
	if err != nil {
		return err
	}
	for _, p := range pkts {
		if err := sess.Send(p); err != nil {
			return err
		}
	}
	return nil
}

// invIndex is client_index: the server slot (the slice position) + base, where
// base is 2 for the inventory and 1 for storage (client_index /
// client_storage_index, src/map/clif.cpp:122-136).
func invIndex(base int) func(int) uint16 {
	return func(i int) uint16 { return uint16(i + base) } //nolint:gosec // bounded by the container cap
}

// sendListPackets queues one framed list to e.
func (s *Shard) sendListPackets(e *entity, invType uint8, name string, rows []persistence.Item, indexOf func(int) uint16) {
	pkts, err := itemListPackets(s.items, invType, name, rows, indexOf)
	if err != nil {
		s.logger().Error("world: encode item list", "err", err)
		return
	}
	for _, p := range pkts {
		s.sendTo(e, p)
	}
}

// itemRow is one stored row as the list packets carry it: clif_item_normal and
// clif_item_equip in one, with the item database's type, its own equip mask as
// WearState/location, and the sprite only for a visible slot.
func itemRow(items *data.Items, row persistence.Item, clientIndex uint16) protocol.ItemRow {
	it := protocol.ItemRow{
		Index:  clientIndex,
		ItemID: row.NameID,
		Type:   3, // IT_ETC, itemtype()'s fallback for an unknown id
		Amount: row.Amount,
		// clif_item_* writes identify ? 1 : 0, and attribute as the damaged
		// bit.
		Identified: boolBit(row.Identify != 0),
		Damaged:    row.Attribute,
		WearState:  row.Equip,
		Refine:     row.Refine,
	}
	if items == nil {
		return it
	}
	item, ok := items.Get(row.NameID)
	if !ok {
		return it
	}
	it.Type = uint8(itemTypeOf(string(item.Type))) //nolint:gosec // itemtype() fits a byte
	it.Equippable = !itemStackable(item)
	// location is pc_equippoint, which is pc_equippoint_sub(item) in v1:
	// the item's own Equipment mask.
	it.Location = item.EquipMask()
	if it.Equippable && it.Location&eqpVisible != 0 {
		it.Sprite = item.View
	}
	return it
}

// itemListPackets builds the framed list: ZC_INVENTORY_START, then the
// stackable rows and the equippable rows, then ZC_INVENTORY_END. An empty
// container still gets its start and end frames, which is what
// clif_inventorylist does.
func itemListPackets(items *data.Items, invType uint8, name string, rows []persistence.Item, indexOf func(int) uint16) ([][]byte, error) {
	start, err := protocol.ZCInventoryStart{InvType: invType, Name: name}.Encode()
	if err != nil {
		return nil, err
	}
	out := [][]byte{start}
	var normal, equip []protocol.ItemRow
	for i, row := range rows {
		if row.NameID == 0 || row.Amount == 0 {
			continue
		}
		it := itemRow(items, row, indexOf(i))
		if it.Equippable {
			equip = append(equip, it)
		} else {
			normal = append(normal, it)
		}
	}
	if len(normal) > 0 {
		b, err := protocol.ZCItemListNormal{InvType: invType, Items: normal}.Encode()
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	if len(equip) > 0 {
		b, err := protocol.ZCItemListEquip{InvType: invType, Items: equip}.Encode()
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	end, err := protocol.ZCInventoryEnd{InvType: invType}.Encode()
	if err != nil {
		return nil, err
	}
	return append(out, end), nil
}

// itemStackable is itemdb_isstackable2 (src/map/itemdb.cpp:4934): weapons,
// armor, pet eggs, pet armor, shadow gear and charms take one row each,
// everything else stacks.
func itemStackable(it data.Item) bool {
	switch string(it.Type) {
	case string(data.ItemTypeWeapon), string(data.ItemTypeArmor),
		"PetEgg", "PetArmor", "ShadowGear", "Charm":
		return false
	}
	return true
}
