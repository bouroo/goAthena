package world

import (
	"math"

	"github.com/bouroo/goAthena/internal/data"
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

// applyCombatModifiers applies pre-renewal weapon size fix (for players) and
// elemental attribute fix (battle_attr_fix) when the corresponding tables are
// loaded. Plant/MD_IGNOREMELEE targets stay at 1 damage.
func (s *Shard) applyCombatModifiers(attacker, target *stats, res *meleeAttack) {
	if !res.Hit || target.ignoreMelee {
		return
	}
	dmg := res.Damage
	if attacker.player && s.sizeFix != nil && attacker.weaponSubType != "" && target.size != "" {
		if ratio := s.sizeFix.Ratio(attacker.weaponSubType, target.size); ratio != 100 {
			dmg = dmg * ratio / 100
		}
	}
	if s.attrFix != nil && attacker.element != "" && target.element != "" {
		ratio := s.attrFix.Ratio(target.elementLevel, attacker.element, target.element)
		if ratio != 100 {
			dmg = dmg * ratio / 100
			if ratio == 0 {
				res.Damage = 0
				return
			}
		}
	}
	if dmg < minDamage {
		dmg = minDamage
	}
	res.Damage = dmg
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
	s.applyCombatModifiers(&src.stats, &target.stats, &res)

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
// Death EXP penalty defaults from third_party/rathenaThailand/conf/battle/exp.conf:80-86:
// death_penalty_type: 1 (% of exp needed for next level, floored at 0),
// death_penalty_base: 300 (3.00%), death_penalty_job: 300 (3.00%).
const (
	deathPenaltyBase uint64 = 300
	deathPenaltyJob  uint64 = 300
	deathPenaltyDen  uint64 = 10000
)

func (s *Shard) applyDeathExpPenalty(e *entity) {
	if s.exp == nil {
		return
	}
	ch := &e.char
	job := data.JobName(ch.Class)
	if next := s.expToNextBase(job, int(ch.BaseLevel)); next > 0 && ch.BaseExp > 0 {
		loss := next * deathPenaltyBase / deathPenaltyDen
		if loss > ch.BaseExp {
			ch.BaseExp = 0
		} else {
			ch.BaseExp -= loss
		}
		s.sendLongLong(e, protocol.SPBaseExp, int64(ch.BaseExp)) //nolint:gosec // capped at maxExp
	}
	if next := s.expToNextJob(job, int(ch.JobLevel)); next > 0 && ch.JobExp > 0 {
		loss := next * deathPenaltyJob / deathPenaltyDen
		if loss > ch.JobExp {
			ch.JobExp = 0
		} else {
			ch.JobExp -= loss
		}
		s.sendLongLong(e, protocol.SPJobExp, int64(ch.JobExp)) //nolint:gosec // capped at maxExp
	}
}

func (s *Shard) playerDeath(e *entity) {
	if e.dead {
		return
	}
	e.dead = true
	e.walkPath = nil
	s.applyDeathExpPenalty(e)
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
// (src/map/mob.cpp:3121) followed by pc_gainexp's level-up loop
// (src/map/pc.cpp:8521):
//
//	per  = dmg/max_hp, clamped to 1              (exp_calc_type 0, the default)
//	base = cap(apply_rate2(base_exp, per, 1), 1, MAX_EXP)
//	job  = cap(apply_rate2(job_exp,  per, 1), 1, MAX_EXP)
//
// One attacker lands every hit, so per is 1 and the grant is the mob's own
// BaseExp/JobExp. The fork's extra bonuses (party, SC_RICHMANKIM, star
// targets, exp_bonus_attacker) need state v1 does not have, and RENEWAL_EXP's
// level penalty is compiled out pre-renewal.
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
	if base > 0 {
		s.gainBaseExp(killer, base)
	}
	if job > 0 {
		s.gainJobExp(killer, job)
	}
	s.persistPlayer(killer)
	s.logger().Info("exp granted", "char", killer.charID, "mob", mob.name,
		"base", base, "job", job, "base_total", killer.char.BaseExp)
}

// gainBaseExp is pc_gainexp's Base EXP half: add, then pc_checkbaselevelup's
// loop (src/map/pc.cpp:8313). Each level consumes the current requirement and
// adds the stat points of the level just left (pc_gets_status_point,
// pc.cpp:8327), then the loop continues while the remainder still covers the
// next requirement. The overcarry cap the fork carries (`next-1`) applies only
// when `battle_config.multi_level_up` is off or the level is past
// `multi_level_up_base`; conf/battle/exp.conf:19-25 ships multi_level_up: yes
// and multi_level_up_base: 0 (unlimited), so the cap never fires and one grant
// can raise several levels. Reaching the max level clamps the remainder to
// MAX_LEVEL_BASE_EXP (99999999, pc.cpp:8332).
//
// The packet order is the fork's (pc.cpp:8348-8357): SP_STATUSPOINT,
// SP_BASELEVEL, SP_BASEEXP, SP_NEXTBASEEXP, then status_calc_pc's diff burst
// (which re-reads the HP/SP table and emits SP_MAXHP/SP_MAXSP and the clamped
// SP_HP/SP_SP), then status_percent_heal(100,100)'s SP_HP/SP_SP, then
// clif_misceffect's ZC_NOTIFY_EFFECT 0 to the area.
//
//nolint:gocyclo // one diff per packet the fork re-sends; splitting hides the order
func (s *Shard) gainBaseExp(e *entity, amount uint64) {
	ch := &e.char
	job := data.JobName(ch.Class)
	maxBase := s.maxBaseLevel(job)
	if int(ch.BaseLevel) >= maxBase {
		// pc_gainexp clamps an already-max-level character's total to
		// MAX_LEVEL_BASE_EXP (pc.cpp:8552).
		ch.BaseExp = min64(ch.BaseExp+amount, maxLevelBaseExp)
	} else {
		ch.BaseExp = min64(ch.BaseExp+amount, maxExp)
	}
	levels := 0
	for {
		next := s.expToNextBase(job, int(ch.BaseLevel))
		if next == 0 || ch.BaseExp < next || int(ch.BaseLevel) >= maxBase {
			break
		}
		ch.BaseExp -= next
		ch.StatusPoint += s.statPoints.Gain(int(ch.BaseLevel))
		ch.BaseLevel++
		levels++
		if int(ch.BaseLevel) >= maxBase {
			ch.BaseExp = min64(ch.BaseExp, maxLevelBaseExp)
			break
		}
	}
	if levels == 0 {
		s.sendLongLong(e, protocol.SPBaseExp, int64(ch.BaseExp)) //nolint:gosec // capped at maxExp
		return
	}
	// pc_checkbaselevelup's own status updates.
	s.sendParChange(e, protocol.SPStatusPoint, int32(ch.StatusPoint)) //nolint:gosec // a pre-renewal total is far below int32
	s.sendParChange(e, protocol.SPBaseLevel, int32(ch.BaseLevel))
	s.sendLongLong(e, protocol.SPBaseExp, int64(ch.BaseExp))                                                        //nolint:gosec // capped at maxExp
	s.sendLongLong(e, protocol.SPNextBaseExp, int64(min64(s.expToNextBase(job, int(ch.BaseLevel)), math.MaxInt64))) //nolint:gosec // clamped

	// status_calc_pc's diff burst: the new maxima, current HP/SP clamped to
	// them, and the derived stats that moved with the level.
	oldMaxHP, oldMaxSP, oldHP, oldSP := int32(ch.MaxHP), int32(ch.MaxSP), e.hp, e.sp //nolint:gosec // schema uint32
	oldHit, oldFlee, oldAtkMax := e.stats.hit, e.stats.flee, e.stats.atkMax
	s.recalcVitals(e)
	if int32(ch.MaxHP) != oldMaxHP { //nolint:gosec // schema uint32
		s.sendParChange(e, protocol.SPMaxHP, int32(ch.MaxHP)) //nolint:gosec // schema uint32
	}
	if int32(ch.MaxSP) != oldMaxSP { //nolint:gosec // schema uint32
		s.sendParChange(e, protocol.SPMaxSP, int32(ch.MaxSP)) //nolint:gosec // schema uint32
	}
	if e.hp != oldHP {
		s.sendParChange(e, protocol.SPHP, e.hp)
	}
	if e.sp != oldSP {
		s.sendParChange(e, protocol.SPSP, e.sp)
	}
	if e.stats.hit != oldHit {
		s.sendParChange(e, protocol.SPHit, e.stats.hit)
	}
	if e.stats.flee != oldFlee {
		s.sendParChange(e, protocol.SPFlee1, e.stats.flee)
	}
	if e.stats.atkMax != oldAtkMax {
		s.sendParChange(e, protocol.SPAtk1, e.stats.batk+e.stats.atkMax)
	}
	s.sendStatus(e)

	// status_percent_heal(sd, 100, 100): full HP and SP, answered with
	// pc_heal's clif_updatestatus(SP_HP) and SP_SP.
	if e.hp != int32(ch.MaxHP) || e.sp != int32(ch.MaxSP) { //nolint:gosec // schema uint32
		e.hp, e.sp = int32(ch.MaxHP), int32(ch.MaxSP) //nolint:gosec // schema uint32
		ch.HP, ch.SP = ch.MaxHP, ch.MaxSP
		s.sendParChange(e, protocol.SPHP, e.hp)
		s.sendParChange(e, protocol.SPSP, e.sp)
	}
	s.sendLevelUpEffect(e, protocol.NotifyEffectBaseLevelUp, levels)
}

// gainJobExp is the Job EXP half: pc_checkjoblevelup (src/map/pc.cpp:8386)
// consumes the job requirement and grants one skill point per job level. With
// conf/battle/exp.conf's shipped multi_level_up: yes the remainder carries and
// the loop continues; at the max job level the remainder is clamped to
// MAX_LEVEL_JOB_EXP (999999999, pc.cpp:8406). Job level does not move the
// HP/SP table, so the fork's status_calc_pc emits nothing; it ends with
// clif_misceffect's ZC_NOTIFY_EFFECT 1 to the area.
func (s *Shard) gainJobExp(e *entity, amount uint64) {
	ch := &e.char
	job := data.JobName(ch.Class)
	maxJob := s.maxJobLevel(job)
	if int(ch.JobLevel) >= maxJob {
		// pc_gainexp clamps an already-max-level character's total to
		// MAX_LEVEL_JOB_EXP (pc.cpp:8558).
		ch.JobExp = min64(ch.JobExp+amount, maxLevelJobExp)
	} else {
		ch.JobExp = min64(ch.JobExp+amount, maxExp)
	}
	levels := 0
	for {
		next := s.expToNextJob(job, int(ch.JobLevel))
		if next == 0 || ch.JobExp < next || int(ch.JobLevel) >= maxJob {
			break
		}
		ch.JobExp -= next
		ch.JobLevel++
		ch.SkillPoint++
		levels++
		if int(ch.JobLevel) >= maxJob {
			ch.JobExp = min64(ch.JobExp, maxLevelJobExp)
			break
		}
	}
	if levels == 0 {
		s.sendLongLong(e, protocol.SPJobExp, int64(ch.JobExp)) //nolint:gosec // capped at maxExp
		return
	}
	// pc_checkjoblevelup's own status updates.
	s.sendParChange(e, protocol.SPJobLevel, int32(ch.JobLevel))
	s.sendLongLong(e, protocol.SPJobExp, int64(ch.JobExp))                                                       //nolint:gosec // capped at maxExp
	s.sendLongLong(e, protocol.SPNextJobExp, int64(min64(s.expToNextJob(job, int(ch.JobLevel)), math.MaxInt64))) //nolint:gosec // clamped
	s.sendParChange(e, protocol.SPSkillPoint, int32(ch.SkillPoint))                                              //nolint:gosec // a pre-renewal total is far below int32
	s.sendLevelUpEffect(e, protocol.NotifyEffectJobLevelUp, levels)
}

// sendLongLong queues one ZC_LONGLONGPAR_CHANGE.
func (s *Shard) sendLongLong(e *entity, variable uint16, value int64) {
	pkt, err := protocol.ZCLongLongParChange{Var: variable, Value: value}.Encode()
	if err != nil {
		return
	}
	s.sendTo(e, pkt)
}

// recalcVitals re-reads the job HP/SP tables for the character's current base
// level and VIT/INT, the way status_calc_pc's status_calc_maxhp_pc and
// status_calc_maxsp_pc do (src/map/status.cpp:4375, :4388): the table base
// times (1 + stat*0.01), truncated to uint32, then current HP/SP capped at the
// new maxima. The character row and the live entity both move, and the combat
// matrix is rebuilt because base level moves HIT, FLEE and ATK.
func (s *Shard) recalcVitals(e *entity) {
	if s.jobs == nil {
		return
	}
	job := data.JobName(e.char.Class)
	level := int(e.char.BaseLevel)
	maxHP := calcMaxHP(s.jobs.BaseHP(job, level), int(e.char.Vit))
	maxSP := calcMaxSP(s.jobs.BaseSP(job, level), int(e.char.Int))
	e.char.MaxHP, e.char.MaxSP = maxHP, maxSP
	if e.hp > int32(maxHP) { //nolint:gosec // bounded by the table
		e.hp = int32(maxHP) //nolint:gosec // same
	}
	if e.sp > int32(maxSP) { //nolint:gosec // same
		e.sp = int32(maxSP) //nolint:gosec // same
	}
	e.char.HP, e.char.SP = uint32(maxInt(int(e.hp), 0)), uint32(maxInt(int(e.sp), 0)) //nolint:gosec // non-negative
	s.refreshStats(e)
}

// calcMaxHP is status_calc_maxhp_pc (src/map/status.cpp:3511): the table's base
// HP for the level times (1 + VIT*0.01), cast to uint32 (truncation), floored
// at 1. The equipment, status and rate bonuses are zero/100 in v1, and the
// max_hp_lv99 330000 cap (conf/battle/player.conf:98) is above every
// pre-renewal table value at the levels v1 serves, so nothing clamps there.
func calcMaxHP(base, vit int) uint32 {
	if base <= 0 {
		return 1
	}
	dmax := float64(base)
	if vit > 0 {
		dmax *= 1.0 + float64(vit)*0.01
	}
	if dmax < 1.0 {
		dmax = 1.0
	}
	return uint32(dmax) //nolint:gosec // bounded by the table
}

// calcMaxSP is status_calc_maxsp_pc (src/map/status.cpp:3562) with INT.
func calcMaxSP(base, intel int) uint32 {
	if base <= 0 {
		return 1
	}
	dmax := float64(base)
	if intel > 0 {
		dmax *= 1.0 + float64(intel)*0.01
	}
	if dmax < 1.0 {
		dmax = 1.0
	}
	return uint32(dmax) //nolint:gosec // bounded by the table
}

// sendLevelUpEffect broadcasts ZC_NOTIFY_EFFECT for a level-up to the area,
// which is clif_misceffect's AREA target (src/map/clif.cpp:4371).
func (s *Shard) sendLevelUpEffect(e *entity, effect uint32, levels int) {
	if pkt, err := (protocol.ZCNotifyEffect{AID: e.id, EffectID: effect}).Encode(); err == nil {
		s.sendArea(e, pkt)
	}
	s.logger().Info("level up", "char", e.charID, "base", e.char.BaseLevel,
		"job", e.char.JobLevel, "effect", effect, "levels", levels)
}

// expToNextBase is pc_nextbaseexp: 0 past the table, so the loop stops. A nil
// ExpTable never levels anyone, which is what a test without the file wants.
func (s *Shard) expToNextBase(job string, level int) uint64 {
	if s.exp == nil {
		return 0
	}
	if level >= s.maxBaseLevel(job) {
		// pc_nextbaseexp returns MAX_LEVEL_BASE_EXP at max level (pc.cpp:8714).
		return maxLevelBaseExp
	}
	return s.exp.BaseToNextLevel(job, level)
}

func (s *Shard) expToNextJob(job string, level int) uint64 {
	if s.exp == nil {
		return 0
	}
	if level >= s.maxJobLevel(job) {
		// pc_nextjobexp returns MAX_LEVEL_JOB_EXP at max job level (pc.cpp:8736).
		return maxLevelJobExp
	}
	return s.exp.JobToNextLevel(job, level)
}

// maxBaseLevel is JobDatabase::get_maxBaseLv. The cap lives in job_stats.yml
// in the fork (pc.cpp:14130-14160) but the shipped pre-re table names it only
// in job_exp.yml, on the same row that carries the BaseExp curve (Novice: 99,
// job_exp.yml:141), so the tighter of the two wins. Both loaders default to
// MAX_LEVEL 275 when no row names a cap.
func (s *Shard) maxBaseLevel(job string) int {
	if s.jobs == nil && s.exp == nil {
		return maxLevel
	}
	level := maxLevel
	if s.jobs != nil {
		level = min(level, s.jobs.MaxBaseLevel(job))
	}
	if s.exp != nil {
		level = min(level, s.exp.MaxBaseLevel(job))
	}
	return level
}

// maxJobLevel is JobDatabase::get_maxJobLv: only the job_db rows (source of
// our ExpTable) name it; job_stats.yml in pre-re does not (Novice: 10,
// job_exp.yml:567).
func (s *Shard) maxJobLevel(job string) int {
	if s.exp != nil {
		return s.exp.MaxJobLevel(job)
	}
	return maxLevel
}

// maxExp is MAX_EXP at PACKETVER >= 20170830: INT64_MAX
// (src/config/const.hpp:65). The earlier 32-bit cap was the pre-20170830 arm.
const maxExp uint64 = 1<<63 - 1

// maxLevel is MAX_LEVEL (src/map/map.hpp:78): the fallback when the tables
// name no cap.
const maxLevel = 275

// maxLevelBaseExp and maxLevelJobExp are MAX_LEVEL_BASE_EXP / MAX_LEVEL_JOB_EXP
// (src/config/const.hpp:73-75): the exp a max-level character's total is
// clamped to.
const (
	maxLevelBaseExp uint64 = 99999999
	maxLevelJobExp  uint64 = 999999999
)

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
	x, y, mapName, ok, _ = s.restart(accountID)
	return x, y, mapName, ok
}

// restart is Restart plus a redirected flag when the character's save point is
// served by another shard and the handoff goroutine owns the response.
func (s *Shard) restart(accountID uint32) (x, y uint16, mapName string, ok, redirected bool) {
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
		if saveMap != e.m.name && !s.served[saveMap] {
			if s.handoff != nil {
				go s.handoff(Handoff{
					AccountID: e.id, CharID: e.charID,
					Map: saveMap, X: saveX, Y: saveY,
					Revive: true, Sess: e.sess,
				})
				x, y, mapName, ok, redirected = saveX, saveY, saveMap, true, true
				return
			}
			// No zone directory configured: fall back to respawning in place.
			saveMap, saveX, saveY = e.m.name, e.x, e.y
		}
		s.respawn(e, saveMap, saveX, saveY)
		x, y, mapName, ok = e.x, e.y, e.m.name, true
	})
	return x, y, mapName, ok, redirected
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
