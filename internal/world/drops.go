package world

import "github.com/bouroo/goAthena/internal/protocol"

// flooritemLifetime is 60000 ms.
const flooritemLifetime int64 = 60000

// dropLoot puts a mob's drop on the floor where it died. M5 hardcodes one
// guaranteed item in place of the itemdb drop table:
//
//   - the item is ShardConfig.DropItem (default 909, Jellopy),
//   - the amount is ShardConfig.DropAmount (default 1),
//   - the chance is 100%, so a death always leaves something to pick up.
//
// M6/M7 own the real rates and the itemdb effects; nothing here reads a drop
// table.
func (s *Shard) dropLoot(e *entity) {
	if s.dropItem == 0 {
		return
	}
	it := &entity{
		id:     s.nextItem,
		kind:   kindItem,
		m:      e.m,
		x:      e.x,
		y:      e.y,
		itemID: s.dropItem,
		amount: s.dropAmount,
	}
	s.nextItem++
	buildEntry(it)
	s.add(it)
	s.announceFall(it)
	// flooritem_lifetime, conf/battle/drops.conf:14 (60000 ms).
	s.schedule(flooritemLifetime, func() { s.despawn(it, 0) })
}

// flooritemLifetime is how long a dropped item stays on the floor:
// battle_config.flooritem_lifetime, conf/battle/drops.conf:14 (60000 ms).

// Pickup takes a floor item for a character. The item row is written through the
// repository the caller supplies (persistence.Items.InsertInventory in
// production), because the shard must not own a database handle. The floor item
// leaves the world only if the write succeeded, and the answer packet carries
// the inventory index the client will use.
//
// The refusal result is 6, the value clif_parse_TakeItem answers with when
// pc_takeitem fails (src/map/clif.cpp:12054, clif_additem(sd,0,0,6)).
func (s *Shard) Pickup(charID, itemAID uint32, insert func(itemID uint32, amount uint16) (uint32, error)) {
	s.Post(func() {
		e, ok := s.ents[itemAID]
		if !ok || e.kind != kindItem || e.taken {
			// The client requires an answer or it can no longer pick up
			// anything (the same comment sits at clif.cpp:12054).
			s.sendPickupAck(charID, 0, 0, 0, pickupRefused)
			return
		}
		// pc_takeitem's distance: check_distance_bl(fitem, sd, 2)
		// (src/map/pc.cpp), so a client cannot vacuum items across the map.
		player := s.playerByCharID(charID)
		if player == nil || maxAxis(int(player.x)-int(e.x), int(player.y)-int(e.y)) > 2 {
			s.sendPickupAck(charID, 0, 0, 0, pickupRefused)
			return
		}
		e.taken = true
		index, err := insert(e.itemID, e.amount)
		if err != nil {
			e.taken = false
			s.logger().Error("world: pickup insert", "item", e.itemID, "err", err)
			s.sendPickupAck(charID, 0, 0, 0, pickupRefused)
			return
		}
		itemID, amount := e.itemID, e.amount
		// pc_takeitem's order: the pickup animation to the area
		// (clif_takeitem), then the item leaves the floor
		// (map_clearflooritem -> clif_clearflooritem), then the ack to the
		// actor (clif_additem inside pc_additem).
		act, err := protocol.ZCNotifyAct{
			SrcID: player.id, TargetID: e.id, Type: protocol.ActPickupItem,
		}.Encode()
		if err == nil {
			for _, other := range e.m.players {
				if withinArea(int(other.x), int(other.y), int(player.x), int(player.y)) {
					s.sendTo(other, act)
				}
			}
		}
		s.despawn(e, 0)
		s.sendPickupAck(charID, uint16(index), itemID, amount, pickupOK) //nolint:gosec // inventory is 100 slots
	})
}

// pickup results, from e_additem_result (src/map/pc.hpp:119): ADDITEM_SUCCESS
// is 0 and ADDITEM_REFUSED_TIME is 6, the code clif_parse_TakeItem sends.
const (
	pickupOK      uint8 = 0
	pickupRefused uint8 = 6
)

// sendPickupAck answers a pickup with ZC_ITEM_PICKUP_ACK. The index is the
// server-side inventory slot, which is what the client stores for later use.
func (s *Shard) sendPickupAck(charID uint32, index uint16, itemID uint32, amount uint16, result uint8) {
	player := s.playerByCharID(charID)
	if player == nil {
		return
	}
	itemType := uint8(s.itemType(itemID)) //nolint:gosec // item types are 0..18
	pkt, err := protocol.ZCItemPickupAck{
		Index: index, Amount: amount, ItemID: itemID, Identified: 1,
		Type: itemType, Result: result,
	}.Encode()
	if err != nil {
		s.logger().Error("world: encode pickup ack", "err", err)
		return
	}
	s.sendTo(player, pkt)
}

// playerByCharID finds a player entity by character id.
func (s *Shard) playerByCharID(charID uint32) *entity {
	for _, e := range s.ents {
		if e.kind == kindPlayer && e.charID == charID {
			return e
		}
	}
	return nil
}

func maxAxis(dx, dy int) int {
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	if dx > dy {
		return dx
	}
	return dy
}
