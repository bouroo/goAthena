package world

import (
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is the melee path's shard half: resolving a CZ_REQUEST_ACT target,
// the attack cooldown, the damage packet, death, and the mob's retaliation. The
// formulas themselves are in combat.go.

// minAttackDelayMS floors the attack cooldown. The fork's own floor is
// MAX_ASPD_NOPC 100 for a mob (status.hpp:55) and pc_maxaspd for a player; v1
// has no buffs, so a mob_db AttackDelay below 100 and a very high AGI are the
// only ways to reach it, and 100 ms is what both would produce.
const minAttackDelayMS int32 = 100

// Attack is a CZ_REQUEST_ACT type 0 (DMG_NORMAL): the client asked the actor to
// hit targetID. A rejected attack answers nothing, which is what the fork does
// for every failure in clif_parse_ActionRequest_sub.
func (s *Shard) Attack(id, targetID uint32) {
	s.Call(func() {
		src, ok := s.ents[id]
		if !ok || src.dead || src.kind != kindPlayer {
			return
		}
		target, ok := s.ents[targetID]
		if !ok || target.dead || target.kind == kindItem || target.id == src.id {
			return
		}
		// pc_cant_act: sitting blocks an attack; the client stands first.
		if src.look.sitting || target.m != src.m || !s.inAttackRange(src, target) {
			return
		}
		s.attack(src, target)
	})
}

// inAttackRange is battle_check_range for a melee attack: the attacker's weapon
// range in the square metric, plus the path check's "adjacent always connects"
// (`if ((d = distance_bl(src, bl)) < 2) return true`, src/map/battle.cpp:8236).
func (s *Shard) inAttackRange(src, target *entity) bool {
	rng := src.stats.rangeCells
	if rng < 1 {
		rng = 1
	}
	d := maxAxis(int(src.x)-int(target.x), int(src.y)-int(target.y))
	return int32(d) <= rng //nolint:gosec // a coordinate difference
}

// attack runs one swing: the cooldown check, the formula, the packet, the damage
// and the consequences. Every roll comes from the shard PRNG, so a test that
// drives Advance gets a repeatable fight.
func (s *Shard) attack(src, target *entity) {
	if s.clock < src.atkReady {
		return
	}
	delay := attackDelayOf(src)
	src.atkReady = s.clock + int64(delay)

	var rolls [4]int32
	for i := range rolls {
		rolls[i] = int32(s.rngInt(0, 999)) //nolint:gosec // bounded above
	}
	res := resolveMelee(&src.stats, &target.stats, rolls)

	// clif_damage's srcSpeed is amotion and dmgSpeed the target's dmotion.
	pkt, err := protocol.ZCNotifyAct{
		SrcID:      src.id,
		TargetID:   target.id,
		ServerTick: int32(s.wireClock()), //nolint:gosec // two's complement, like the fork
		SrcSpeed:   delay,
		DmgSpeed:   target.stats.dmotion,
		Damage:     res.Damage,
		Div:        res.Div,
		Type:       protocol.ActDamage,
	}.Encode()
	if err != nil {
		s.logger().Error("world: encode damage", "err", err)
		return
	}
	if res.Critical {
		pkt[29] = protocol.ActCritical
	}
	if !res.Hit {
		// A miss is DMG_NORMAL with damage 0 and div 1 (clif_damage's
		// ATK_FLEE path); the packet still goes out so the client plays
		// the swing.
		for i := 22; i < 26; i++ {
			pkt[i] = 0
		}
	}
	s.sendArea(target, pkt)
	if !res.Hit {
		return
	}
	target.lastHit = src.id
	s.damage(target, res.Damage)
	if !target.dead {
		s.retaliate(target, src)
	}
}

// attackDelayOf is the actor's attack cooldown, floored.
func attackDelayOf(e *entity) int32 {
	d := e.atkDelay
	if d < minAttackDelayMS {
		d = minAttackDelayMS
	}
	return d
}

// sendArea sends a packet to every client that can see center. clif_damage
// targets `&dst` with AREA, which reaches the attacker too when both are in
// the same square; here they always are.
func (s *Shard) sendArea(center *entity, pkt []byte) {
	for _, other := range center.m.players {
		if !withinArea(int(other.x), int(other.y), int(center.x), int(center.y)) {
			continue
		}
		s.sendTo(other, pkt)
	}
}

// damage applies HP loss and runs the death half when it hits 0. The victim's
// own client gets the SP_HP update, which is what pc_damage sends for a player
// (src/map/pc.cpp:9737); a mob's HP bar is not shown at M6.
func (s *Shard) damage(target *entity, amount int32) {
	if amount < 0 {
		amount = 0
	}
	target.hp -= amount
	if target.hp > 0 {
		if target.isPlayer() {
			if pkt, err := hpPacket(target.hp); err == nil {
				s.sendTo(target, pkt)
			}
		}
		return
	}
	target.hp = 0
	if target.isPlayer() {
		s.playerDeath(target)
		return
	}
	s.mobDeath(target)
}

// mobDeath is status_damage's BL_MOB branch (src/map/status.cpp:1759): the unit
// vanishes with CLR_DEAD, then mob_dead grants the killer experience and rolls
// the drop table. The killer is the last entity to land a hit, which is the
// damage log's owner in a one-attacker fight.
func (s *Shard) mobDeath(e *entity) {
	if e.dead {
		return
	}
	e.dead = true
	killer := s.ents[e.lastHit]
	s.killMob(e)
	if killer != nil && killer.isPlayer() && !killer.dead {
		s.grantExp(killer, e)
	}
}

// playerDeath is status_damage's BL_PC branch: ZC_NOTIFY_VANISH with CLR_DEAD
// to the area (clif_clearunit_area, src/map/status.cpp:1769). The character
// stays known to the shard so CZ_RESTART can bring it back; it leaves the AOI
// grid and the map's player list meanwhile, so nothing else sees or hits a
// corpse.
func (s *Shard) playerDeath(e *entity) {
	if e.dead {
		return
	}
	e.dead = true
	e.walkPath = nil
	s.hideUnit(e, vanishDead)
	s.persistPlayer(e)
	s.logger().Info("player died", "account", e.id, "char", e.charID,
		"killer", e.lastHit, "map", e.m.name, "x", e.x, "y", e.y)
}

// hideUnit removes an entity from every client's view and from the AOI index
// without forgetting it, which is what a dead player is.
//
// A death goes to the dying client as well: clif_clearunit_area sends CLR_DEAD
// with AREA, not AREA_WOS (src/map/clif.cpp:977), so the victim's own client
// receives the vanish and draws the death. Without it the client keeps a live
// sprite and never offers the restart menu.
func (s *Shard) hideUnit(e *entity, typ uint8) {
	pkt := vanish(e.id, typ)
	for _, other := range e.m.players {
		if other.id != e.id && !other.known[e.id] {
			continue
		}
		s.sendTo(other, pkt)
		delete(other.known, e.id)
	}
	e.known = make(map[uint32]bool)
	e.m.grid.remove(e.id)
	for i, p := range e.m.players {
		if p == e {
			e.m.players = append(e.m.players[:i], e.m.players[i+1:]...)
			break
		}
	}
}

// retaliate is the mob half of a fight: a monster that was hit attacks back on
// its own cadence. rAthena's equivalent is mob_ai_sub_hard calling
// unit_attack(md, target, 1) once the target is inside rhw.range
// (src/map/mob.cpp:2141), with unit_attack_timer re-arming at
// ud->attackabletime = tick + status_get_amotion once attack_continue is set
// (src/map/unit.cpp:3005, :3335).
//
// v1 does not move a mob: if the attacker is outside the mob's range the mob
// does not chase, so there is no answer and no fight. Chasing is the plan's
// pre-renewal melee "monster AI" remainder; see docs/handoff.md §4.
func (s *Shard) retaliate(mob, attacker *entity) {
	if mob.kind != kindMob || mob.dead || attacker.dead || !s.inAttackRange(mob, attacker) {
		return
	}
	if mob.fighting {
		// A swing is already queued; its own re-arm continues the fight.
		return
	}
	mob.fighting = true
	s.scheduleSwing(mob, attacker)
}

// scheduleSwing queues the mob's next attack at its ready time.
func (s *Shard) scheduleSwing(mob, target *entity) {
	delay := int64(attackDelayOf(mob))
	if had := mob.atkReady - s.clock; had > 0 {
		delay = had
	}
	mob.atkReady = s.clock + delay
	s.schedule(delay, func() {
		if mob.dead || target.dead || !s.ents[mob.id].isSelf(mob) || !s.ents[target.id].isSelf(target) {
			mob.fighting = false
			return
		}
		s.attack(mob, target)
		// attack re-arms atkReady; continue the fight while both live and
		// in range, which is unit_attack_timer's attack_continue branch.
		if !mob.dead && !target.dead && s.inAttackRange(mob, target) {
			s.scheduleSwing(mob, target)
			return
		}
		mob.fighting = false
	})
}

// isSelf reports whether the map still holds this very entity under its id: a
// respawned mob reuses neither id nor pointer, so a queued swing for the old
// one must not hit the new one.
func (e *entity) isSelf(want *entity) bool { return e != nil && e == want }

// grantExp is mob_dead's experience block for a single killer
// (src/map/mob.cpp:3121):
//
//	per  = dmg/max_hp, clamped to 1              (exp_calc_type 0, the default)
//	base = cap(apply_rate2(base_exp, per, 1), 1, MAX_EXP)
//	job  = cap(apply_rate2(job_exp,  per, 1), 1, MAX_EXP)
//
// One attacker lands every hit, so per is 1 and the grant is the mob's own
// BaseExp/JobExp. The fork's extra bonuses (party, SC_RICHMANKIM, star
// targets, exp_bonus_attacker) need state v1 does not have, and RENEWAL_EXP's
// level penalty is compiled out pre-renewal. Level-up is not applied: it needs
// job_exp.yml's next-level curve and job_stats.yml's HP, and v1 loads neither
// into the map role. That is M7's.
func (s *Shard) grantExp(killer, mob *entity) {
	var base, job uint64
	if s.mobs != nil && mob.spawn != nil {
		if m, ok := s.mobs.Get(mob.spawn.point.MobID); ok {
			base = uint64(maxInt(m.BaseExp, 0)) //nolint:gosec // non-negative by construction
			job = uint64(maxInt(m.JobExp, 0))   //nolint:gosec // same
		}
	}
	if base == 0 && job == 0 {
		return
	}
	killer.char.BaseExp += base
	killer.char.JobExp += job
	for _, p := range []protocol.ZCLongLongParChange{
		{Var: protocol.SPBaseExp, Value: int64(min64(killer.char.BaseExp, maxExp))}, //nolint:gosec // clamped
		{Var: protocol.SPJobExp, Value: int64(min64(killer.char.JobExp, maxExp))},   //nolint:gosec // clamped
	} {
		pkt, err := p.Encode()
		if err != nil {
			continue
		}
		s.sendTo(killer, pkt)
	}
	s.persistPlayer(killer)
	s.logger().Info("exp granted", "char", killer.charID, "mob", mob.name,
		"base", base, "job", job, "base_total", killer.char.BaseExp)
}

// maxExp is MAX_EXP: the cap pc_gainexp applies (src/map/pc.cpp).
const maxExp uint64 = 2_000_000_000

func min64(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}

// persistPlayer writes the live HP and experience through the shard's
// persistence hook. The shard never owns a database handle; the Server supplies
// a closure that saves the snapshot (see ShardConfig.Persist).
func (s *Shard) persistPlayer(e *entity) {
	if s.persist == nil || !e.isPlayer() {
		return
	}
	s.persist(s.snapshot(e))
}

// snapshot is the character row a save should write: the stored row with the
// live HP and experience merged in.
func (s *Shard) snapshot(e *entity) persistence.Character {
	ch := e.char
	if e.hp < 0 {
		e.hp = 0
	}
	ch.HP = uint32(e.hp) //nolint:gosec // HP never negative
	return ch
}

// PlayerSnapshot reports a live player's HP and experience, so the map role can
// merge them into the row it saves on disconnect. The shard is the authority on
// both while the character is on the map.
func (s *Shard) PlayerSnapshot(accountID uint32) (ch persistence.Character, ok bool) {
	s.Call(func() {
		e, found := s.ents[accountID]
		if !found || !e.isPlayer() {
			return
		}
		ch, ok = s.snapshot(e), true
	})
	return ch, ok
}

// Restart is CZ_RESTART (0x00B2) type 0: the dead client asked to respawn. The
// fork's pc_respawn (src/map/pc.cpp:9722) stands the character, restores its
// restart values and warps it to the save point; v1 places it on the
// character's stored save point, which is the same map it died on for a
// character that has not used a kafra yet.
//
// It returns the cell and map to enter, and false when the player is not dead
// (the fork refuses a restart for a living character).
func (s *Shard) Restart(accountID uint32) (x, y uint16, mapName string, ok bool) {
	s.Call(func() {
		e, found := s.ents[accountID]
		if !found || !e.isPlayer() || !e.dead {
			return
		}
		ch := e.char
		saveX, saveY, saveMap := ch.SaveX, ch.SaveY, ch.SaveMap
		if saveMap == "" || saveX == 0 || saveY == 0 {
			saveMap, saveX, saveY = e.m.name, e.x, e.y
		}
		if saveMap != e.m.name {
			// A cross-map respawn needs the client moved and the shard's
			// entity rebuilt on the other map: M9's zone handoff. v1
			// respawns in place and says so.
			saveMap, saveX, saveY = e.m.name, e.x, e.y
		}
		s.respawn(e, saveMap, saveX, saveY)
		x, y, mapName, ok = e.x, e.y, e.m.name, true
	})
	return x, y, mapName, ok
}

// respawn revives a dead player and re-enters it, the way pc_respawn ->
// pc_setpos -> clif_changemap + clif_spawn does:
//
//   - ZC_NPCACK_MAPMOVE tells the client where it now stands (clif_changemap,
//     src/map/clif.cpp:2155, sent before the unit entries);
//   - HP returns to the base status's maximum (pc_setrestartvalue type 1,
//     src/map/pc.cpp:9603);
//   - the stand entry and the area's entries make it visible again
//     (clif_spawn plus clif_parse_LoadEndAck's area walk).
func (s *Shard) respawn(e *entity, mapName string, x, y uint16) {
	e.dead = false
	e.hp = int32(e.char.MaxHP) //nolint:gosec // the schema is uint32
	if e.hp < 1 {
		e.hp = 1
	}
	if pkt, err := (protocol.ZCNpcAckMapMove{MapName: gatName(mapName), X: x, Y: y}).Encode(); err == nil {
		s.sendTo(e, pkt)
	}
	e.x, e.y = x, y
	e.m = s.mapFor(mapName)
	buildEntry(e)
	s.add(e)
	s.sendTo(e, e.entry)
	s.announce(e)
	s.showAreaTo(e)
	s.persistPlayer(e)
}

// showAreaTo sends every entity already in view to e, which is the second half
// of clif_parse_LoadEndAck's map_foreachinallarea.
func (s *Shard) showAreaTo(e *entity) {
	for _, id := range e.m.grid.around(int(e.x), int(e.y), AreaSize) {
		other, ok := s.ents[id]
		if !ok || other.id == e.id || !withinArea(int(e.x), int(e.y), int(other.x), int(other.y)) {
			continue
		}
		e.known[other.id] = true
		s.sendTo(e, other.entry)
		if other.isPlayer() {
			other.known[e.id] = true
			s.sendTo(other, e.entry)
		}
	}
}

// gatName appends the `.gat` extension mapindex_getmapname_ext adds before a map
// name goes on the wire (src/common/mapindex.cpp:45).
func gatName(name string) string {
	if len(name) >= 4 && name[len(name)-4:] == ".gat" {
		return name
	}
	return name + ".gat"
}
