package world

import "github.com/bouroo/goAthena/internal/protocol"

// advance runs d milliseconds of simulation. It is the single clock step:
// timers fire at bucket boundaries and every walker whose next cell is due
// takes one step.
func (s *Shard) advance(d int64) {
	for remaining := d; remaining > 0; remaining -= TickInterval {
		s.clock += TickInterval
		s.runTimers()
		s.stepWalkers()
	}
}

// stepWalkers advances every entity whose next cell is due. A step is one cell
// of the path; the last one ends the walk. This is the M5 stand-in for
// unit_walktoxy_timer (src/map/unit.cpp:542), which also updates the block
// grid and re-sends insight packets — v1's AOI is rebuilt by the grid index
// update here plus the visibility pass in moveEntity.
func (s *Shard) stepWalkers() {
	for _, e := range s.ents {
		if len(e.walkPath) == 0 || e.stepAt > s.clock {
			continue
		}
		next := e.walkPath[0]
		e.walkPath = e.walkPath[1:]
		e.dir = calcDir(e.x, e.y, next.x, next.y, e.dir)
		from := cell{x: e.x, y: e.y}
		e.x, e.y = next.x, next.y
		e.m.grid.move(e.id, int(e.x), int(e.y))
		s.refreshVisibility(e, from)
		if len(e.walkPath) == 0 {
			continue
		}
		e.stepAt = s.clock + int64(stepCost(e.look.speed, e.x, e.y, e.walkPath[0].x, e.walkPath[0].y))
	}
}

// refreshVisibility tells the entities that just entered or left e's AOI. The
// fork does this from map_foreachinmovearea(clif_insight/clif_outsight) inside
// unit_walktoxy_timer; v1 recomputes the square around the new cell, which is
// the same set for a one-cell step.
func (s *Shard) refreshVisibility(e *entity, from cell) {
	for _, id := range e.m.grid.around(int(e.x), int(e.y), AreaSize) {
		other, ok := s.ents[id]
		if !ok || other.id == e.id || !e.isPlayer() {
			continue
		}
		if e.known[other.id] || !visible(e, other) {
			continue // already known, or only in the coarse bucket
		}
		e.known[other.id] = true
		s.sendTo(e, other.entry)
		// A mob has no client to tell; only a player remembers and hears
		// about the walker (clif_insight's other half).
		if other.isPlayer() {
			other.known[e.id] = true
			s.sendTo(other, e.entry)
		}
	}
	// Left behind: anything that was known and is now outside the square.
	for id := range e.known {
		other, ok := s.ents[id]
		if !ok || visible(e, other) {
			continue
		}
		delete(e.known, id)
		s.sendTo(e, vanish(id, vanishOutOfSight))
		if other.isPlayer() {
			delete(other.known, e.id)
		}
	}
	_ = from
}

// visible reports whether two entities are inside each other's AOI square. A
// grid bucket spans blockSize cells, so the bucket query returns a superset.
func visible(a, b *entity) bool {
	return withinArea(int(a.x), int(a.y), int(b.x), int(b.y))
}

// withinArea is the AREA_SIZE square test: x ± AreaSize inclusive, exactly the
// range clif_send's AREA branch passes to map_foreachinarea.
func withinArea(x, y, ox, oy int) bool {
	dx := x - ox
	if dx < 0 {
		dx = -dx
	}
	dy := y - oy
	if dy < 0 {
		dy = -dy
	}
	return dx <= AreaSize && dy <= AreaSize
}

// sendTo queues a packet for one player's client.
func (s *Shard) sendTo(e *entity, pkt []byte) {
	if e.sess == nil || len(pkt) == 0 {
		return
	}
	if err := e.sess.Send(pkt); err != nil {
		s.logger().Debug("world: send dropped", "entity", e.id, "err", err)
	}
}

// vanish is ZC_NOTIFY_VANISH: a unit left the client's view.
func vanish(id uint32, typ uint8) []byte {
	pkt, err := protocol.ZCNotifyVanish{ID: id, Type: typ}.Encode()
	if err != nil {
		return nil
	}
	return pkt
}

// itemDisappear is ZC_ITEM_DISAPPEAR: a floor item left the client's view.
func itemDisappear(id uint32) []byte {
	pkt, err := protocol.ZCItemDisappear{AID: id}.Encode()
	if err != nil {
		return nil
	}
	return pkt
}
