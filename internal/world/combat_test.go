package world

import (
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/persistence"
)

// The goldens below are hand-computed from the fork's pre-renewal branches and
// pin one stat matrix. Every claim names battle.cpp/status.cpp's line; random
// parts are asserted as bounds, the deterministic parts exactly.

// testStats is the matrix every golden uses. It is a Novice at level 12 with
// STR 9, AGI 8, VIT 7, INT 6, DEX 5, LUK 4 — the row newServerGameData seeds.
var testStats = persistence.Character{
	BaseLevel: 12, Str: 9, Agi: 8, Vit: 7, Int: 6, Dex: 5, Luk: 4,
	MaxHP: 120, HP: 100,
}

// TestPlayerStatsPreRenewal pins playerStats against status.cpp:2704-2733 (the
// `#else` of `#ifdef RENEWAL`) and status.cpp:2424's status_base_atk:
//
//	hit  = level + dex          = 12 + 5   = 17
//	flee = level + agi          = 12 + 8   = 20
//	def2 = vit                  = 7
//	cri  = 10 + luk*10/3        = 10 + 13 = 23
//	flee2= luk + 10             = 14
//	batk = str + (str/10)^2 + dex/5 + luk/5 = 9 + 0 + 1 + 0 = 10
//	atkmin = dex, atkmax = dex  = 5 (no equipment: M7)
//
// The renewal constants (hit +175, flee +100) are deliberately absent; they
// only exist in the branch this tree does not implement.
func TestPlayerStatsPreRenewal(t *testing.T) {
	s := playerStats(&testStats, loadout{weaponRange: 1})
	cases := []struct {
		name      string
		got, want int32
	}{
		{"hit = level+dex (status.cpp:2704 #else)", s.hit, 17},
		{"flee = level+agi (status.cpp:2708 #else)", s.flee, 20},
		{"def2 = vit (status.cpp:2712 #else)", s.def2, 7},
		{"cri = 10+luk*10/3 (status.cpp:2729 #else)", s.cri, 23},
		{"flee2 = luk+10 (status.cpp:2737)", s.flee2, 14},
		{"batk = str+(str/10)^2+dex/5+luk/5 (status.cpp:2479)", s.batk, 10},
		{"atkmin = dex (status.cpp:2569, no weapon)", s.atkMin, 5},
		{"atkmax = dex (no weapon, M7 fills it)", s.atkMax, 5},
		{"rangeCells = 1 for a bare hand (status.cpp:4230)", s.rangeCells, 1},
		{"def1 = 0 without equipment", s.def1, 0},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, c.got, c.want)
		}
	}
	if !s.player {
		t.Error("playerStats must set the player branch flag")
	}
}

// TestMobStatsPreRenewal does the same for a mob. Poring's row
// (db/pre-re/mob_db.yml:134) is Level 1, Attack 7, Attack2 10, Dex 6, Luk 30,
// Agi 1, Vit 1, no Str and no Defense:
//
//	hit  = level + dex   = 1 + 6  = 7
//	flee = level + agi   = 1 + 1  = 2
//	def2 = vit           = 1
//	cri  = 0     (enable_critical 0x11 is BL_PC|BL_MER, status.cpp:2734)
//	flee2= 0     (enable_perfect_flee is BL_PC only, status.cpp:2740)
//	batk = 0     (enable_baseatk 0x9 is BL_PC|BL_HOM, status.cpp:2432)
func TestMobStatsPreRenewal(t *testing.T) {
	s := mobStats(data.Mob{Level: 1, Attack: 7, Attack2: 10, Dex: 6, Luk: 30, Agi: 1, Vit: 1})
	cases := []struct {
		name      string
		got, want int32
	}{
		{"hit = level+dex (status.cpp:2704 #else)", s.hit, 7},
		{"flee = level+agi (status.cpp:2708 #else)", s.flee, 2},
		{"def2 = vit (status.cpp:2712 #else)", s.def2, 1},
		{"cri = 0, BL_MOB outside enable_critical (status.cpp:2734)", s.cri, 0},
		{"flee2 = 0 for a mob (status.cpp:2740)", s.flee2, 0},
		{"batk = 0, BL_MOB outside enable_baseatk (status.cpp:2432)", s.batk, 0},
		{"atkmin = Attack (mob.cpp:5157)", s.atkMin, 7},
		{"atkmax = Attack2 (mob.cpp:5169, pre-re)", s.atkMax, 10},
		{"def1 = Defense", s.def1, 0},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, c.got, c.want)
		}
	}
	if s.player {
		t.Error("mobStats must not set the player branch flag")
	}
}

// TestHitChancePreRenewal is the 80% base case and the 100% case:
// `hitrate = 80` (battle.cpp:3236 `#else`) plus HIT-FLEE, capped to
// min_hitrate 5 / max_hitrate 100 (battle.cpp:3312, battle.conf:78-79).
func TestHitChancePreRenewal(t *testing.T) {
	player := playerStats(&testStats, loadout{weaponRange: 1})                 // hit 17, flee 20
	poring := mobStats(data.Mob{Level: 1, Attack: 7, Dex: 6, Luk: 30, Agi: 1}) // hit 7, flee 2
	cases := []struct {
		name           string
		attacker, targ *stats
		want           int32
	}{
		// 80 + 17 - 2 = 95: the base case is not 100, so the 80 is visible.
		{"player vs Poring = 80+17-2", &player, &poring, 95},
		// 80 + 7 - 20 = 67.
		{"Poring vs player = 80+7-20", &poring, &player, 67},
		// 80 + 17 - 20 = 77.
		{"player vs player", &player, &player, 77},
		// The cap: a large HIT advantage clamps at max_hitrate 100.
		{"cap at 100", &stats{hit: 400}, &stats{flee: 0}, 100},
		// The floor: min_hitrate 5.
		{"floor at 5", &stats{hit: 0}, &stats{flee: 400}, 5},
	}
	for _, c := range cases {
		if got := hitChance(c.attacker, c.targ); got != c.want {
			t.Errorf("%s: hitrate = %d, want %d", c.name, got, c.want)
		}
	}
	// The roll itself: rnd()%100 < hitrate (battle.cpp:3314).
	if !isHit(&player, &poring, 94) {
		t.Error("roll 94 of 100 must hit at 95%")
	}
	if isHit(&player, &poring, 95) {
		t.Error("roll 95 of 100 must miss at 95%")
	}
}

// TestVitalityDefenseBounds pins the pre-renewal vitality roll as bounds rather
// than a value, because the fork rolls inside it:
//
//	player (battle.cpp:4805 `#ifndef RENEWAL`):
//	  [VIT*.3] + rnd(0, [VIT^2/150]-[VIT*.3]-1) + [VIT*.5]
//	mob (battle.cpp:4827 `#ifndef RENEWAL`):
//	  def2 + rnd(0, [def2/20]^2-1), or def2 when that square is 0
//
// VIT 7 → 2 + rnd(0, 7*7/150 - 2 - 1) + 3. 49/150 is 0, so the span is
// negative and clamps to 0: the player value is exactly 5.
func TestVitalityDefenseBounds(t *testing.T) {
	if got := vitalityDefense(7, true, 0); got != 5 {
		t.Fatalf("player VIT 7 vitality defence = %d, want 5 (2+0+3)", got)
	}
	// VIT 30: low = 9, span = 900/150-9-1 = 6-9-1 < 0 -> 0, half = 15: 24.
	if got := vitalityDefense(30, true, 0); got != 24 {
		t.Fatalf("player VIT 30 vitality defence = %d, want 24 (9+0+15)", got)
	}
	// VIT 150: low 45, span = 22500/150-45-1 = 104, half 75. 120..223.
	lo, hi := int32(1<<30), int32(-1)
	for roll := int32(0); roll < 104; roll++ {
		v := vitalityDefense(150, true, roll)
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if lo != 120 || hi != 223 {
		t.Fatalf("player VIT 150 vitality defence range = %d..%d, want 120..223", lo, hi)
	}

	// Mob: VIT 1 -> (1/20)^2 = 0, so the value is VIT itself, deterministically.
	if got := vitalityDefense(1, false, 0); got != 1 {
		t.Fatalf("mob VIT 1 vitality defence = %d, want 1", got)
	}
	// Mob VIT 65 -> (65/20)^2 = 9, so 65..73 over every roll.
	lo, hi = int32(1<<30), int32(-1)
	for roll := int32(0); roll < 9; roll++ {
		v := vitalityDefense(65, false, roll)
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if lo != 65 || hi != 73 {
		t.Fatalf("mob VIT 65 vitality defence range = %d..%d, want 65..73", lo, hi)
	}
}

// TestDefenseDamagePreRenewal pins battle.cpp's `#else` reduction:
//
//	if (def1 > 100) def1 = 100;
//	damage = damage*(100-def1)/100; damage -= vit_def;
//	battle_min_damage(..., 1);
func TestDefenseDamagePreRenewal(t *testing.T) {
	cases := []struct {
		name                 string
		damage, def1, vitDef int32
		want                 int32
	}{
		{"no defence", 100, 0, 0, 100},
		{"half hard defence", 100, 50, 0, 50},
		{"hard defence capped at 100", 100, 250, 0, 1}, // 100*(100-100)/100 = 0, floored to 1
		{"soft defence subtracted after the rate", 100, 0, 7, 93},
		{"floor of 1 when the soft defence eats it", 10, 0, 40, 1},
		{"integer truncation", 15, 10, 0, 13}, // 15*90/100 = 13
	}
	for _, c := range cases {
		if got := defenseDamage(c.damage, c.def1, c.vitDef); got != c.want {
			t.Errorf("%s: damage(%d, def1 %d, vit_def %d) = %d, want %d",
				c.name, c.damage, c.def1, c.vitDef, got, c.want)
		}
	}
}

// TestWeaponDamagePreRenewal pins battle_calc_base_damage's roll:
//
//	damage = (atkmax>atkmin ? rnd()%(atkmax-atkmin) : 0) + atkmin
//	damage += status->batk
//	crit: damage = atkmax (no roll), no multiplier
//
// A real Poring's batk is 0 (enable_baseatk excludes BL_MOB), so the batk term
// is driven from an explicit matrix here and the Poring case proves the zero.
func TestWeaponDamagePreRenewal(t *testing.T) {
	armed := stats{atkMin: 7, atkMax: 10, batk: 7}
	// Batk 7, so the range is 14..16 over roll%3.
	seen := map[int32]bool{}
	for roll := int32(0); roll < 3; roll++ {
		seen[weaponDamage(&armed, false, roll)] = true
	}
	for _, want := range []int32{14, 15, 16} {
		if !seen[want] {
			t.Errorf("weaponDamage did not produce %d over rolls 0..2 (saw %v)", want, seen)
		}
	}
	// A critical takes atkmax without the roll and adds batk: 10 + 7 = 17.
	if got := weaponDamage(&armed, true, 2); got != 17 {
		t.Errorf("critical weapon damage = %d, want 17 (atkmax 10 + batk 7)", got)
	}
	// The Poring itself: batk 0, so the roll is 7..10 over roll%3 and a
	// critical is atkmax 10. This is the enable_baseatk gate's whole effect.
	poring := mobStats(data.Mob{Attack: 7, Attack2: 10, Dex: 6, Luk: 30, Agi: 1, Vit: 1})
	if got := weaponDamage(&poring, false, 2); got != 9 {
		t.Errorf("Poring weapon damage = %d, want 9 (roll 7+2, batk 0)", got)
	}
	if got := weaponDamage(&poring, true, 2); got != 10 {
		t.Errorf("Poring critical weapon damage = %d, want 10 (atkmax, no batk)", got)
	}
	// A zero attack span is a fixed hit, not a division by zero.
	fixed := stats{atkMin: 4, atkMax: 4, batk: 1}
	if got := weaponDamage(&fixed, false, 9); got != 5 {
		t.Errorf("fixed-hit weapon damage = %d, want 5", got)
	}
}

// TestResolveMeleeBranches drives every branch of resolveMelee with fixed rolls.
//
// A pre-renewal critical ignores DEF and soft DEF (attack_ignores_def's
// `#ifndef RENEWAL` early return, battle.cpp:3335) and carries no multiplier at
// all: atkmax + batk is the whole value.
//
// Only a player can crit here. enable_critical is BL_PC|BL_MER, so the Poring's
// cri is 0 and no roll of 1000 reaches the critical branch from a mob.
//
//nolint:gocyclo // one assertion per branch of resolveMelee
func TestResolveMeleeBranches(t *testing.T) {
	player := playerStats(&testStats, loadout{weaponRange: 1}) // hit 17, cri 23, atk 5..5, batk 10
	poring := mobStats(data.Mob{Level: 1, Attack: 7, Attack2: 10, Dex: 6, Luk: 30, Agi: 1, Vit: 1})

	// Lucky dodge first (battle.cpp:5427): flee2 is 0 for a mob, so force it.
	dodgy := poring
	dodgy.flee2 = 10
	if got := resolveMelee(&player, &dodgy, [4]int32{0, 0, 0, 0}); !got.Lucky || got.Hit || got.Damage != 0 {
		t.Fatalf("flee2 10 vs roll 0 must lucky-dodge, got %+v", got)
	}
	if got := resolveMelee(&player, &dodgy, [4]int32{10, 0, 0, 0}); got.Lucky {
		t.Fatalf("flee2 10 vs roll 10 must not lucky-dodge, got %+v", got)
	}

	// A mob never crits: cri 0, so even the lowest crit roll fails. Hand it a
	// target whose LUK cannot subtract, and a plain hit still comes out.
	noCrit := resolveMelee(&poring, &player, [4]int32{14, 0, 0, 0})
	if noCrit.Critical {
		t.Fatalf("a mob with cri 0 must never crit, got %+v", noCrit)
	}

	// A miss: no lucky dodge (the player's flee2 is 14, so roll 14) and a hit
	// roll of 99 against 67%.
	miss := resolveMelee(&poring, &player, [4]int32{14, 0, 99, 0})
	if miss.Hit || miss.Lucky || miss.Critical || miss.Damage != 0 {
		t.Fatalf("a miss must deal nothing, got %+v", miss)
	}

	// A player's critical ignores defence. Target a mob with LUK 0 and DEF 50
	// so the player's CRIT 23 is uncontested: the roll takes atkmax 5 plus
	// batk 10 = 15, and the mob's DEF does not touch it.
	armored := mobStats(data.Mob{Attack: 7, Attack2: 10, Level: 1, Defense: 50})
	crit := resolveMelee(&player, &armored, [4]int32{14, 0, 0, 0})
	if !crit.Critical || !crit.Hit || crit.Damage != 15 {
		t.Fatalf("critical must ignore DEF: got %+v, want damage 15 (atkmax 5 + batk 10)", crit)
	}
	// The same swing without a critical: 15*50/100 = 7, and the mob's VIT 0
	// vitality roll subtracts nothing.
	plain := resolveMelee(&player, &armored, [4]int32{14, 199, 0, 0})
	if plain.Critical || !plain.Hit || plain.Damage != 7 {
		t.Fatalf("non-critical against DEF 50: got %+v, want 15*50/100 = 7", plain)
	}

	// A critical never misses, even when the hit roll would fail.
	alwaysHits := resolveMelee(&player, &armored, [4]int32{14, 0, 199, 0})
	if !alwaysHits.Critical || !alwaysHits.Hit {
		t.Fatalf("a critical must hit regardless of the hit roll, got %+v", alwaysHits)
	}
}

// TestAttackDelayPreRenewal pins the two amotion paths: a player's
// status_base_amotion_pc `#else` (status.cpp:2404) and a mob's capped
// AttackMotion with adelay = max(adelay, amotion) (mob.cpp:5441, :5617).
func TestAttackDelayPreRenewal(t *testing.T) {
	// AGI 8, DEX 5: 500 - 500*37/1000 = 500 - 18 = 482.
	if got := playerAttackDelay(8, 5, 500); got != 482 {
		t.Fatalf("player amotion = %d, want 482", got)
	}
	// Poring: AttackDelay 1872, AttackMotion 672 -> adelay stays 1872.
	if got := mobAttackDelay(data.Mob{AttackDelay: 1872, AttackMotion: 672}); got != 1872 {
		t.Fatalf("Poring adelay = %d, want 1872", got)
	}
	// A mob whose motion outruns its delay is gated on the motion
	// (mob.cpp:5617 caps adelay up to amotion).
	if got := mobAttackDelay(data.Mob{AttackDelay: 100, AttackMotion: 500}); got != 500 {
		t.Fatalf("mob adelay below amotion = %d, want 500", got)
	}
}

// TestHitChanceZeroFleeStillRolls guards a real branch: a target with 0 FLEE
// still only hits on the roll, never automatically.
func TestHitChanceZeroFleeStillRolls(t *testing.T) {
	if got := hitChance(&stats{}, &stats{}); got != baseHitratePreRenewal {
		t.Fatalf("equal HIT and FLEE = %d, want the 80 base", got)
	}
}

// TestFloorItemLifetimeIsADropConstant keeps the two drop constants honest:
// the roll denominator and the item lifetime.
func TestFloorItemLifetimeIsADropConstant(t *testing.T) {
	if dropRollBase != 10000 {
		t.Fatalf("dropRollBase = %d, want 10000 (mob.cpp:3335)", dropRollBase)
	}
	if flooritemLifetime != 60000 {
		t.Fatalf("flooritemLifetime = %d, want 60000 (drops.conf:14)", flooritemLifetime)
	}
}

// TestRespawnDelayIsShardTime documents the one place a test can advance time
// without a network: the shard clock.
func TestRespawnDelayIsShardTime(t *testing.T) {
	if TickInterval != 20 {
		t.Fatalf("TickInterval = %d, want 20 ms", TickInterval)
	}
	_ = time.Millisecond
}

// TestIgnoreMeleeTakesOneDamage pins battle_calc_attack_plant for mobs carrying
// Modes: IgnoreMelee: true: connecting hits (normal or critical) deal exactly
// 1 damage, while misses still deal 0.
func TestIgnoreMeleeTakesOneDamage(t *testing.T) {
	attacker := &stats{level: 50, dex: 50, hit: 100, batk: 80, atkMin: 120, atkMax: 120, cri: 100, player: true}
	plant := mobStats(data.Mob{
		Level: 1, HP: 10, Agi: 1, Vit: 1, Dex: 1,
		Modes: map[string]bool{"IgnoreMelee": true},
	})
	if !plant.ignoreMelee {
		t.Fatal("mobStats did not preserve Modes.IgnoreMelee")
	}
	// Normal hit: roll[0]=999 (no lucky dodge), roll[1]=999 (no crit), roll[2]=0 (hit).
	if got := resolveMelee(attacker, &plant, [4]int32{999, 999, 0, 0}); !got.Hit || got.Damage != 1 {
		t.Fatalf("plant normal hit = %+v, want hit for 1", got)
	}
	// Critical hit: still capped at 1 damage.
	if got := resolveMelee(attacker, &plant, [4]int32{999, 0, 0, 0}); !got.Hit || !got.Critical || got.Damage != 1 {
		t.Fatalf("plant critical hit = %+v, want crit hit for 1", got)
	}
	// Miss: hit chance clamped to 5..100, so roll[2]=99 misses against high FLEE.
	evasive := plant
	evasive.flee = 300
	if got := resolveMelee(attacker, &evasive, [4]int32{999, 999, 99, 0}); got.Hit || got.Damage != 0 {
		t.Fatalf("plant miss = %+v, want miss for 0", got)
	}
}

func TestApplyCombatModifiers(t *testing.T) {
	attr := data.DefaultAttrTable()
	attr[0][0][8] = 25 // Neutral -> Ghost1 = 25%
	attr[3][0][8] = 0  // Neutral -> Ghost4 = 0%
	sizes := data.SizeTable{"dagger": {100, 75, 50}}
	s := &Shard{attrFix: &attr, sizeFix: sizes}

	pc := &stats{player: true, weaponSubType: "Dagger", element: "Neutral", elementLevel: 1}
	ghost1 := &stats{element: "Ghost", elementLevel: 1, size: "Large"}
	res := meleeAttack{Hit: true, Damage: 100}
	s.applyCombatModifiers(pc, ghost1, &res)
	// 100 * 50% (Dagger vs Large) = 50; 50 * 25% (Neutral vs Ghost1) = 12.
	if res.Damage != 12 {
		t.Fatalf("Damage(Dagger->Large Ghost1) = %d, want 12", res.Damage)
	}

	ghost4 := &stats{element: "Ghost", elementLevel: 4, size: "Small"}
	res = meleeAttack{Hit: true, Damage: 100}
	s.applyCombatModifiers(pc, ghost4, &res)
	if res.Damage != 0 {
		t.Fatalf("Damage(Neutral->Ghost4) = %d, want 0", res.Damage)
	}
}

func TestDeathExpPenalty(t *testing.T) {
	_, expTbl, _ := levelTables(t)
	s := &Shard{exp: expTbl}
	e := &entity{
		kind: kindPlayer,
		char: persistence.Character{
			Class:     0,
			BaseLevel: 10,
			JobLevel:  5,
			BaseExp:   1000,
			JobExp:    1, // floor test: loss exceeds current JobExp
		},
	}
	nextBase := s.expToNextBase(data.JobName(0), 10)
	wantBase := e.char.BaseExp - nextBase*deathPenaltyBase/deathPenaltyDen
	s.applyDeathExpPenalty(e)
	if e.char.BaseExp != wantBase {
		t.Fatalf("BaseExp after death = %d, want %d (nextBase=%d)", e.char.BaseExp, wantBase, nextBase)
	}
	if e.char.JobExp != 0 {
		t.Fatalf("JobExp after death = %d, want 0 (floored)", e.char.JobExp)
	}
}
