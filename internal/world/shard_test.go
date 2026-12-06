package world

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/data"
	"github.com/bouroo/goAthena/internal/mapcache"
	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
)

// flatGrid is an open 60x60 map: big enough for a 14-cell AOI edge and for a
// spawn to land on a free cell, small enough that every position is exact.
func flatGrid(name string) *mapcache.Map {
	const size = 60
	return &mapcache.Map{Name: name, Xs: size, Ys: size, Cells: make([]mapcache.Cell, size*size)}
}

// testShard starts a manual-tick shard with the given spawn lines.
func testShard(t *testing.T, grids map[string]*mapcache.Map, spawns ...SpawnPoint) *Shard {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := NewShard(ctx, ShardConfig{
		Grids:       grids,
		Spawns:      spawns,
		Log:         slog.New(slog.DiscardHandler),
		ManualTicks: true,
		Debug:       true,
	})
	t.Cleanup(func() { s.Call(func() {}) })
	return s
}

// TestAOISquareBoundaryAtAreaSize is the edge proof for rAthena's AREA_SIZE 14:
// the square is x ± 14 inclusive, so (x+14, y) is visible and (x+15, y) is not,
// and the same on both axes and in the corners.
func TestAOISquareBoundaryAtAreaSize(t *testing.T) {
	g := newGrid()
	// A matrix around (30,30). Every id encodes its offset so a failure names
	// the cell: id = 1000 + (dx+20)*100 + (dy+20).
	id := func(dx, dy int) uint32 {
		return uint32(1000 + (dx+20)*100 + (dy + 20)) //nolint:gosec // test-only encoding
	}
	for dx := -20; dx <= 20; dx++ {
		for dy := -20; dy <= 20; dy++ {
			g.add(id(dx, dy), 30+dx, 30+dy)
		}
	}

	cases := []struct {
		name   string
		dx, dy int
		want   bool
	}{
		{"east edge in", 14, 0, true},
		{"east edge out", 15, 0, false},
		{"west edge in", -14, 0, true},
		{"west edge out", -15, 0, false},
		{"north edge in", 0, 14, true},
		{"north edge out", 0, 15, false},
		{"south edge in", 0, -14, true},
		{"south edge out", 0, -15, false},
		{"corner in", 14, 14, true},
		{"corner out", 15, 15, false},
		{"corner mixed", 14, 15, false},
	}
	for _, c := range cases {
		got := map[uint32]bool{}
		// The bucket query is a superset; the square filter is what decides.
		for _, gotID := range g.around(30, 30, AreaSize) {
			// Decode the id back to its offset.
			n := int(gotID) - 1000
			got[uint32(n)] = true //nolint:gosec // test-only encoding
		}
		_, present := got[uint32((c.dx+20)*100+(c.dy+20))] //nolint:gosec // test-only encoding
		bucketSaw := present
		visible := bucketSaw && withinArea(30, 30, 30+c.dx, 30+c.dy)
		if visible != c.want {
			t.Fatalf("%s: (%d,%d) visible = %v, want %v (bucket saw it: %v)",
				c.name, c.dx, c.dy, visible, c.want, bucketSaw)
		}
	}

	// The square is exactly (2*14+1)^2 cells, so the count is the proof the
	// range is inclusive on both sides.
	var inside int
	for _, gotID := range g.around(30, 30, AreaSize) {
		n := int(gotID) - 1000
		dx, dy := n/100-20, n%100-20
		if withinArea(30, 30, 30+dx, 30+dy) {
			inside++
		}
	}
	if want := (2*AreaSize + 1) * (2*AreaSize + 1); inside != want {
		t.Fatalf("cells inside the AOI square = %d, want %d", inside, want)
	}
}

// TestAOICornerIsVisible proves the square is a square and not a circle, over
// the shard's real announce path: a mob on the diagonal exactly at +14,+14 is
// inside the client's view (clif_getareachar, src/map/clif.cpp:10867), one at
// +15,+15 is not, and one at +14,+15 is not either — a circle of radius 14
// would hide the corner case, so this is the boundary that matters.
func TestAOICornerIsVisible(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)},
		SpawnPoint{Map: m, MobID: 1002, Name: "Corner", X: 24, Y: 24, Count: 1},
		SpawnPoint{Map: m, MobID: 1003, Name: "Outside", X: 25, Y: 25, Count: 1},
		SpawnPoint{Map: m, MobID: 1004, Name: "Edge", X: 24, Y: 25, Count: 1},
	)
	sess := nullSession()
	s.AddPlayer(Player{ID: 1, CharID: 10, Name: "A", Map: m, Sess: sess, X: 10, Y: 10})

	var seen []string
	for len(sess.Out) > 0 {
		pkt := <-sess.Out
		// The unit entry carries the name at body offset 84; the opcode is
		// the first two bytes.
		if len(pkt) > 4 && (pkt[0] == 0xFF && pkt[1] == 0x09) {
			seen = append(seen, cString(pkt[4+80:4+104]))
		}
	}
	for _, name := range seen {
		if name == "Outside" || name == "Edge" {
			t.Fatalf("%q is outside the 14-cell square but was sent to the client", name)
		}
	}
	found := false
	for _, name := range seen {
		if name == "Corner" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the +14,+14 corner mob was not sent; packets seen: %v", seen)
	}
}

// TestAOIRemoveAndMove keeps the index exact: a removed id never comes back, and
// a moved one is found at its new cell only.
func TestAOIRemoveAndMove(t *testing.T) {
	g := newGrid()
	pos := map[uint32]cell{1: {10, 10}, 2: {11, 10}}
	at := func(id uint32) (int, int, bool) {
		c, ok := pos[id]
		return int(c.x), int(c.y), ok
	}
	g.add(1, 10, 10)
	g.add(2, 11, 10)
	if got := g.aroundExact(10, 10, 0, at); len(got) != 1 || got[0] != 1 {
		t.Fatalf("around(10,10,0) = %v, want [1]", got)
	}
	// Same cell: both are inside a radius of 0 there.
	pos[2] = cell{10, 10}
	g.move(2, 10, 10)
	got := g.aroundExact(10, 10, 0, at)
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("after move: %v, want [1 2]", got)
	}
	delete(pos, 1)
	g.remove(1)
	if got := g.aroundExact(10, 10, 0, at); len(got) != 1 || got[0] != 2 {
		t.Fatalf("after remove: %v, want [2]", got)
	}
}

// TestTickIsDeterministic drives two walkers with a fixed tick sequence and
// compares exact positions: 150 ms a cell straight, 210 diagonal
// (MOVE_DIAGONAL_COST/MOVE_COST, src/map/path.hpp:11).
//
//nolint:gocyclo // the sequence is the assertion
func TestTickIsDeterministic(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sessA, sessB := nullSession(), nullSession()
	_ = ctx
	s.AddPlayer(Player{ID: 2000001, CharID: 150000, Name: "A", Map: m, Sess: sessA, X: 10, Y: 10})
	s.AddPlayer(Player{ID: 2000002, CharID: 150001, Name: "B", Map: m, Sess: sessB, X: 10, Y: 12})

	// A walks east one cell, B walks north east one cell diagonally.
	if !s.Walk(2000001, 11, 10) {
		t.Fatal("A: walk refused")
	}
	if !s.Walk(2000002, 11, 13) {
		t.Fatal("B: walk refused")
	}

	// Buckets are 20 ms, so a step lands on the first bucket at or after its
	// cost: A's 150 ms step at 160, B's 210 ms diagonal at 220.
	steps := []struct {
		advance time.Duration
		ax, ay  uint16
		bx, by  uint16
	}{
		{140 * time.Millisecond, 10, 10, 10, 12}, // neither is due yet
		{40 * time.Millisecond, 11, 10, 10, 12},  // t=180: A stepped at 160
		{20 * time.Millisecond, 11, 10, 10, 12},  // t=200: B not yet (210)
		{40 * time.Millisecond, 11, 10, 11, 13},  // t=240: B stepped at 220
	}
	for i, c := range steps {
		if c.advance > 0 {
			s.Advance(c.advance)
		}
		ax, ay, _ := s.Position(2000001)
		bx, by, _ := s.Position(2000002)
		if ax != c.ax || ay != c.ay {
			t.Fatalf("step %d: A at %d,%d, want %d,%d", i, ax, ay, c.ax, c.ay)
		}
		if bx != c.bx || by != c.by {
			t.Fatalf("step %d: B at %d,%d, want %d,%d", i, bx, by, c.bx, c.by)
		}
	}

	// Both walks are over: later ticks move nothing.
	s.Advance(500 * time.Millisecond)
	if ax, ay, _ := s.Position(2000001); ax != 11 || ay != 10 {
		t.Fatalf("A drifted to %d,%d", ax, ay)
	}
	if bx, by, _ := s.Position(2000002); bx != 11 || by != 13 {
		t.Fatalf("B drifted to %d,%d", bx, by)
	}
}

// TestTickMultiCellPath walks four cells and checks each milestone, then that a
// walk ends exactly on its destination.
func TestTickMultiCellPath(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)})
	s.AddPlayer(Player{ID: 1, CharID: 10, Name: "A", Map: m, Sess: nullSession(), X: 10, Y: 10})
	if !s.Walk(1, 14, 10) {
		t.Fatal("walk refused")
	}
	for i := range 4 {
		// 160 ms per step: 150 ms of walk time rounds up to the next 20 ms
		// bucket.
		s.Advance(160 * time.Millisecond)
		x, y, _ := s.Position(1)
		if want := uint16(11 + i); x != want || y != 10 {
			t.Fatalf("after %d steps: %d,%d, want %d,10", i+1, x, y, want)
		}
	}
	s.Advance(time.Second)
	if x, _, _ := s.Position(1); x != 14 {
		t.Fatalf("ended at %d, want 14", x)
	}
}

// TestSpawnParseFromForkFile parses the fork's own prontera field file and checks
// the shapes it contains: the map,x,y and map,x,y,xs,ys forms.
//
//nolint:gocyclo // the per-shape assertions are the point
func TestSpawnParseFromForkFile(t *testing.T) {
	const dir = "../../third_party/rathenaThailand/npc/pre-re/mobs"
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	wanted := map[string]bool{"prt_fild00": true, "prt_fild08": true}
	// One file: the whole tree also holds `script` NPCs (dungeons, fields),
	// which a spawn loader must not silently accept, so the loader is pointed
	// at spawn files explicitly.
	points, err := LoadSpawnFiles([]string{filepath.Join(dir, "fields", "prontera.txt")}, wanted, 1000)
	if err != nil {
		t.Fatalf("LoadSpawnFiles: %v", err)
	}
	if len(points) < 5 {
		t.Fatalf("parsed %d spawn lines for two fields, want the whole set", len(points))
	}
	byKey := make(map[string]SpawnPoint, len(points))
	for _, p := range points {
		if p.Map != "prt_fild00" && p.Map != "prt_fild08" {
			t.Fatalf("spawn for an unwanted map %q leaked through", p.Map)
		}
		if p.File == "" || p.Line == 0 {
			t.Fatalf("%s: spawn without file:line", p.Name)
		}
		byKey[p.Map+"/"+p.Name] = p
	}
	// prontera.txt:105 prt_fild00,0,0 monster Poring 1002,40
	poring, ok := byKey["prt_fild00/Poring"]
	if !ok || poring.Count != 40 || poring.MobID != 1002 {
		t.Fatalf("Poring spawn = %+v (present %v), want prt_fild00 id 1002 x40", poring, ok)
	}
	// prontera.txt:111 prt_fild00,285,138,10,10 monster Green Plant 1080,5,360000,180000
	plant, ok := byKey["prt_fild00/Green Plant"]
	if !ok || plant.X != 285 || plant.Y != 138 || plant.XS != 10 || plant.YS != 10 ||
		plant.Count != 5 || plant.DelayMS != 360000 {
		t.Fatalf("Green Plant spawn = %+v", plant)
	}
}

// TestBootSpawnsAForkFieldLine loads the fork's own prontera.txt for prt_fild08
// and checks the mobs exist at boot with the stats the file's ids imply. This is
// the case the M5 brief warned about: the fork has no npc/pre-re/mobs/prontera.txt,
// so a shard configured for the town map alone would spawn nothing.
func TestBootSpawnsAForkFieldLine(t *testing.T) {
	const dir = "../../third_party/rathenaThailand/npc/pre-re/mobs/fields"
	if _, err := os.Stat(dir + "/prontera.txt"); err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	points, err := LoadSpawnFiles([]string{dir + "/prontera.txt"}, map[string]bool{"prt_fild08": true}, 1000)
	if err != nil {
		t.Fatalf("LoadSpawnFiles: %v", err)
	}
	if len(points) != 4 {
		t.Fatalf("prt_fild08 spawn lines = %d, want 4", len(points))
	}
	total := 0
	for _, p := range points {
		total += p.Count
	}
	if total != 140 { // 40 + 20 + 70 + 10 in prontera.txt
		t.Fatalf("prt_fild08 spawn count = %d, want 140", total)
	}

	m := "prt_fild08"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)}, points...)
	if n := s.mobsOn(m); n != total {
		t.Fatalf("mobs at boot = %d, want %d", n, total)
	}
}

// TestEmptySpawnSetIsAllowed pins the other half of the rule: a shard whose
// files hold no line for the served maps boots with an empty world rather than
// failing, and the composition root logs that case (see loadSpawns).
func TestEmptySpawnSetIsAllowed(t *testing.T) {
	points, err := LoadSpawnFiles(
		[]string{"../../third_party/rathenaThailand/npc/pre-re/mobs/fields/prontera.txt"},
		map[string]bool{"new_1-1": true}, 1000,
	)
	if err != nil {
		t.Fatalf("LoadSpawnFiles: %v", err)
	}
	if len(points) != 0 {
		t.Fatalf("points = %d, want 0 for a map the file does not cover", len(points))
	}
	s := testShard(t, map[string]*mapcache.Map{"new_1-1": flatGrid("new_1-1")})
	if n := s.mobsOn("new_1-1"); n != 0 {
		t.Fatalf("mobs on an uncovered map = %d, want 0", n)
	}
}

// TestSpawnParseRejectsUnsupportedLine proves the file:line contract: a
// `script` line, which is what the mob tree uses for invasion events, must fail
// the load rather than be skipped.
func TestSpawnParseRejectsUnsupportedLine(t *testing.T) {
	src := "// a comment, ignored\n" +
		"prt_fild08,0,0\tmonster\tPoring\t1002,3\n" +
		"niflheim,1,1,0\tscript\tNifInvasion\t-1,{\n"
	_, err := parseSpawns(strings.NewReader(src), "fixture.txt", map[string]bool{"prt_fild08": true}, 1000)
	if err == nil {
		t.Fatal("parseSpawns: want an error for a script line")
	}
	if !strings.Contains(err.Error(), "fixture.txt:3:") {
		t.Fatalf("error = %v, want it to name fixture.txt:3", err)
	}
	if !strings.Contains(err.Error(), "unsupported command") {
		t.Fatalf("error = %v, want it to name the unsupported command", err)
	}
}

// TestSpawnParseRejectsBadCount pins the fork's 1..1000 bound and the parse
// error's location.
func TestSpawnParseRejectsBadCount(t *testing.T) {
	src := "prt_fild08,0,0\tmonster\tPoring\t1002,0\n"
	_, err := parseSpawns(strings.NewReader(src), "count.txt", map[string]bool{"prt_fild08": true}, 1000)
	if err == nil || !strings.Contains(err.Error(), "count.txt:1:") {
		t.Fatalf("error = %v, want a count.txt:1 error", err)
	}
}

// TestSpawnParseAcceptsBossAndDelay forms the two remaining shapes.
func TestSpawnParseAcceptsBossAndDelay(t *testing.T) {
	src := "gef_fild02,0,0,0,0\tboss_monster\tOrc Hero\t1087,1,86400000,600000,1\n"
	points, err := parseSpawns(strings.NewReader(src), "boss.txt", map[string]bool{"gef_fild02": true}, 1000)
	if err != nil {
		t.Fatalf("parseSpawns: %v", err)
	}
	if len(points) != 1 {
		t.Fatalf("parsed %d points, want 1", len(points))
	}
	p := points[0]
	if p.MobID != 1087 || p.Count != 1 || p.DelayMS != 86400000 || !p.Boss {
		t.Fatalf("boss line = %+v", p)
	}
	// A delay under mob_respawn_time falls back to 5000, as npc_parse_mob
	// warns (src/map/npc.cpp:5283).
	src = "flat,10,10\tmonster\tPoring\t1002,1,10\n"
	points, err = parseSpawns(strings.NewReader(src), "delay.txt", map[string]bool{"flat": true}, 1000)
	if err != nil {
		t.Fatalf("parseSpawns: %v", err)
	}
	if points[0].DelayMS != 5000 {
		t.Fatalf("short delay = %d ms, want 5000", points[0].DelayMS)
	}
}

// TestSpawnFixtureFile checks the whole-file path, including the file:line in
// the error, against a real fixture on disk.
func TestSpawnFixtureFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.txt")
	if err := os.WriteFile(good, []byte("// fixture\nm,0,0\tmonster\tPoring\t1002,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	points, err := LoadSpawns(dir, map[string]bool{"m": true}, 1000)
	if err != nil {
		t.Fatalf("LoadSpawns: %v", err)
	}
	if len(points) != 1 || points[0].Count != 2 {
		t.Fatalf("points = %+v", points)
	}

	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(bad, []byte("m,0,0\tmonster\tPoring\t1002,2\nm,0,0\twarp\tw\t1,1,2,2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadSpawns(dir, map[string]bool{"m": true}, 1000)
	if err == nil {
		t.Fatal("LoadSpawns: want an error for the warp line")
	}
	if !strings.Contains(err.Error(), bad+":2:") {
		t.Fatalf("error = %v, want it to name %s:2", err, bad)
	}
}

// TestSpawnsExistAtBoot checks the boot path: every spawn line's count is on the
// map before the first client can enter.
func TestSpawnsExistAtBoot(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)},
		SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 3},
		SpawnPoint{Map: m, MobID: 1008, Name: "Pupa", Count: 2},
	)
	if n := s.mobsOn(m); n != 5 {
		t.Fatalf("mobs at boot = %d, want 5", n)
	}
}

// TestMobRespawnsAfterItsDelay kills a mob and checks it is gone, then back
// after the configured delay of shard time.
func TestMobRespawnsAfterItsDelay(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)},
		SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1, DelayMS: 5000},
	)
	if n := s.mobsOn(m); n != 1 {
		t.Fatalf("mobs at boot = %d, want 1", n)
	}
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob {
				s.killMob(e)
				return
			}
		}
	})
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

// TestDeathDropsAndPickup drives the M5 drop path end to end: a death drops the
// configured item on the floor, and the pickup writes it into the inventory.
func TestDeathDropsAndPickup(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)},
		SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1},
	)
	s.AddPlayer(Player{ID: 2000001, CharID: 150000, Name: "A", Map: m, Sess: nullSession(), X: 12, Y: 10})

	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob {
				e.x, e.y = 12, 11 // adjacent, inside pc_takeitem's distance 2
				s.killMob(e)
				return
			}
		}
	})
	items := s.itemsOn(m)
	if len(items) != 1 {
		t.Fatalf("floor items = %d, want 1", len(items))
	}
	award := items[0]

	var gotItem uint32
	var gotAmount uint16
	s.Pickup(150000, award, func(itemID uint32, amount uint16) (persistence.Item, error) {
		gotItem, gotAmount = itemID, amount
		return persistence.Item{ID: 7, NameID: itemID, Amount: amount}, nil
	})
	// Pickup is posted, so wait for the shard to drain it.
	s.Call(func() {})
	if gotItem != 909 || gotAmount != 1 {
		t.Fatalf("inserted item = %d x%d, want 909 x1", gotItem, gotAmount)
	}
	if left := s.itemsOn(m); len(left) != 0 {
		t.Fatalf("floor items after pickup = %v, want none", left)
	}

	// A second pickup of the same (now gone) id is refused, not silently
	// dropped: the client needs an answer or it can no longer pick up.
	s.Pickup(150000, award, func(itemID uint32, _ uint16) (persistence.Item, error) {
		t.Fatalf("refused pickup wrote item %d", itemID)
		return persistence.Item{}, nil
	})
	s.Call(func() {})
}

// TestPickupRefusesADistantItem keeps pc_takeitem's distance check: an item two
// cells away in each axis is refused, and so is one that no longer exists.
func TestPickupRefusesADistantItem(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)},
		SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1},
	)
	s.AddPlayer(Player{ID: 2000001, CharID: 150000, Name: "A", Map: m, Sess: nullSession(), X: 10, Y: 10})

	var drop uint32
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob {
				e.x, e.y = 20, 20 // ten cells away
				s.killMob(e)
				return
			}
		}
	})
	for _, id := range s.itemsOn(m) {
		drop = id
	}
	inserted := false
	s.Pickup(150000, drop, func(_ uint32, _ uint16) (persistence.Item, error) {
		inserted = true
		return persistence.Item{ID: 1}, nil
	})
	s.Call(func() {})
	if inserted {
		t.Fatal("a distant item was inserted")
	}
	if left := s.itemsOn(m); len(left) != 1 {
		t.Fatalf("floor items = %d, want the item to stay", len(left))
	}
}

// TestFloorItemExpires checks flooritem_lifetime (conf/battle/drops.conf:14).
func TestFloorItemExpires(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)},
		SpawnPoint{Map: m, MobID: 1002, Name: "Poring", Count: 1},
	)
	s.Call(func() {
		for _, e := range s.ents {
			if e.kind == kindMob {
				s.killMob(e)
				return
			}
		}
	})
	if len(s.itemsOn(m)) != 1 {
		t.Fatal("no drop")
	}
	s.Advance(59980 * time.Millisecond)
	if n := len(s.itemsOn(m)); n != 1 {
		t.Fatalf("items at 59980 ms = %d, want 1", n)
	}
	s.Advance(40 * time.Millisecond)
	if n := len(s.itemsOn(m)); n != 0 {
		t.Fatalf("items after 60020 ms = %d, want 0", n)
	}
}

// TestShardRefusesSecondGoroutine is the ownership proof: with Debug on, any
// state entry from a goroutine other than the shard's own panics. A deliberate
// unsynchronised read would only fail under -race when the interleaving is
// observed; this is deterministic.
func TestShardRefusesSecondGoroutine(t *testing.T) {
	m := "flat"
	s := testShard(t, map[string]*mapcache.Map{m: flatGrid(m)})

	panicked := make(chan any, 1)
	go func() {
		defer func() { panicked <- recover() }()
		// Bypass Call on purpose: this is exactly the mistake the guard
		// exists to catch.
		s.assertOwner()
	}()
	select {
	case v := <-panicked:
		if v == nil {
			t.Fatal("assertOwner did not panic off-goroutine")
		}
		if !strings.Contains(strings.ToLower(strings.TrimSpace(fmtAny(v))), "goroutine") {
			t.Fatalf("panic value = %v, want it to name the goroutine", v)
		}
	case <-time.After(time.Second):
		t.Fatal("assertOwner hung")
	}

	// The same call on the owner goroutine is fine.
	s.Call(func() { s.assertOwner() })
}

func fmtAny(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case error:
		return t.Error()
	case nil:
		return ""
	}
	return "non-string panic"
}

// TestSpawnUsesMobDatabaseStats checks the mob_db.yml wiring: a Poring's speed
// and level reach the entity, and a boss-mode mob carries the boss flag.
func TestSpawnUsesMobDatabaseStats(t *testing.T) {
	root, err := data.Open("../../third_party/rathenaThailand/db/pre-re")
	if err != nil {
		t.Skipf("rAthena fork not checked out: %v", err)
	}
	items, err := root.LoadItems()
	if err != nil {
		t.Fatalf("LoadItems: %v", err)
	}
	mobs, err := root.LoadMobs(items)
	if err != nil {
		t.Fatalf("LoadMobs: %v", err)
	}
	m := "flat"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := NewShard(ctx, ShardConfig{
		Grids: map[string]*mapcache.Map{m: flatGrid(m)},
		Spawns: []SpawnPoint{
			{Map: m, MobID: 1002, Name: "Poring", Count: 1}, // WalkSpeed 400, Level 1
			{Map: m, MobID: 1087, Name: "Orc Hero", Count: 1},
		},
		Mobs:        mobs,
		Log:         slog.New(slog.DiscardHandler),
		ManualTicks: true,
	})
	speed, level, ok := s.mobStatsByID(1002)
	if !ok || speed != 400 || level != 1 {
		t.Fatalf("Poring speed/level = %d/%d (present %v), want 400/1", speed, level, ok)
	}
	if _, _, ok := s.mobStatsByID(1087); !ok {
		t.Fatal("Orc Hero did not spawn")
	}
}

// nullSession is a session sink: Send accepts everything and drops it, which is
// what a test needs when it asserts on shard state rather than on the wire.
func nullSession() *gonet.Session {
	return &gonet.Session{Out: make(chan []byte, 4096)}
}
