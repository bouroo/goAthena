package world

import (
	"context"
	"encoding/binary"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
)

// forkMobs loads the fork's pre-re mob database, or skips. The fight tests need
// real rows so a Poring's HP, attack and exp are the shipped ones.
func forkMobs(t *testing.T) (*data.Mobs, *data.Items) {
	t.Helper()
	const dir = "../../third_party/rathenaThailand/db/pre-re"
	if _, err := os.Stat(filepath.Join(dir, "mob_db.yml")); err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	root, err := data.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	mobs, err := root.LoadMobs(items)
	if err != nil {
		t.Fatalf("LoadMobs: %v", err)
	}
	return mobs, items
}

// fightShard is a manual-tick shard with one Poring spawn on a flat map.
func fightShard(t *testing.T, spawns ...SpawnPoint) *Shard {
	t.Helper()
	mobs, items := forkMobs(t)
	const m = "flat"
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := NewShard(ctx, ShardConfig{
		Grids:       map[string]*mapcache.Map{m: flatGrid(m)},
		Spawns:      spawns,
		Mobs:        mobs,
		Items:       items,
		Log:         slog.New(slog.DiscardHandler),
		ManualTicks: true,
		Debug:       true,
	})
	t.Cleanup(func() { s.Call(func() {}) })
	return s
}

// hero is the character the fight tests enter with: the same matrix the formula
// goldens pin, with enough HP to survive a Poring's worst hit.
func hero() Player {
	return Player{
		ID: 2000001, CharID: 150000, Name: "Hero", Map: "flat",
		Sess: nullSession(), X: 10, Y: 10, Dir: dirSouth,
		Char: persistence.Character{
			CharID: 150000, AccountID: 2000001, Name: "Hero",
			BaseLevel: 12, Str: 9, Agi: 8, Vit: 7, Int: 6, Dex: 5, Luk: 4,
			MaxHP: 40, HP: 40, MaxSP: 11, SP: 11,
			SaveMap: "flat", SaveX: 10, SaveY: 10,
		},
	}
}

// mobAt places the shard's only mob on a cell, so a test controls the range.
func mobAt(t *testing.T, s *Shard, x, y uint16) *entity {
	t.Helper()
	var out *entity
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob {
				e.x, e.y = x, y
				e.m.grid.move(e.id, int(x), int(y))
				out = e
			}
		}
	})
	if out == nil {
		t.Fatal("no mob on the shard")
	}
	return out
}

// TestMeleeKillGrantsExpAndDrops is the milestone's fight in one test: a player
// attacks a Poring until it dies, the mob's HP reaches 0, the killer's exp
// rises by the row's BaseExp/JobExp, the drop table's items hit the floor and
// the respawn timer brings the mob back.
//
// The loop is bounded: the shard's cooldown is a real gate, so the test
// advances shard time between swings instead of waiting on a wall clock.
func TestMeleeKillGrantsExpAndDrops(t *testing.T) {
	m := "flat"
	s := fightShard(t, SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1, DelayMS: 5000})
	s.AddPlayer(hero())
	mob := mobAt(t, s, 11, 10) // adjacent: inside a bare hand's range 1
	mobID := mob.id

	baseBefore, jobBefore := s.playerExp(2000001)
	swings := 0
	for ; swings < 400; swings++ {
		hp, dead := s.mobState(mobID)
		if dead || hp == 0 && !s.mobPresent(mobID) {
			break
		}
		s.Attack(2000001, mobID)
		if _, dead := s.mobState(mobID); dead {
			break
		}
		s.Advance(200 * time.Millisecond)
	}
	if _, dead := s.mobState(mobID); !dead {
		t.Fatalf("Poring survived %d swings", swings)
	}

	// Experience: the Poring's row is BaseExp 2, JobExp 1, and a single
	// killer gets the whole grant (mob.cpp:3180 with per = 1).
	baseAfter, jobAfter := s.playerExp(2000001)
	if baseAfter-baseBefore != 2 || jobAfter-jobBefore != 1 {
		t.Fatalf("exp gained = base %d job %d, want base 2 job 1",
			baseAfter-baseBefore, jobAfter-jobBefore)
	}

	// The drop table: Poring's rows are all below 10000 except none, so a
	// kill drops a random subset. Every item must be one of its own rows.
	drops := s.droppedItemsOn(m)
	if len(drops) > len(poringDropIDs) {
		t.Fatalf("dropped %d items, want at most the table's %d", len(drops), len(poringDropIDs))
	}
	for _, id := range drops {
		if !poringDropIDs[id] {
			t.Fatalf("dropped item %d, which is not on Poring's table %v", id, poringDropIDs)
		}
	}

	// The respawn timer: the mob is gone, then back after its delay.
	if n := s.mobsOn(m); n != 0 {
		t.Fatalf("mobs after death = %d, want 0", n)
	}
	s.Advance(4980 * time.Millisecond)
	if n := s.mobsOn(m); n != 0 {
		t.Fatalf("mobs at 4980 ms = %d, want 0", n)
	}
	s.Advance(40 * time.Millisecond)
	if n := s.mobsOn(m); n != 1 {
		t.Fatalf("mobs after 5020 ms = %d, want 1", n)
	}
}

// poringDropIDs is Poring's drop table from db/pre-re/mob_db.yml:1002,
// resolved through the item database by LoadMobs. The table lists Apple twice
// (rates 1000 and 150), which is legal: the fork rolls each row on its own.
var poringDropIDs = map[uint32]bool{
	909:  true, // Jellopy 7000
	1202: true, // Knife_ 100
	938:  true, // Sticky_Mucus 400
	512:  true, // Apple 1000 and Apple 150
	713:  true, // Empty_Bottle 1500
	619:  true, // Unripe_Apple 20
	4001: true, // Poring_Card 1
}

// TestMobRetaliates paints the other half of a fight: a mob that is hit attacks
// back on its own cadence, and its damage lands on the player's HP.
func TestMobRetaliates(t *testing.T) {
	m := "flat"
	s := fightShard(t, SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1})
	s.AddPlayer(hero())
	mob := mobAt(t, s, 11, 10)

	hpBefore := s.playerHP(2000001)
	if hpBefore != 40 {
		t.Fatalf("player HP = %d, want 40", hpBefore)
	}
	s.Attack(2000001, mob.id)

	// The Poring's adelay is 1872 ms (AttackDelay, above its AttackMotion
	// 672), so one swing is due inside 1900 ms and not before the cooldown.
	s.Advance(1000 * time.Millisecond)
	if hp := s.playerHP(2000001); hp != hpBefore {
		t.Fatalf("player HP = %d after 1000 ms, want %d (the mob's adelay is 1872)", hp, hpBefore)
	}
	s.Advance(1000 * time.Millisecond)
	hpAfter := s.playerHP(2000001)
	if hpAfter >= hpBefore {
		t.Fatalf("player HP = %d after 2000 ms, want it to have taken the mob's hit", hpAfter)
	}
	// The Poring's attack is 7..9 (rnd over Attack 7..Attack2 10) with batk 0
	// (enable_baseatk excludes BL_MOB), minus the hero's DEF 0 and VIT 7
	// vitality roll of 5, floored at 1: 2..4.
	if dmg := hpBefore - hpAfter; dmg < 2 || dmg > 4 {
		t.Fatalf("mob hit for %d, want 2..4 (7..9 raw - vitality 5)", dmg)
	}
}

// TestPlayerDeathAndRestart is the death path: the mob kills the player, the
// player vanishes from the area and stops being a target, and CZ_RESTART puts
// it back at its save point with full HP.
func TestPlayerDeathAndRestart(t *testing.T) {
	m := "flat"
	s := fightShard(t, SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1})
	p := hero()
	p.Char.MaxHP, p.Char.HP = 12, 12 // two Poring hits
	s.AddPlayer(p)
	mob := mobAt(t, s, 11, 10)

	// Hit the mob so it retaliates, then let it win.
	s.Attack(2000001, mob.id)
	for range 20 {
		s.Advance(2000 * time.Millisecond)
		if s.playerDead(2000001) {
			break
		}
	}
	if !s.playerDead(2000001) {
		t.Fatal("the Poring never killed the player")
	}
	// A dead player is no target: an attack request from it is dropped.
	s.Attack(2000001, mob.id)

	x, y, mapName, ok := s.Restart(2000001)
	if !ok {
		t.Fatal("CZ_RESTART on a dead player was refused")
	}
	if mapName != m || x != 10 || y != 10 {
		t.Fatalf("respawn at %s %d,%d, want flat 10,10 (the save point)", mapName, x, y)
	}
	if s.playerDead(2000001) {
		t.Fatal("player is still dead after the restart")
	}
	if hp := s.playerHP(2000001); hp != 12 {
		t.Fatalf("player HP after respawn = %d, want the maximum 12", hp)
	}
	// A living player is refused, which is pc_respawn's `if (!pc_isdead) return`.
	if _, _, _, ok := s.Restart(2000001); ok {
		t.Fatal("CZ_RESTART on a living player was accepted")
	}
}

// TestAttackCooldownLimitsSpam proves the client cannot attack faster than the
// fork allows: two requests inside one amotion window deal one hit.
func TestAttackCooldownLimitsSpam(t *testing.T) {
	m := "flat"
	s := fightShard(t, SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1})
	s.AddPlayer(hero())
	mob := mobAt(t, s, 11, 10)

	hpBefore := s.mobHP(mob.id)
	s.Attack(2000001, mob.id)
	hpAfterFirst := s.mobHP(mob.id)
	if hpAfterFirst == hpBefore {
		t.Fatal("the first attack dealt no damage")
	}
	// A second request at the same shard time is dropped by the cooldown; the
	// player's amotion is 482 ms.
	s.Attack(2000001, mob.id)
	if got := s.mobHP(mob.id); got != hpAfterFirst {
		t.Fatalf("mob HP = %d after a second immediate attack, want %d (cooldown)", got, hpAfterFirst)
	}
	// Past the cooldown it lands again.
	s.Advance(500 * time.Millisecond)
	s.Attack(2000001, mob.id)
	if got := s.mobHP(mob.id); got == hpAfterFirst {
		t.Fatal("an attack after the cooldown dealt no damage")
	}
}

// TestAttackOutOfRangeDealsNothing keeps battle_check_range honest: a target
// two cells away is not hit by a bare hand.
func TestAttackOutOfRangeDealsNothing(t *testing.T) {
	m := "flat"
	s := fightShard(t, SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1})
	s.AddPlayer(hero())
	mob := mobAt(t, s, 12, 10) // two cells east

	before := s.mobHP(mob.id)
	s.Attack(2000001, mob.id)
	if got := s.mobHP(mob.id); got != before {
		t.Fatalf("mob HP = %d after an out-of-range attack, want %d", got, before)
	}
}

// TestDeliberatelyUnportedModifiers is a guard for the handoff's skip list: if
// someone adds a size multiplier or an element table to the melee path, this
// fails and forces the docs to change with it.
func TestDeliberatelyUnportedModifiers(t *testing.T) {
	poring := mobStats(data.Mob{Attack: 7, Attack2: 10, Level: 1, Dex: 6, Luk: 30, Agi: 1, Vit: 1})
	// A Small target (Poring is Medium in the pre-re table, but a size
	// multiplier would still be visible here): size modifiers are 100.
	if got := weaponDamage(&poring, false, 0); got != poring.atkMin+poring.batk {
		t.Fatalf("weaponDamage = %d: a size modifier leaked into the roll", got)
	}
}

// syntheticMob overrides one mob's row, so a test can drive a table it controls
// without touching mob_db.yml.
func (s *Shard) syntheticMob(id uint32, m data.Mob) {
	s.mobs.Set(id, m)
}

// killAndCollect spawns a fresh mob of id, kills it, and returns the set of
// items its death left on the floor.
func (s *Shard) killAndCollect(t *testing.T, id uint32, mapName string) map[uint32]bool {
	t.Helper()
	s.Call(func() {
		sp := &spawnState{point: SpawnPoint{Map: mapName, MobID: id, Name: "Synthetic", Count: 1}}
		s.spawnMob(sp)
		for _, e := range s.ents {
			if e.kind == kindMob && e.id == s.nextMob-1 {
				e.lastHit = 2000001
				e.hp = 1
				s.damage(e, 1)
				return
			}
		}
	})
	out := map[uint32]bool{}
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindItem {
				out[e.itemID] = true
			}
		}
	})
	return out
}

// ---- small shard probes used by the tests above ----

func (s *Shard) playerExp(accountID uint32) (base, job uint64) {
	s.Call(func() {
		if e, ok := s.ents[accountID]; ok {
			base, job = e.char.BaseExp, e.char.JobExp
		}
	})
	return base, job
}

func (s *Shard) playerHP(accountID uint32) (hp int32) {
	s.Call(func() {
		if e, ok := s.ents[accountID]; ok {
			hp = e.hp
		}
	})
	return hp
}

func (s *Shard) playerDead(accountID uint32) (dead bool) {
	s.Call(func() {
		if e, ok := s.ents[accountID]; ok {
			dead = e.dead
		}
	})
	return dead
}

func (s *Shard) mobHP(id uint32) (hp int32) {
	s.Call(func() {
		if e, ok := s.ents[id]; ok {
			hp = e.hp
		}
	})
	return hp
}

// mobState reports a mob's HP and whether it is dead or gone. A mob that died
// is removed from ents by killMob, so a gone mob counts as dead.
func (s *Shard) mobState(id uint32) (hp int32, dead bool) {
	s.Call(func() {
		e, ok := s.ents[id]
		if !ok {
			dead = true
			return
		}
		hp, dead = e.hp, e.dead
	})
	return hp, dead
}

func (s *Shard) mobPresent(id uint32) (ok bool) {
	s.Call(func() { _, ok = s.ents[id] })
	return ok
}

func (s *Shard) droppedItemsOn(mapName string) (ids []uint32) {
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindItem && e.m.name == mapName {
				ids = append(ids, e.itemID)
			}
		}
	})
	return ids
}

// TestTwoClientsSeeADamagePacket is the wire proof of the melee path: two real
// TCP clients enter, A attacks the mob both can see, and both receive the same
// ZC_NOTIFY_ACT (0x08C8) with A as the source and the mob as the target.
//
// The client that did not attack is the point: clif_damage sends with AREA, so
// the packet has to reach every client in the victim's square, not just the
// attacker's.
func TestTwoClientsSeeADamagePacket(t *testing.T) {
	mobs, items := forkMobs(t)
	gs, _, shard := newServerCombat(t, nil, items, mobs, SpawnPoint{
		Map: testMap, MobID: 1002, Name: "Poring", X: 6, Y: 6, Count: 1,
	})
	a, b := dial(t, gs), dial(t, gs)
	enter(t, a)
	// B enters at its stored cell 6,5, so both are inside the mob's square.
	enterAs(t, b, testAccountID2, testCharID2, 6, 5)

	// Drain each client's area burst up to the mob's entry, and remember the
	// mob's id from A's view.
	mobID := uint32(0)
	for mobID == 0 {
		opcode, body := readPacket(t, a)
		if opcode == protocol.HeaderZCNotifyStandEntry {
			mobID = binary.LittleEndian.Uint32(body[1:])
		}
	}
	// A's own attack request against the mob.
	req := make([]byte, 7)
	binary.LittleEndian.PutUint32(req, mobID)
	req[6] = protocol.ActDamage
	write(t, a, protocol.HeaderCZActionRequest, req)

	// Both clients get the damage packet. The mob does not retaliate inside
	// the same shard instant, so nothing else is in flight yet.
	for _, c := range []struct {
		name string
		conn net.Conn
	}{{"attacker", a}, {"bystander", b}} {
		opcode, body := readDamage(t, c.conn)
		if opcode != protocol.HeaderZCNotifyAct {
			t.Fatalf("%s: opcode = 0x%04X, want ZC_NOTIFY_ACT", c.name, opcode)
		}
		// Body offsets are the packet's minus its 2-byte opcode:
		// srcID@0 targetID@4 serverTick@8 ...
		if got := binary.LittleEndian.Uint32(body); got != testAccountID {
			t.Fatalf("%s: srcID = %d, want the attacker %d", c.name, got, testAccountID)
		}
		if got := binary.LittleEndian.Uint32(body[4:]); got != mobID {
			t.Fatalf("%s: targetID = %d, want the mob %d", c.name, got, mobID)
		}
		if body[27] != protocol.ActDamage && body[27] != protocol.ActCritical {
			t.Fatalf("%s: act type = %d, want damage (0) or critical (10)", c.name, body[27])
		}
		damage := int32(binary.LittleEndian.Uint32(body[20:])) //nolint:gosec // signed damage
		if damage < 1 {
			t.Fatalf("%s: damage = %d, want a connecting hit", c.name, damage)
		}
	}

	// The shard saw the damage too, not just the wire.
	if hp := shard.mobHP(mobID); hp >= 50 {
		t.Fatalf("mob HP = %d after one hit, want below its 50", hp)
	}
}

// readDamage reads one ZC_NOTIFY_ACT (34 bytes) off a client, skipping the
// other area packets that may still be arriving.
func readDamage(t *testing.T, conn net.Conn) (uint16, []byte) {
	t.Helper()
	for range 32 {
		opcode, body := readPacket(t, conn)
		if opcode == protocol.HeaderZCNotifyAct {
			return opcode, body
		}
	}
	t.Fatal("no ZC_NOTIFY_ACT arrived")
	return 0, nil
}

// TestDropRatesRollPerRow proves the drop roll's two deterministic ends without
// relying on the table: a rate of 10000 always drops and a rate of 1 never does
// within a bounded number of kills of a two-row table.
//
// mob_db's Poring table has no 10000 row, so the shardconfig fallback and a
// synthetic table stand in: what is under test is the roll (`rnd()%10000 >=
// rate`, src/map/mob.cpp:3335), not the data.
func TestDropRatesRollPerRow(t *testing.T) {
	m := "flat"
	s := fightShard(t, SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1})
	// Install a two-row table: one guaranteed row and one impossible row.
	s.Call(func() {
		synthetic := data.Mob{
			ID: 1002, Level: 1, HP: 10, Attack: 1, Attack2: 1, Agi: 1, Dex: 1, Luk: 1,
			AttackRange: 1, AttackDelay: 1000, AttackMotion: 500,
			Drops: []data.MobDrop{
				{Item: "Jellopy", ID: 909, Rate: dropRollBase},
				{Item: "Poring_Card", ID: 4001, Rate: 1},
			},
		}
		s.syntheticMob(1002, synthetic)
	})
	for range 40 {
		drops := s.killAndCollect(t, 1002, m)
		if _, ok := drops[909]; !ok {
			t.Fatal("a rate-10000 row did not drop")
		}
		if _, ok := drops[4001]; ok {
			t.Fatal("a rate-1 row dropped; the roll is not per-row")
		}
	}
}
