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
	mobs, err := root.LoadMobs()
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
