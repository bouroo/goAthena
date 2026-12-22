package world

import (
	"github.com/bouroo/goAthena/internal/protocol"
)

// Handoff is a player a script warp sends to a map this shard does not serve.
// The destination is a name and a cell, not an address: the map role resolves
// it through the zone directory, so a shard never learns where its peers run
// and internal/zone stays the only place a map becomes an endpoint.
type Handoff struct {
	AccountID uint32
	CharID    uint32
	Map       string
	X, Y      uint16
	Revive    bool
	Sess      *gonetSession
}

// redirect is a ShardConfig.Handoff: the shard handed a player over, and this
// resolves the destination, writes the row and tells the client to connect
// there. The shard runs it on its own goroutine, so the store lookup and the
// database write never stall the tick.
//
// The order is the fork's (chrif_changemapserverack -> clif_changemapserver,
// src/map/chrif.cpp:481-500): the player is saved first, then removed from
// memory, and only then told to leave. A client that reconnects before the row
// is written would be placed on the stale cell.
func (s *Server) redirect(h Handoff) {
	if h.Sess == nil || s.Characters == nil || s.Zones == nil {
		s.log().Warn("world: shard handoff refused, the shard has no zone directory or repository",
			"map", h.Map, "account", h.AccountID)
		return
	}
	st, ok := h.Sess.State.(*state)
	if !ok {
		return
	}

	// The resolution happens outside the lock: it is a network call, and the
	// connection's disconnect only waits for the decision below.
	ep, found, err := s.Zones.Endpoint(s.context(), h.Map)
	switch {
	case err != nil:
		s.log().Warn("world: shard handoff refused, the zone directory failed",
			"map", h.Map, "account", h.AccountID, "err", err)
		return
	case !found:
		s.log().Warn("world: shard handoff refused, no shard serves this map",
			"map", h.Map, "account", h.AccountID)
		return
	}
	ip, ok := ep.IPv4()
	if !ok {
		s.log().Warn("world: shard handoff refused, the zone endpoint is not an ipv4 address",
			"map", h.Map, "endpoint", ep.Addr(), "account", h.AccountID)
		return
	}
	sent, ok := s.publishHandoff(st, h, ip, ep.Port)
	if !ok || !sent {
		return
	}
	s.log().Info("world: shard handoff", "account", h.AccountID, "char", h.CharID,
		"map", h.Map, "x", h.X, "y", h.Y, "revive", h.Revive, "endpoint", ep.Addr())
}

// publishHandoff saves the destination row, removes the player from this shard
// and marks the connection redirected, all under the state lock Closed takes.
// Without one lock the disconnect could save the cell being left over the
// destination, or clear an online flag the target shard had already set.
//
// The packet is sent after the flag is set and the lock released: Send only
// queues, and a client that already closed gets a logged error, with the row
// and the absence from this shard still true.
func (s *Server) publishHandoff(st *state, h Handoff, ip [4]byte, port uint16) (sent, ok bool) {
	st.handoffMu.Lock()
	if st.redirected {
		st.handoffMu.Unlock()
		return false, false
	}
	shard := s.EnsureShard()
	// The shard owns HP and experience while the character is on the map, so
	// the row carries its live copy with the destination cell merged in.
	ch, found := shard.PlayerSnapshot(h.AccountID)
	if !found {
		st.handoffMu.Unlock()
		return false, false
	}
	if h.Revive {
		ch.HP = max(ch.MaxHP, 1)
	}
	ch.LastMap, ch.LastX, ch.LastY = h.Map, h.X, h.Y
	if err := s.Characters.Save(s.context(), ch); err != nil {
		// Nothing has been told to the client and it still stands on this
		// shard: the warp is simply refused.
		st.handoffMu.Unlock()
		s.log().Error("world: save before the shard handoff",
			"map", h.Map, "account", h.AccountID, "char", h.CharID, "err", err)
		return false, false
	}
	if !shard.DetachPlayer(h.AccountID) {
		st.handoffMu.Unlock()
		return false, false
	}
	st.redirected = true
	st.handoffMu.Unlock()

	pkt, err := protocol.ZCNpcAckServerMove{
		MapName: gatName(h.Map), X: h.X, Y: h.Y, IP: ip, Port: port,
	}.Encode()
	if err != nil {
		// Fixed layout, so this is a programming error the protocol tests
		// catch; the row and the detach already stand.
		s.log().Error("world: encode ZC_NPCACK_SERVERMOVE", "err", err)
		return false, true
	}
	if err := h.Sess.Send(pkt); err != nil {
		s.log().Warn("world: send ZC_NPCACK_SERVERMOVE", "account", h.AccountID, "err", err)
		return false, true
	}
	return true, true
}

// DetachPlayer removes a player that is leaving for another shard. The area is
// told the unit vanished, which is what clif_clearunit_area(AREA_WOS) sends
// before a map change, and the dialog goes with it (a redirect ends the script
// the warp was running in).
func (s *Shard) DetachPlayer(id uint32) (ok bool) {
	s.Call(func() {
		e, found := s.ents[id]
		if !found || !e.isPlayer() {
			return
		}
		ok = true
		e.dlg = nil
		e.walkPath = nil
		s.despawn(e, vanishOutOfSight)
	})
	return ok
}

// handoffWarp is a script warp to a map this shard does not serve: the player
// goes to the shard the zone directory names for it. It reports false only for
// a cell no warp could use, which is the same refusal a same-shard warp gives;
// a map the directory does not know is refused by the redirect, which logs why.
func (s *Shard) handoffWarp(p *entity, mapName string, x, y uint16) bool {
	if x == 0 || y == 0 {
		return false
	}
	if s.handoff == nil {
		s.logger().Warn("world: script warp refused, map is not served and this shard has no zone directory",
			"map", mapName, "player", p.id)
		return false
	}
	go s.handoff(Handoff{
		AccountID: p.id, CharID: p.charID, Map: mapName, X: x, Y: y, Sess: p.sess,
	})
	return true
}
