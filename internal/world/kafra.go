package world

import (
	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is the kafra window's shard half: putting an inventory stack into
// storage and taking one back out, with the fork's packet order and its
// account-scoped rows.
//
// The repository writes travel as closures, because the shard holds no
// database handle (the same rule the pickup path follows).

// storageStore is the account's kafra table, as closures.
type storageStore struct {
	// insert writes a kafra row and returns its id.
	insert func(it persistence.Item) (uint32, error)
	// insertInventory writes an inventory row and returns its id.
	insertInventory func(it persistence.Item) (uint32, error)
	// update rewrites one row's amount, in either table: the caller passes
	// the id it owns, and the two repositories are the same table pair.
	update func(id uint32, amount uint16, storage bool) error
	// remove deletes one row, from storage when storage is true.
	remove func(id uint32, storage bool) error
}

// MoveToStorage is CZ_MOVE_ITEM_FROM_BODY_TO_STORE: the client's inventory
// index (server index + 2) and an amount.
//
// The fork's order (storage_storageadd + storage_additem + pc_delitem,
// src/map/storage.cpp:334 and :229):
//
//	stackable row of the same identity in storage -> merge, else take a slot
//	ZC_ADD_ITEM_TO_STORE          (clif_storageitemadded)
//	ZC_DELETE_ITEM_FROM_BODY      (pc_delitem with LOG_TYPE_STORAGE = 4)
//	ZC_NOTIFY_STOREITEM_COUNTINFO (only when a new slot was used)
func (s *Shard) MoveToStorage(accountID uint32, clientIndex uint16, amount int32, store storageStore) {
	s.Post(func() {
		p, ok := s.storagePlayer(accountID)
		idx := int(clientIndex) - 2
		if !ok || !rowHolds(p.inv, idx, amount) {
			return
		}
		if !s.addToStorage(p, p.inv[idx], clientIndex, amount, store) {
			return
		}
	})
}

// addToStorage is the storage half of a move-to-storage: find the merge target
// or take a slot, write it, then send the two acks and the count.
func (s *Shard) addToStorage(p *entity, row persistence.Item, clientIndex uint16, amount int32, store storageStore) bool {
	target, fresh := -1, false
	if s.stackable(row.NameID) {
		for i := range p.storage {
			if sameItem(p.storage[i], row) {
				target = i
				break
			}
		}
	}
	slot := row
	if target >= 0 {
		slot = p.storage[target]
		if int(slot.Amount)+int(amount) > 0xFFFF {
			return false
		}
		if err := store.update(slot.ID, slot.Amount+uint16(amount), true); err != nil { //nolint:gosec // checked above
			s.logger().Error("world: storage update", "item", slot.NameID, "err", err)
			return false
		}
		slot.Amount += uint16(amount) //nolint:gosec // checked above
		p.storage[target] = slot
	} else {
		if len(p.storage) >= int(maxStorage) {
			return false
		}
		slot.OwnerID = p.id
		slot.Amount = uint16(amount) //nolint:gosec // bounded by the row's own amount
		slot.Equip = 0               // a stored item is not worn
		id, err := store.insert(slot)
		if err != nil {
			s.logger().Error("world: storage insert", "item", slot.NameID, "err", err)
			return false
		}
		slot.ID = id
		target, fresh = len(p.storage), true
		p.storage = append(p.storage, slot)
	}
	// storage_additem's packets first (the row, then the count when a new
	// slot was taken), then pc_delitem's: the inventory shrink, its weight
	// update, and only then the dialog packet storage_storageadd sends.
	it := itemRow(s.items, slot, uint16(target+1)) //nolint:gosec // bounded by maxStorage
	s.sendEncoded(p, protocol.ZCAddItemToStore{
		Index: it.Index, Amount: amount, ItemID: slot.NameID, Type: it.Type,
		Identified: it.Identified, Damaged: it.Damaged, Refine: it.Refine,
	})
	if fresh {
		s.sendStoreCount(p)
	}
	if !s.removeInventory(p, row, clientIndex, amount, store) {
		return false
	}
	// pc_delitem's own order (src/map/pc.cpp:6165): clif_delitem, then the
	// weight update.
	s.sendEncoded(p, protocol.ZCDeleteItemFromBody{
		Reason: protocol.DeleteReasonStorage, Index: clientIndex, Count: int16(amount), //nolint:gosec // bounded by the row
	})
	s.sendParChange(p, protocol.SPWeight, s.weightOf(p.inv))
	return true
}

// removeInventory takes `amount` out of a player's inventory row, deleting the
// row when it empties.
func (s *Shard) removeInventory(p *entity, row persistence.Item, clientIndex uint16, amount int32, store storageStore) bool {
	idx := int(clientIndex) - 2
	remain := row.Amount - uint16(amount) //nolint:gosec // amount is bounded by the row
	if remain == 0 {
		if err := store.remove(row.ID, false); err != nil {
			s.logger().Error("world: storage inventory delete", "item", row.NameID, "err", err)
			return false
		}
		p.inv = append(p.inv[:idx], p.inv[idx+1:]...)
	} else {
		if err := store.update(row.ID, remain, false); err != nil {
			s.logger().Error("world: storage inventory update", "item", row.NameID, "err", err)
			return false
		}
		p.inv[idx].Amount = remain
	}
	s.refreshStats(p)
	return true
}

// MoveFromStorage is CZ_MOVE_ITEM_FROM_STORE_TO_BODY: the client's storage
// index (server index + 1) and an amount.
//
// The fork's order (storage_storageget + pc_additem + storage_delitem,
// src/map/storage.cpp:367):
//
//	ZC_ITEM_PICKUP_ACK            (clif_additem, the new inventory row)
//	ZC_DELETE_ITEM_FROM_STORE     (clif_storageitemremoved)
//	ZC_NOTIFY_STOREITEM_COUNTINFO (only when the stack emptied)
func (s *Shard) MoveFromStorage(accountID uint32, clientIndex uint16, amount int32, store storageStore) {
	s.Post(func() {
		p, ok := s.storagePlayer(accountID)
		idx := int(clientIndex) - 1
		if !ok || !rowHolds(p.storage, idx, amount) {
			return
		}
		row := p.storage[idx]
		invIdx, ok := s.addInventory(p, p.storage[idx], amount, store)
		if !ok {
			return
		}
		remain := p.storage[idx].Amount - uint16(amount) //nolint:gosec // amount is bounded by the row
		if remain == 0 {
			if err := store.remove(p.storage[idx].ID, true); err != nil {
				s.logger().Error("world: storage delete", "item", row.NameID, "err", err)
				return
			}
			p.storage = append(p.storage[:idx], p.storage[idx+1:]...)
		} else {
			if err := store.update(p.storage[idx].ID, remain, true); err != nil {
				s.logger().Error("world: storage update", "item", row.NameID, "err", err)
				return
			}
			p.storage[idx].Amount = remain
		}
		s.refreshStats(p)

		inv := p.inv[invIdx]
		it := itemRow(s.items, inv, uint16(invIdx+2)) //nolint:gosec // bounded by maxInventory
		s.sendEncoded(p, protocol.ZCItemPickupAck{
			Index:      it.Index,
			Amount:     inv.Amount,
			ItemID:     inv.NameID,
			Identified: it.Identified,
			Damaged:    it.Damaged,
			Location:   s.equipLocation(inv),
			Type:       it.Type,
			Result:     0,
		})
		s.sendParChange(p, protocol.SPWeight, s.weightOf(p.inv))
		s.sendEncoded(p, protocol.ZCDeleteItemFromStore{Index: clientIndex, Amount: amount})
		if remain == 0 {
			s.sendStoreCount(p)
		}
	})
}

// addInventory is pc_additem: merge into an identical row when the item
// stacks, else append. It returns the row index the item landed at.
func (s *Shard) addInventory(p *entity, row persistence.Item, amount int32, store storageStore) (int, bool) {
	if s.stackable(row.NameID) {
		for i := range p.inv {
			if !sameItem(p.inv[i], row) {
				continue
			}
			grown := p.inv[i]
			if int(grown.Amount)+int(amount) > 0xFFFF {
				return 0, false
			}
			if err := store.update(grown.ID, grown.Amount+uint16(amount), false); err != nil { //nolint:gosec // checked above
				s.logger().Error("world: storage inventory update", "item", row.NameID, "err", err)
				return 0, false
			}
			p.inv[i].Amount += uint16(amount) //nolint:gosec // checked above
			return i, true
		}
	}
	if len(p.inv) >= maxInventory {
		return 0, false
	}
	grown := row
	grown.OwnerID = p.charID
	grown.Amount = uint16(amount) //nolint:gosec // bounded by the row's own amount
	grown.Equip = 0
	id, err := store.insertInventory(grown)
	if err != nil {
		s.logger().Error("world: storage inventory insert", "item", row.NameID, "err", err)
		return 0, false
	}
	grown.ID = id
	p.inv = append(p.inv, grown)
	return len(p.inv) - 1, true
}

// storagePlayer is the guard both moves share: the player exists, is alive and
// has the window open (or no dialog at all), which is the fork's
// `sd->state.storage_flag` test in clif_parse_MoveToKafra.
func (s *Shard) storagePlayer(accountID uint32) (*entity, bool) {
	p, ok := s.ents[accountID]
	if !ok || !p.isPlayer() || p.dead || (p.dlg != nil && !p.dlg.kafra) {
		return nil, false
	}
	return p, true
}

// rowHolds reports whether rows[idx] is a real stack with at least amount in it,
// which is storage_canAddItem / storage_canGetItem's check (storage.cpp:184,
// :205).
func rowHolds(rows []persistence.Item, idx int, amount int32) bool {
	if amount < 1 || idx < 0 || idx >= len(rows) || rows[idx].NameID == 0 {
		return false
	}
	return int(amount) <= int(rows[idx].Amount)
}

// CloseStorage is CZ_CLOSE_STORE: the client closed the kafra window. The
// fork's clif_parse_CloseKafra clears storage_flag and ends the open script
// (storage_storageclose -> npc_scriptcont), so the same close ends the dialog.
func (s *Shard) CloseStorage(accountID uint32) {
	s.Call(func() {
		p, ok := s.ents[accountID]
		if !ok || !p.isPlayer() || p.dlg == nil || !p.dlg.kafra {
			return
		}
		// endDialog sends the window's ZC_CLOSE_STORE and drops the
		// conversation, which is storage_storageclose followed by the
		// script's end.
		s.endDialog(p)
	})
}

// sendStoreCount reports the used slots and the capacity.
func (s *Shard) sendStoreCount(p *entity) {
	s.sendEncoded(p, protocol.ZCStoreItemCount{
		Amount: uint16(len(p.storage)), //nolint:gosec // bounded by maxStorage
		Max:    maxStorage,
	})
}

// maxInventory is MAX_INVENTORY: INVENTORY_BASE_SIZE 100 plus
// INVENTORY_EXPANSION_SIZE 100 at PACKETVER_MAIN_NUM >= 20181031
// (src/common/mmo.hpp:46-59), so 200.
const maxInventory = 200

// stackable reports whether an item merges into one row. The fork's
// itemdb_isstackable2 is true for everything but equipment (and the few
// non-stackable etc items v1 does not model), so armour and weapons are the
// non-stackable classes here.
func (s *Shard) stackable(itemID uint32) bool {
	item, ok := s.item(itemID)
	if !ok {
		return true
	}
	return item.Type != data.ItemTypeWeapon && item.Type != data.ItemTypeArmor
}

// sameItem is compare_item (src/map/storage.cpp:159): the identity fields a
// merge compares.
func sameItem(a, b persistence.Item) bool {
	return a.NameID == b.NameID && a.Identify == b.Identify && a.Refine == b.Refine &&
		a.Attribute == b.Attribute && a.ExpireTime == b.ExpireTime && a.Bound == b.Bound &&
		a.UniqueID == b.UniqueID
}

// equipLocation is pc_equippoint for a row: the equip mask of the item's
// equipment locations, 0 when it is not equipment.
func (s *Shard) equipLocation(row persistence.Item) uint32 {
	item, ok := s.item(row.NameID)
	if !ok {
		return 0
	}
	return item.EquipMask()
}
