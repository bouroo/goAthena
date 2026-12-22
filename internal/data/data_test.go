package data

import (
	"os"
	"path/filepath"
	"testing"
)

// forkDB is the Thai Classic (pre-renewal) tree that ships with the fork. Tests
// that need it skip when the submodule is not checked out.
const forkDB = "../../third_party/rathenaThailand/db/pre-re"

func openFork(t *testing.T) Root {
	t.Helper()
	if _, err := os.Stat(filepath.Join(forkDB, "mob_db.yml")); err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	root, err := Open(forkDB)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return root
}

func TestOpenRejectsNonDBDirectory(t *testing.T) {
	if _, err := Open(t.TempDir()); err == nil {
		t.Fatal("Open: want an error for an empty directory")
	}
}

func TestLoadItemsFromFork(t *testing.T) {
	root := openFork(t)
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	if items.Len() < 1000 {
		t.Fatalf("loaded %d items, want the full pre-re database", items.Len())
	}

	// Red Potion: the regression anchor for the usable-category merge.
	red, ok := items.Get(501)
	if !ok {
		t.Fatal("item 501 (Red_Potion) missing")
	}
	if red.Name != "Red Potion" || red.Type != ItemTypeHealing || red.Buy != 50 || red.Weight != 70 {
		t.Fatalf("item 501 = %+v", red)
	}

	// An equip-category item proves all three files merge into one table.
	if _, ok := items.Get(1201); !ok { // Knife
		t.Fatal("item 1201 (Knife) missing: the equip file did not merge")
	}
	if _, ok := items.Get(909); !ok { // Jellopy, etc category
		t.Fatal("item 909 (Jellopy) missing: the etc file did not merge")
	}
}

func TestLoadMobsFromFork(t *testing.T) {
	root := openFork(t)
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	mobs, err := root.LoadMobs(items)
	if err != nil {
		t.Fatalf("LoadMobs: %v", err)
	}
	if mobs.Len() < 500 {
		t.Fatalf("loaded %d mobs, want the full pre-re database", mobs.Len())
	}
	poring, ok := mobs.Get(1002)
	if !ok {
		t.Fatal("mob 1002 (Poring) missing")
	}
	if poring.HP != 50 || poring.BaseExp != 2 || poring.Level != 1 {
		t.Fatalf("Poring = %+v", poring)
	}
	if got := poring.AttackMax(); got < poring.AttackMin() {
		t.Fatalf("AttackMax %d < AttackMin %d", got, poring.AttackMin())
	}
}

func TestAttackMaxFallsBackToFixedHit(t *testing.T) {
	// A mob with no Attack2 rolls its Attack alone; rAthena treats 0 as "same".
	m := Mob{Attack: 30}
	if got := m.AttackMax(); got != 30 {
		t.Fatalf("AttackMax = %d, want 30", got)
	}
	m.Attack2 = 47
	if got := m.AttackMax(); got != 47 {
		t.Fatalf("AttackMax = %d, want 47", got)
	}
}

func TestLoadExpFromFork(t *testing.T) {
	root := openFork(t)
	exp, err := root.LoadExp()
	if err != nil {
		t.Fatalf("LoadExp: %v", err)
	}
	// Novice level 1 → 2 is 9 base exp in the fork's pre-renewal table.
	if got := exp.BaseToNextLevel("Novice", 1); got != 9 {
		t.Fatalf("novice base exp 1→2 = %d, want 9", got)
	}
	// Monotonic at the low end is a cheap sanity check on the row parsing.
	if a, b := exp.BaseToNextLevel("Novice", 5), exp.BaseToNextLevel("Novice", 6); b <= a {
		t.Fatalf("base exp not increasing: %d then %d", a, b)
	}
	// Past the table there is no next level.
	if got := exp.BaseToNextLevel("Novice", 9999); got != 0 {
		t.Fatalf("base exp past the table = %d, want 0", got)
	}
	if got := exp.BaseToNextLevel("Novice", 0); got != 0 {
		t.Fatalf("base exp for level 0 = %d, want 0", got)
	}
}

func TestJobNameCoversFirstClasses(t *testing.T) {
	for id, want := range map[uint16]string{
		0: "Novice", 1: "Swordman", 2: "Mage", 3: "Archer",
		4: "Acolyte", 5: "Merchant", 6: "Thief",
	} {
		if got := JobName(id); got != want {
			t.Errorf("JobName(%d) = %q, want %q", id, got, want)
		}
	}
	// Unknown ids fall back to the novice row rather than failing a lookup.
	if got := JobName(4001); got != "Novice" {
		t.Errorf("JobName(4001) = %q, want Novice", got)
	}
}

// TestMobDropsResolveAegisNames is the drop-table wiring: mob_db.yml names its
// drops, the loader resolves them to ids through the item database, and the
// rate is kept in its per-10000 scale (src/map/mob.cpp:7118, :3335).
func TestMobDropsResolveAegisNames(t *testing.T) {
	root := openFork(t)
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	mobs, err := root.LoadMobs(items)
	if err != nil {
		t.Fatalf("LoadMobs: %v", err)
	}
	poring, ok := mobs.Get(1002)
	if !ok {
		t.Fatal("mob 1002 (Poring) missing")
	}
	if len(poring.Drops) == 0 {
		t.Fatal("Poring has no drop table")
	}
	byID := map[uint32]int{}
	for _, d := range poring.Drops {
		if d.ID == 0 {
			t.Fatalf("drop %q did not resolve to an item id", d.Item)
		}
		if d.Rate <= 0 || d.Rate > 10000 {
			t.Fatalf("drop %q rate %d is outside 1..10000", d.Item, d.Rate)
		}
		byID[d.ID] = d.Rate
	}
	// Jellopy 909 at 7000/10000 and the Poring Card 4001 at 1/10000 are the
	// two ends of the table.
	if got := byID[909]; got != 7000 {
		t.Fatalf("Jellopy rate = %d, want 7000", got)
	}
	if got := byID[4001]; got != 1 {
		t.Fatalf("Poring Card rate = %d, want 1", got)
	}
	// A rate of exactly 10000 is a guaranteed drop, which the shard's roll
	// honours (`rnd() % 10000 >= 10000` never passes).
	for _, d := range poring.Drops {
		if d.Rate == 10000 {
			t.Logf("guaranteed drop: %s (%d)", d.Item, d.ID)
		}
	}
}

// TestMobDropCapAndFiltering pins the loader's bounds: a name the item database
// does not know is skipped, a rate above 10000 is capped, and no more than
// MAX_MOB_DROP rows survive.
func TestMobDropCapAndFiltering(t *testing.T) {
	root := openFork(t)
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	rows := []MobDrop{{Item: "Jellopy", Rate: 7000}}
	for i := range 20 {
		rows = append(rows, MobDrop{Item: "No_Such_Item", Rate: 100 + i})
	}
	rows = append(rows, MobDrop{Item: "Poring_Card", Rate: 999999})
	got := resolveDrops(rows, items)
	if len(got) != 2 {
		t.Fatalf("resolved %d rows, want 2 (Jellopy and the capped Poring Card)", len(got))
	}
	if got[0].ID != 909 || got[0].Rate != 7000 {
		t.Fatalf("first row = %+v, want Jellopy 909 at 7000", got[0])
	}
	if got[1].ID != 4001 || got[1].Rate != 10000 {
		t.Fatalf("second row = %+v, want Poring Card 4001 capped to 10000", got[1])
	}
	// No item database means no resolved drops, never a panic.
	if n := len(resolveDrops(rows, nil)); n != 0 {
		t.Fatalf("resolveDrops(nil) returned %d rows, want 0", n)
	}
}

// TestItemsByAegisName covers the new lookup the drop resolution needs.
func TestItemsByAegisName(t *testing.T) {
	root := openFork(t)
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	for name, want := range map[string]uint32{
		"Jellopy": 909, "Knife_": 1202, "Unripe_Apple": 619, "Poring_Card": 4001,
	} {
		if got, ok := items.ByAegisName(name); !ok || got != want {
			t.Errorf("ByAegisName(%q) = %d (ok %v), want %d", name, got, ok, want)
		}
	}
	if _, ok := items.ByAegisName("No_Such_Item"); ok {
		t.Error("ByAegisName resolved an unknown name")
	}
}

// TestItemLocationsToEquipMask pins the Locations map against the fork's
// equip_pos bits (src/common/mmo.hpp:336-362): the Knife is Right_Hand (0x2)
// and the Cotton Shirt Armor (0x10), the two start items.
func TestItemLocationsToEquipMask(t *testing.T) {
	root := openFork(t)
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	knife, ok := items.Get(1201)
	if !ok {
		t.Fatal("item 1201 (Knife) missing")
	}
	if got := knife.EquipMask(); got != 0x000002 {
		t.Fatalf("Knife equip mask = 0x%X, want EQP_HAND_R 0x2", got)
	}
	if knife.WeaponLevel != 1 || knife.WeaponType() != "Dagger" {
		t.Fatalf("Knife = %+v, want weapon level 1, Dagger", knife)
	}
	shirt, ok := items.Get(2301)
	if !ok {
		t.Fatal("item 2301 (Cotton_Shirt) missing")
	}
	if got := shirt.EquipMask(); got != 0x000010 {
		t.Fatalf("Cotton Shirt equip mask = 0x%X, want EQP_ARMOR 0x10", got)
	}
	// A usable item has no equip slot at all.
	if red, ok := items.Get(501); !ok || red.EquipMask() != 0 {
		t.Fatalf("Red Potion equip mask = 0x%X, want 0", red.EquipMask())
	}
}

// TestJobStatsMaxWeight is the job_stats.yml load: Novice takes the file's
// default 20000 (job_stats.yml:88-89), Swordman its own 28000 (:103-107).
func TestJobStatsMaxWeight(t *testing.T) {
	root := openFork(t)
	jobs, err := root.LoadJobs()
	if err != nil {
		t.Fatalf("LoadJobs: %v", err)
	}
	if got := jobs.MaxWeight("Novice"); got != 20000 {
		t.Fatalf("Novice MaxWeight = %d, want the 20000 default", got)
	}
	if got := jobs.MaxWeight("Swordman"); got != 28000 {
		t.Fatalf("Swordman MaxWeight = %d, want 28000", got)
	}
	if got := jobs.MaxWeight("NoSuchJob"); got != 0 {
		t.Fatalf("unknown job MaxWeight = %d, want 0", got)
	}
	// job_aspd.yml: a Novice's fist is 500 ms and a dagger 650, which the
	// status window reports as ASPD.
	if got := jobs.BaseASPD("Novice", "Fist"); got != 500 {
		t.Fatalf("Novice Fist ASPD = %d, want 500", got)
	}
	if got := jobs.BaseASPD("Novice", "Dagger"); got != 650 {
		t.Fatalf("Novice Dagger ASPD = %d, want 650", got)
	}
}

// TestParseHeal covers the v1 script ceiling: exactly `itemheal <hp>,<sp>`
// with integer or rand(a,b) arguments (db/pre-re/item_db_usable.yml:93-99).
func TestParseHeal(t *testing.T) {
	red, ok := ParseHeal("itemheal rand(45,65),0;")
	if !ok {
		t.Fatal("Red Potion script did not parse")
	}
	if red.HP.Min != 45 || red.HP.Max != 65 || red.SP.Min != 0 || red.SP.Max != 0 {
		t.Fatalf("Red Potion heal = %+v, want HP 45..65 SP 0", red)
	}
	if got := red.HP.Roll(func(lo, _ int) int { return lo }); got != 45 {
		t.Fatalf("roll at the low end = %d, want 45", got)
	}
	fixed, ok := ParseHeal("itemheal 30,10;")
	if !ok || fixed.HP.Min != 30 || fixed.HP.Max != 30 || fixed.SP.Min != 10 {
		t.Fatalf("fixed heal = %+v (ok %v), want HP 30 SP 10", fixed, ok)
	}
	for _, bad := range []string{
		"", "itemheal rand(1);", "itemheal rand(1,2,3),0;", "itemheal heal(1),0;",
		"bonus bStr,1;", "itemheal rand(a,b),0;",
	} {
		if _, ok := ParseHeal(bad); ok {
			t.Errorf("ParseHeal(%q) succeeded, want a refusal", bad)
		}
	}
}

func TestStatPointsLoadAndGain(t *testing.T) {
	dir := t.TempDir()
	raw := `Header:
  Type: STATPOINT_DB
  Version: 1
Body:
  - Level: 1
    Points: 48
  - Level: 2
    Points: 51
  - Level: 3
    Points: 54
  - Level: 4
    Points: 54
`
	if err := os.WriteFile(filepath.Join(dir, "statpoint.yml"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	sp, err := (Root{Dir: dir}).LoadStatPoints()
	if err != nil {
		t.Fatalf("LoadStatPoints: %v", err)
	}
	if got := sp.At(2); got != 51 {
		t.Fatalf("At(2) = %d, want 51", got)
	}
	if got := sp.Gain(1); got != 3 {
		t.Fatalf("Gain(1) = %d, want 3", got)
	}
	if got := sp.Gain(3); got != 0 {
		t.Fatalf("Gain(3) = %d, want 0", got)
	}
	if got := sp.Gain(99); got != 0 {
		t.Fatalf("Gain(99) = %d, want 0", got)
	}
	var nilSP *StatPoints
	if nilSP.At(1) != 0 || nilSP.Gain(1) != 0 {
		t.Fatal("nil StatPoints must return 0")
	}
}

func TestJobStatsBasePointsAndMaxLevel(t *testing.T) {
	dir := t.TempDir()
	jobStats := `Header:
  Type: JOB_STATS
  Version: 1
Body:
  - Jobs:
      Novice: true
    MaxWeight: 20000
    MaxBaseLevel: 99
    HpIncrease: 500
    HpFactor: 0
    SpIncrease: 100
    SpFactor: 0
  - Jobs:
      Swordman: true
    HpIncrease: 500
    HpFactor: 70
    SpIncrease: 200
    SpFactor: 0
`
	basePoints := `Header:
  Type: JOB_STATS
  Version: 1
Body:
  - Jobs:
      Novice: true
    BaseHp:
      - Level: 1
        Hp: 40
      - Level: 2
        Hp: 45
    BaseSp:
      - Level: 1
        Sp: 11
      - Level: 2
        Sp: 12
`
	if err := os.WriteFile(filepath.Join(dir, "job_stats.yml"), []byte(jobStats), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "job_basepoints.yml"), []byte(basePoints), 0o600); err != nil {
		t.Fatal(err)
	}
	jobs, err := (Root{Dir: dir}).LoadJobs()
	if err != nil {
		t.Fatalf("LoadJobs: %v", err)
	}
	if got := jobs.MaxBaseLevel("Novice"); got != 99 {
		t.Fatalf("Novice MaxBaseLevel = %d, want 99", got)
	}
	if got := jobs.MaxBaseLevel("Swordman"); got != maxLevel {
		t.Fatalf("Swordman MaxBaseLevel = %d, want %d", got, maxLevel)
	}
	if got := jobs.BaseHP("Novice", 0); got != 0 {
		t.Fatalf("BaseHP(0) = %d, want 0", got)
	}
	if got := jobs.BaseSP("Novice", 0); got != 0 {
		t.Fatalf("BaseSP(0) = %d, want 0", got)
	}
	if got := jobs.BaseHP("Novice", 2); got != 45 {
		t.Fatalf("Novice BaseHP(2) = %d, want 45", got)
	}
	if got := jobs.BaseSP("Novice", 2); got != 12 {
		t.Fatalf("Novice BaseSP(2) = %d, want 12", got)
	}
	// Fallback formula path for a job without BaseHp/BaseSp rows.
	// Level 2: 35 + floor(2*500/100) + floor(70/100*2 + 0.5) = 35 + 10 + 1 = 46.
	if got := jobs.BaseHP("Swordman", 2); got != 46 {
		t.Fatalf("Swordman BaseHP(2) = %d, want 46", got)
	}
	// Level 2: 10 + floor(2*200/100) = 14.
	if got := jobs.BaseSP("Swordman", 2); got != 14 {
		t.Fatalf("Swordman BaseSP(2) = %d, want 14", got)
	}
	// Default increase fallback when no row claims the job.
	if got := jobs.BaseHP("Unknown", 1); got != 40 {
		t.Fatalf("Unknown BaseHP(1) = %d, want 40", got)
	}
	if got := jobs.BaseSP("Unknown", 1); got != 11 {
		t.Fatalf("Unknown BaseSP(1) = %d, want 11", got)
	}
}

func TestExpTableMaxLevels(t *testing.T) {
	dir := t.TempDir()
	raw := `Header:
  Type: JOB_EXP_DB
  Version: 1
Body:
  - Jobs:
      Novice: true
    MaxBaseLevel: 99
    MaxJobLevel: 10
    BaseExp:
      - Level: 1
        Exp: 9
    JobExp:
      - Level: 1
        Exp: 10
`
	if err := os.WriteFile(filepath.Join(dir, "job_exp.yml"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	exp, err := (Root{Dir: dir}).LoadExp()
	if err != nil {
		t.Fatalf("LoadExp: %v", err)
	}
	if got := exp.MaxBaseLevel("Novice"); got != 99 {
		t.Fatalf("MaxBaseLevel(Novice) = %d, want 99", got)
	}
	if got := exp.MaxJobLevel("Novice"); got != 10 {
		t.Fatalf("MaxJobLevel(Novice) = %d, want 10", got)
	}
	if got := exp.MaxBaseLevel("Swordman"); got != maxLevel {
		t.Fatalf("MaxBaseLevel(Swordman) = %d, want %d", got, maxLevel)
	}
	if got := exp.MaxJobLevel("Swordman"); got != maxLevel {
		t.Fatalf("MaxJobLevel(Swordman) = %d, want %d", got, maxLevel)
	}
	var nilExp *ExpTable
	if nilExp.MaxBaseLevel("Novice") != maxLevel || nilExp.MaxJobLevel("Novice") != maxLevel {
		t.Fatalf("nil ExpTable must fall back to %d", maxLevel)
	}
}
