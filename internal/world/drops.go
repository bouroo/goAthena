package world

import (
	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// flooritemLifetime is battle_config.flooritem_lifetime,
// conf/battle/drops.conf:14 (60000 ms).
const flooritemLifetime int64 = 60000

// dropRollBase is the denominator of every drop roll: `rnd() % 10000 >=
// drop_rate` (src/map/mob.cpp:3335).
const dropRollBase = 10000

// dropLoot puts a mob's loot on the floor where it died, one item entity per
// row that passed its roll.
//
// The table is mob_db.yml's Drops (data.MobDrop, rates resolved at load). The
// fork's order is mob_dead's loop (src/map/mob.cpp:3323): every row rolls
// independently, and a row with rate 10000 always drops. mob_getdroprate's
// player-luck and level-penalty modifiers (mob.cpp:2823) are not applied,
// because v1 has no LUK bonus, no party and no renewal drop penalty; see
// docs/handoff.md §4.
//
// A mob the database does not know drops nothing. M5's fixed map.drop_item
// item is gone: the config keys survive as the fallback for exactly that case
// (ShardConfig.DropItem/DropAmount), so a deployment without mob_db.yml still
// gets loot.
func (s *Shard) dropLoot(e *entity) {
	rows := s.mobDrops(e)
	if len(rows) == 0 {
		// Unknown mob: the configured fallback, still 100%.
		if s.dropItem == 0 {
			return
		}
		rows = []data.MobDrop{{ID: s.dropItem, Rate: dropRollBase}}
	}
	for _, d := range rows {
		if d.Rate < dropRollBase && s.rngInt(0, dropRollBase-1) >= d.Rate {
			continue
		}
		s.dropItemOnFloor(e, d.ID, 1)
	}
}

// mobDrops returns the drop table of the mob an entity came from.
func (s *Shard) mobDrops(e *entity) []data.MobDrop {
	if s.mobs == nil || e.spawn == nil {
		return nil
	}
	m, ok := s.mobs.Get(e.spawn.point.MobID)
	if !ok {
		return nil
	}
	return m.Drops
}

// dropItemOnFloor places one item entity and tells the area it fell.
func (s *Shard) dropItemOnFloor(e *entity, itemID uint32, amount uint16) {
	it := &entity{
		id:     s.nextItem,
		kind:   kindItem,
		m:      e.m,
		x:      e.x,
		y:      e.y,
		itemID: itemID,
		amount: amount,
	}
	s.nextItem++
	buildEntry(it)
	s.add(it)
	s.announceFall(it)
	s.schedule(flooritemLifetime, func() { s.despawn(it, 0) })
}

// Pickup takes a floor item for a character. The item row is written through the
// repository the caller supplies (persistence.Items.InsertInventory in
// production), because the shard must not own a database handle. The floor item
// leaves the world only if the write succeeded, and the answer packet carries
// the inventory index the client will use.
//
// The refusal result is 6, the value clif_parse_TakeItem answers with when
// pc_takeitem fails (src/map/clif.cpp:12054, clif_additem(sd,0,0,6)).
func (s *Shard) Pickup(charID, itemAID uint32, insert func(itemID uint32, amount uint16) (persistence.Item, error)) {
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
		// pc_additem's weight gate (src/map/pc.cpp:6069): `sd->weight + w >
		// sd->max_weight` answers ADDITEM_OVERWEIGHT and leaves the item on
		// the floor. party_share_loot runs it before clif_takeitem, so an
		// over-weight pickup plays no animation and clears nothing.
		if s.overWeight(player, e.itemID, e.amount) {
			s.logger().Debug("world: pickup refused, over weight", "char", charID,
				"item", e.itemID, "amount", e.amount)
			s.sendPickupAck(charID, 0, 0, 0, pickupOverweight)
			return
		}
		e.taken = true
		row, err := insert(e.itemID, e.amount)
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
		// The row joins the shard's copy of the inventory at the end, which
		// is the slot the insert assigned.
		index := len(player.inv)
		player.inv = append(player.inv, row)
		s.sendPickupAck(charID, uint16(index), itemID, amount, pickupOK) //nolint:gosec // inventory is 100 slots
		// pc_additem's tail: clif_additem, then clif_updatestatus(SP_WEIGHT).
		s.sendParChange(player, protocol.SPWeight, s.weightOf(player.inv))
	})
}

// pickup results, from e_additem_result (src/map/pc.hpp:119): ADDITEM_SUCCESS
// is 0, ADDITEM_OVERWEIGHT is 2 and ADDITEM_REFUSED_TIME is 6, the code
// clif_parse_TakeItem sends when pc_takeitem itself picks nothing.
const (
	pickupOK         uint8 = 0
	pickupOverweight uint8 = 2
	pickupRefused    uint8 = 6
)

// overWeight is pc_additem's `sd->weight + w > sd->max_weight` (src/map/pc.cpp:
// 6069), with the weight of the stack already held plus the new stack. The
// item's own weight comes from item_db; an item the database does not know
// weighs nothing, which is what itemdb_search's dummy row reports.
func (s *Shard) overWeight(p *entity, itemID uint32, amount uint16) bool {
	item, ok := s.item(itemID)
	if !ok || item.Weight <= 0 {
		return false
	}
	added := int32(item.Weight) * int32(amount) //nolint:gosec // item_db weight and a stack
	return s.weightOf(p.inv)+added > s.maxWeight(p)
}

// maxWeight is status_get_max_weight, the status window's SP_MAXWEIGHT:
// job_stats.yml's base plus STR × 300 (src/map/status.cpp:3663).
func (s *Shard) maxWeight(p *entity) int32 {
	var base int
	if s.jobs != nil {
		base = s.jobs.MaxWeight(data.JobName(p.char.Class))
	}
	return int32(base) + int32(p.char.Str)*300 //nolint:gosec // bounded by the tables
}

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
