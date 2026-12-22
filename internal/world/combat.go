package world

import (
	"math"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is the pre-renewal melee path, ported one formula at a time from
// third_party/rathenaThailand/src/map/battle.cpp. The fork's default build is
// RENEWAL (src/config/renewal.hpp:24), so every port below takes the
// `#ifndef RENEWAL` branch and says so; where a formula has no split it is
// shared. See docs/handoff.md §4 for the divergence and for what is not ported.
//
// The constants these functions read, and where they come from:
//
//	status_calc_misc   hit/flee/def2/cri/flee2   battle.cpp:3236, status.cpp:2640
//	base hitrate       80                        battle.cpp:3236 `#else`
//	hit cap            5..100                    battle.cpp:3312, battle.conf:78
//	vitality defence   [VIT*.3]+rnd+[VIT*.5]     battle.cpp:4805 `#ifndef RENEWAL`
//	mob vitality def   def2+rnd(0,[def2/20]^2)   battle.cpp:4827 `#ifndef RENEWAL`
//	pre-re DEF cut     def1 cap 100, *(100-d)/100, -vit_def, floor 1
//	                                             battle.cpp:4885 `#else` branch
//	weapon roll        rnd(atkmin..atkmax)+batk   battle.cpp:2515, :2625
//	critical           atkmax+batk, no multiplier  battle.cpp:3335, :2625
//
// Two battle.conf masks govern the derived values. enable_baseatk 0x9 is
// BL_PC|BL_HOM and enable_critical 0x11 is BL_PC|BL_MER (map.hpp:299-303), so a
// mob's batk and cri are both 0 (status.cpp:2432, :2734). mob_critical_rate only
// scales a cri that is already nonzero, so it never reaches a mob.
const (
	// baseHitratePreRenewal is `hitrate = 80` (battle.cpp:3236, `#else`).
	baseHitratePreRenewal int32 = 80
	// minHitrate and maxHitrate are battle.conf:78-79.
	minHitrate int32 = 5
	maxHitrate int32 = 100
	// maxDef1 is the pre-renewal hard-DEF cap (`if (def1 > 100) def1 = 100`,
	// the `#else` of `#ifdef RENEWAL` in battle_calc_defense_reduction).
	maxDef1 int32 = 100
	// critRate is `rnd()%1000 < cri` (battle.cpp:3174).
	critRoll int32 = 1000
	// luckyDodgeRoll is `rnd()%1000 < flee2` (battle.cpp:5427).
	luckyDodgeRoll int32 = 1000

	// minDamage is battle_min_damage(..., 1): a connecting hit deals at least
	// 1 (battle.cpp:3578, called at :4912).
	minDamage int32 = 1
)

// hitChance is is_attack_hitting's hit roll without its status-change and skill
// paths (battle.cpp:3236): the pre-renewal base of 80 plus the attacker's HIT
// minus the target's FLEE, capped to battle.conf's 5..100.
//
// The agi penalty (battle.cpp:3265) is not applied: it needs a live count of
// attackers per target (unit_counttargeted), which v1 does not track.
func hitChance(attacker, target *stats) int32 {
	hitrate := baseHitratePreRenewal + attacker.hit - target.flee
	if hitrate < minHitrate {
		return minHitrate
	}
	if hitrate > maxHitrate {
		return maxHitrate
	}
	return hitrate
}

// isHit is the hit roll: `rnd()%100 < hitrate` (battle.cpp:3314).
func isHit(attacker, target *stats, roll int32) bool {
	return roll%100 < hitChance(attacker, target)
}

// isCritical is is_attack_critical's normal-attack path (battle.cpp:3017): the
// attacker's CRIT in 1/1000 against one 1/1000 roll, after the target's LUK
// subtracts. Only BL_PC and BL_MER carry a nonzero CRIT: enable_critical 0x11
// excludes BL_MOB, so status_calc_misc zeroes a mob's cri (status.cpp:2724,
// :2734) and mob_critical_rate (:2750) scales a value that is already 0. Both
// cases land in `cri - tstatus->luk * 2` because the fork uses 3 only when a
// monster attacks a monster and 2 otherwise (battle.cpp:3085).
func critChance(attacker, target *stats) int32 {
	cri := attacker.cri - target.luk*2
	if cri < 0 {
		return 0
	}
	return cri
}

// isCritical reports whether one 1/1000 roll lands a critical.
func isCritical(attacker, target *stats, roll int32) bool {
	return roll%critRoll < critChance(attacker, target)
}

// isLuckyDodge is the flee2 roll battle_calc_weapon_attack makes before
// anything else (battle.cpp:5427): `rnd()%1000 < tstatus->flee2`.
func isLuckyDodge(target *stats, roll int32) bool {
	return roll%luckyDodgeRoll < target.flee2
}

// weaponDamage is battle_calc_base_damage's weapon roll for a normal attack
// followed by the base attack (battle.cpp:2515-2632):
//
//	damage = (atkmax>atkmin ? rnd()%(atkmax-atkmin) : 0) + atkmin
//	damage += status->batk
//
// A critical takes atkmax without the roll (`else damage = atkmax`,
// battle.cpp:2573). The pre-renewal `#ifndef RENEWAL` branch also applies the
// target-size fix for a player (`sd->right_weapon.atkmods[t_size]`); v1 has no
// equipment, so a player's size modifiers are 100 and a mob's base damage has
// no size branch at all. That is why no size modifier appears here: see the
// skipped list in docs/handoff.md §4.
func weaponDamage(attacker *stats, critical bool, roll int32) int32 {
	damage := attacker.atkMax
	if !critical {
		if attacker.atkMax > attacker.atkMin {
			damage = roll%(attacker.atkMax-attacker.atkMin) + attacker.atkMin
		} else {
			damage = attacker.atkMin
		}
	}
	// No critical multiplier. A pre-renewal critical is atkmax + batk; the only
	// reason the number looks bigger is that DEF and soft DEF are skipped
	// (attack_ignores_def's `#ifndef RENEWAL`, battle.cpp:3335). The *14/10 at
	// battle.cpp:2630 and the 1.4f block at :5636 are both `#ifdef RENEWAL`.
	return damage + attacker.batk
}

// vitalityDefense is the pre-renewal soft-defence roll of
// battle_calc_defense_reduction (battle.cpp:4800-4835):
//
//	player target: [VIT*.3] + rnd(0, [VIT^2/150]-[VIT*.3]-1) + [VIT*.5]
//	mob target:    def2 + rnd(0, [def2/20]^2-1)   (0 when the square is 0)
//
// The two branches are `#ifndef RENEWAL` at battle.cpp:4805 and :4827. roll is
// the caller's rnd() value and is only consumed when the range is positive;
// span reports the exclusive upper bound so a test can assert the bounds.
func vitalityDefense(vit int32, player bool, roll int32) int32 {
	if player {
		low := 3 * vit / 10
		// rnd_value(0, max(0, span)) is 0 when the range collapses, so the
		// roll is not consumed and there is no division by zero.
		span := vit*vit/150 - low - 1
		var add int32
		if span > 0 {
			add = roll % span
		}
		return low + add + vit/2
	}
	span := (vit / 20) * (vit / 20)
	if span <= 0 {
		return vit
	}
	return vit + roll%span
}

// defenseDamage is the pre-renewal reduction of battle_calc_defense_reduction
// (battle.cpp:4885, the `#else` of `#ifdef RENEWAL`):
//
//	if (def1 > 100) def1 = 100;
//	damage = damage * (100-def1) / 100;   // ATK_RATE2 with (100-def1)
//	damage -= vit_def;                    // ATK_ADD2 with -vit_def
//	battle_min_damage(wd, src, skill_id, 1);  // floor 1 (battle.cpp:3578)
//
// ATK_RATE2 divides with C integer truncation toward zero, which Go's `/` on
// int32 also does for a positive damage.
func defenseDamage(damage, def1, vitDef int32) int32 {
	if def1 > maxDef1 {
		def1 = maxDef1
	}
	damage = damage * (100 - def1) / 100
	damage -= vitDef
	if damage < minDamage {
		return minDamage
	}
	return damage
}

// meleeAttack is one normal attack: hit, lucky dodge, critical, the weapon
// roll and the defence reduction, in the order battle_calc_weapon_attack runs
// them (battle.cpp:5427 lucky dodge, :5436 critical, :5451 hit, :5478 skill
// base damage, :5620 defence reduction).
type meleeAttack struct {
	Hit      bool
	Critical bool
	Lucky    bool // the target lucky-dodged
	Damage   int32
	Div      uint16
}

// resolveMelee computes one normal attack. rolls is four independent rnd()%1000
// values: lucky dodge, crit, hit and the weapon roll's rnd()%1000, which the
// caller draws from the shard's PRNG so a test can drive every branch. The
// function never mutates its arguments.
func resolveMelee(attacker, target *stats, rolls [4]int32) meleeAttack {
	out := meleeAttack{Div: 1}
	if isLuckyDodge(target, rolls[0]) {
		out.Lucky = true
		return out
	}
	out.Critical = isCritical(attacker, target, rolls[1])
	// A critical always hits (`else if (is_attack_critical(...)) return true`,
	// battle.cpp:3240), so the hit roll only runs when it is not one.
	if !out.Critical && !isHit(attacker, target, rolls[2]) {
		return out
	}
	// is_infinite_defense / battle_calc_attack_plant (battle.cpp:2901, :4951,
	// :5452, :5763): a target with MD_IGNOREMELEE takes 1 damage from any
	// connecting short-range weapon hit, skipping damage math and DEF.
	if target.ignoreMelee {
		out.Damage = minDamage
		out.Hit = true
		return out
	}
	raw := weaponDamage(attacker, out.Critical, rolls[3])
	// A pre-renewal critical ignores DEF and soft DEF entirely:
	// `#ifndef RENEWAL if (is_attack_critical(...)) return true;` at the head
	// of attack_ignores_def (battle.cpp:3335), which makes the ATK_RATE2 in
	// battle_calc_defense_reduction use 100 instead of (100-def1) and skip the
	// -vit_def. There is no 1.4x factor on this branch either: the renewal
	// multiplier lives in battle_calc_base_damage's `#ifdef RENEWAL` block and
	// in battle_calc_weapon_attack's `#ifdef RENEWAL` critical block, both of
	// which are compiled out here.
	if out.Critical {
		out.Damage = raw
		out.Hit = true
		return out
	}
	vitDef := vitalityDefense(target.vit, target.player, rolls[3])
	out.Damage = defenseDamage(raw, target.def1, vitDef)
	out.Hit = true
	return out
}

// playerStats builds the pre-renewal status matrix of a player from the stored
// character row and the equipped items. The derived half is status_calc_misc's
// `#else` (non-renewal) branch, status.cpp:2640-2745:
//
//	hit  = level + dex        (`stat += level + status->dex`)
//	flee = level + agi        (`stat += level + status->agi`)
//	def2 = vit                (a player has no mob_db DEF2)
//	cri  = 10 + luk*10/3  when BL_PC is in battle_config.enable_critical
//	                       (battle.conf:21 is 0x11, BL_PC|BL_MER)
//	flee2= luk + 10       when battle_config.enable_perfect_flee (BL_PC)
//	batk = str + (str/10)^2 + dex/5 + luk/5   (status.cpp:2479 BL_PC arm)
//	def1 = sum of the equipped armour's Defense  (status.cpp:3931)
//	rhw.atk/atk2 = the equipped weapon's Attack, or DEX with a bare hand
//
// The weapon half is this tree's reading of battle_calc_base_damage's
// `#else` (non-renewal) PC branch, battle.cpp:2545-2557: atkmax is the right
// hand's attack and atkmin starts at DEX, so the roll is a range and the
// critical takes its top (`else damage = atkmax`, battle.cpp:2573). v1 adds
// the weapon's Attack to both ends, which is the shape the plan fixed: a bare
// hand rolls dex..dex and the start Knife rolls dex+17..dex+17.
func playerStats(ch *persistence.Character, l loadout) stats {
	level := int32(ch.BaseLevel) //nolint:gosec // the column is a smallint
	dex := int32(ch.Dex)         //nolint:gosec // the column is a smallint
	agi := int32(ch.Agi)         //nolint:gosec // same
	vit := int32(ch.Vit)         //nolint:gosec // same
	str := int32(ch.Str)         //nolint:gosec // same
	luk := int32(ch.Luk)         //nolint:gosec // same
	weapon := dex + l.weaponAtk
	s := stats{
		level:         level,
		str:           str,
		agi:           agi,
		vit:           vit,
		intel:         int32(ch.Int), //nolint:gosec // same
		dex:           dex,
		luk:           luk,
		hit:           min32(level+dex, math.MaxInt16),
		flee:          min32(level+agi, math.MaxInt16),
		def1:          l.def,
		def2:          min32(vit, math.MaxInt16),
		cri:           10 + luk*10/3,
		flee2:         luk + 10,
		batk:          str + (str/10)*(str/10) + dex/5 + luk/5,
		atkMin:        weapon,
		atkMax:        weapon,
		rangeCells:    l.weaponRange,
		amotion:       playerAttackDelay(agi, dex, l.baseASPD()),
		player:        true,
		element:       "Neutral",
		elementLevel:  1,
		size:          "Medium",
		weaponSubType: l.weaponType,
	}
	if s.cri < 1 {
		s.cri = 1
	}
	if s.rangeCells < 1 {
		s.rangeCells = 1
	}
	return s
}

// mobStats builds the status matrix of a mob from mob_db.yml. The derived half
// is status_calc_misc's non-player, non-renewal branch (status.cpp:2604-2718):
//
//	hit  = level + dex
//	flee = level + agi
//	def2 = vit                  (mob_db has no DEF2 field; Vit is it)
//	cri  = 0         (enable_critical 0x11 is BL_PC|BL_MER, status.cpp:2734)
//	flee2= 0         (enable_perfect_flee is BL_PC only)
//	batk = 0         (enable_baseatk 0x9 is BL_PC|BL_HOM, status.cpp:2432)
//	rhw.atk/atk2 = Attack/Attack2 (mob.cpp:5157, :5169)
//
// The fork's max_hp roll is not redone: mob_db's Hp is the max
// (status.cpp:2852's level-up and size flags are off for a plain spawn).
func mobStats(m data.Mob) stats {
	level := int32(m.Level) //nolint:gosec // mob levels fit a byte
	dex := int32(m.Dex)     //nolint:gosec // same
	agi := int32(m.Agi)     //nolint:gosec // same
	vit := int32(m.Vit)     //nolint:gosec // same
	str := int32(m.Str)     //nolint:gosec // same
	luk := int32(m.Luk)     //nolint:gosec // same
	s := stats{
		level:        level,
		str:          str,
		agi:          agi,
		vit:          vit,
		intel:        int32(m.Int), //nolint:gosec // same
		dex:          dex,
		luk:          luk,
		def1:         int32(m.Defense), //nolint:gosec // a mob_db uint16
		hit:          min32(level+dex, math.MaxInt16),
		flee:         min32(level+agi, math.MaxInt16),
		def2:         min32(vit, math.MaxInt16),
		cri:          0,
		flee2:        0,
		batk:         0,
		atkMin:       int32(m.AttackMin()),            //nolint:gosec // a mob_db uint16
		atkMax:       int32(m.AttackMax()),            //nolint:gosec // same
		rangeCells:   int32(maxInt(m.AttackRange, 1)), //nolint:gosec // a mob_db range is a uint16
		ignoreMelee:  m.Modes["IgnoreMelee"],
		element:      m.Element,
		elementLevel: m.ElementLevel,
		size:         m.Size,
	}
	return s
}

// maxInt is the two-argument max for the int fields mob_db uses.
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// min32 clamps to a cap, the way cap_value(v, lo, SHRT_MAX) does above.
func min32(v, hi int32) int32 {
	if v > hi {
		return hi
	}
	return v
}

// attackDelay is status_data.amotion: the fork's AttackMotion for a mob
// (mob.cpp:5441) and, for a player, status_base_amotion_pc's non-renewal
// formula `aspd_base - aspd_base*(4*AGI+DEX)/1000` (status.cpp:2402-2411). The
// base is the equipped weapon type's delay from job_aspd.yml (the fist's 500 ms
// with no weapon).
func playerAttackDelay(agi, dex, baseASPD int32) int32 {
	if baseASPD <= 0 {
		baseASPD = fistASPD
	}
	amotion := baseASPD - baseASPD*(4*agi+dex)/1000
	if amotion < 1 {
		amotion = 1
	}
	return amotion
}

// mobAttackDelay is status_data.amotion for a mob: mob_db's AttackMotion
// capped to 1..MIN_ASPD (8000, status.hpp:44). The recharge time is adelay =
// max(adelay, amotion) (mob.cpp:5617), which puts a mob's attack cadence on
// its motion rather than its AttackDelay when the two disagree; v1 gates on
// that value, so the shorter of the two is never used.
func mobAttackDelay(m data.Mob) int32 {
	amotion := m.AttackMotion
	if amotion < 1 {
		amotion = 1
	}
	adelay := m.AttackDelay
	if adelay < amotion {
		adelay = amotion
	}
	return int32(adelay) //nolint:gosec // mob_db uint16
}

// hpPacket is the ZC_PAR_CHANGE a damage update sends to the victim's client:
// clif_updatestatus(SP_HP) (pc_damage, pc.cpp:9735).
func hpPacket(hp int32) ([]byte, error) {
	return protocol.ZCParChange{Var: protocol.SPHP, Value: hp}.Encode()
}
