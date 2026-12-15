package world

import (
	"testing"

	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// TestPickupRefusedOverWeight is pc_additem's weight gate (src/map/pc.cpp:6069)
// on the pickup path: a character whose inventory is already at the limit gets
// ADDITEM_OVERWEIGHT (2), no inventory write and the item stays on the floor.
// The boundary is `weight + added > max`, so an inventory one item under the
// cap still picks up.
//
// The shard has no job table, so maxWeight is STR × 300 = 9 × 300 = 2700 (the
// fork's job base is 0 here, see JobStats.MaxWeight's documented 0); a Red
// Potion weighs 70, so 38 of them are 2660 and a 39th row is 3900.
func TestPickupRefusedOverWeight(t *testing.T) {
	for _, c := range []struct {
		name     string
		potions  uint16
		wantAck  uint8
		wantLeft int
	}{
		{"under the cap", 38, pickupOK, 0},
		{"over the cap", 39, pickupOverweight, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := fightShard(t)
			p := hero() // STR 9, so max weight 2700
			p.Inventory = []persistence.Item{{ID: 1, NameID: 501, Amount: c.potions, Identify: 1}}
			p.Sess = nullSession()
			s.AddPlayer(p)

			var itemAID uint32
			s.Call(func() {
				e := s.ents[p.ID]
				s.dropItemOnFloor(e, 909, 1) // Jellopy, weight 10
				for _, it := range s.ents {
					if it.kind == kindItem {
						itemAID = it.id
					}
				}
			})

			inserted := false
			s.Pickup(p.CharID, itemAID, func(itemID uint32, amount uint16) (persistence.Item, error) {
				inserted = true
				return persistence.Item{ID: 99, NameID: itemID, Amount: amount}, nil
			})
			// A pickup that succeeds also sends the animation and the weight
			// update; only the ack's result byte is under test here.
			s.Call(func() {}) // flush the posted pickup

			var ack []byte
		drain:
			for {
				select {
				case b := <-p.Sess.Out:
					if len(b) >= 2 && binOpcode(b) == protocol.HeaderZCItemPickupAck {
						ack = b
					}
				default:
					break drain
				}
			}
			if ack == nil {
				t.Fatal("no ZC_ITEM_PICKUP_ACK on the wire")
			}
			// The queued bytes include the 2-byte opcode: Result is at body
			// offset 31 (ZC_ITEM_PICKUP_ACK, packets_struct.hpp:583).
			if got := ack[33]; got != c.wantAck {
				t.Fatalf("ack result = %d, want %d", got, c.wantAck)
			}
			if inserted != (c.wantAck == pickupOK) {
				t.Fatalf("inventory write = %v, want %v", inserted, c.wantAck == pickupOK)
			}
			if got := len(s.itemsOn("flat")); got != c.wantLeft {
				t.Fatalf("floor items = %d, want %d", got, c.wantLeft)
			}
		})
	}
}

// binOpcode reads a packet's opcode.
func binOpcode(pkt []byte) uint16 {
	if len(pkt) < 2 {
		return 0
	}
	return uint16(pkt[0]) | uint16(pkt[1])<<8 //nolint:gosec // two bytes
}
