// Package data loads rAthena's YAML game databases (pre-renewal tree) into
// read-only Go tables. The files are the authority, not this package: every
// field a loader understands is documented against the rAthena schema, and
// anything it does not understand is ignored rather than guessed at.
package data

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrNoDatabase means the configured db directory does not contain the tree
// that was asked for.
var ErrNoDatabase = errors.New("data: database directory not found")

// envelope is the outer shape every rAthena YAML database shares.
type envelope[T any] struct {
	Header struct {
		Type    string `yaml:"Type"`
		Version int    `yaml:"Version"`
	} `yaml:"Header"`
	Body   []T            `yaml:"Body"`
	Footer map[string]any `yaml:"Footer"`
}

// readDatabase parses one YAML database file into rows.
func readDatabase[T any](path string) ([]T, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // operator-configured data root
	if err != nil {
		return nil, err
	}
	var env envelope[T]
	if err := yaml.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("data: parse %s: %w", filepath.Base(path), err)
	}
	if env.Header.Type == "" {
		return nil, fmt.Errorf("data: %s has no Header.Type", filepath.Base(path))
	}
	return env.Body, nil
}

// Root is one rAthena database tree (db/pre-re for Thai Classic).
type Root struct {
	Dir string
}

// Open validates that dir looks like an rAthena db tree and returns a Root.
// job_stats.yml is required: it holds the per-job weight the status window
// shows, and a tree without it would silently report 0.
func Open(dir string) (Root, error) {
	for _, want := range []string{"item_db_usable.yml", "mob_db.yml", "job_stats.yml"} {
		if _, err := os.Stat(filepath.Join(dir, want)); err != nil {
			return Root{}, fmt.Errorf("%w: %s/%s", ErrNoDatabase, dir, want)
		}
	}
	return Root{Dir: dir}, nil
}

// ItemType is the rAthena item type token.
type ItemType string

// Item types v1 distinguishes. Everything else loads as a plain etc item.
const (
	ItemTypeHealing ItemType = "Healing"
	ItemTypeUsable  ItemType = "Usable"
	ItemTypeWeapon  ItemType = "Weapon"
	ItemTypeArmor   ItemType = "Armor"
	ItemTypeEtc     ItemType = "Etc"
)

// Item is one item_db row, reduced to what v1 uses.
type Item struct {
	ID            uint32          `yaml:"Id"`
	AegisName     string          `yaml:"AegisName"`
	Name          string          `yaml:"Name"`
	Type          ItemType        `yaml:"Type"`
	SubType       string          `yaml:"SubType"`
	Buy           int             `yaml:"Buy"`
	Sell          int             `yaml:"Sell"`
	Weight        int             `yaml:"Weight"`
	Attack        int             `yaml:"Attack"`
	Defense       int             `yaml:"Defense"`
	Slots         int             `yaml:"Slots"`
	Range         int             `yaml:"Range"`
	EquipLevelMin int             `yaml:"EquipLevelMin"`
	WeaponLevel   uint8           `yaml:"WeaponLevel"`
	View          uint16          `yaml:"View"`
	Locations     map[string]bool `yaml:"Locations"`
	Script        string          `yaml:"Script"`
	OnEquipScript string          `yaml:"OnEquipScript"`
}

// The equip-slot bits a Locations entry may name, from the equip_pos enum
// (src/common/mmo.hpp:336-362) and the aliases itemdb.cpp's loader accepts
// through script_get_constant (src/map/script_constants.hpp:927-935).
var equipSlots = map[string]uint32{
	"Head_Top":               0x000100,
	"Head_Mid":               0x000200,
	"Head_Low":               0x000001,
	"Armor":                  0x000010,
	"Right_Hand":             0x000002,
	"Left_Hand":              0x000020,
	"Both_Hand":              0x000002 | 0x000020,
	"Garment":                0x000004,
	"Shoes":                  0x000040,
	"Right_Accessory":        0x000008,
	"Left_Accessory":         0x000080,
	"Both_Accessory":         0x000008 | 0x000080,
	"Costume_Head_Top":       0x000400,
	"Costume_Head_Mid":       0x000800,
	"Costume_Head_Low":       0x001000,
	"Costume_Garment":        0x002000,
	"Ammo":                   0x008000,
	"Shadow_Armor":           0x010000,
	"Shadow_Weapon":          0x020000,
	"Shadow_Shield":          0x040000,
	"Shadow_Shoes":           0x080000,
	"Shadow_Right_Accessory": 0x100000,
	"Shadow_Left_Accessory":  0x200000,
}

// EquipMask is the Locations map as the EQP_* bitmask an equip request is
// validated against: `item->equip` in itemdb.cpp's Locations loop, which ORs
// every entry that is true.
func (i Item) EquipMask() uint32 {
	var mask uint32
	for name, on := range i.Locations {
		if on {
			mask |= equipSlots[name]
		}
	}
	return mask
}

// WeaponType is the BaseASPD key of a weapon's SubType ("Dagger", "1hSword",
// ...): job_aspd.yml names the W_* enum values the same way.
func (i Item) WeaponType() string { return i.SubType }

// Items is the merged item database. rAthena splits it across usable/equip/etc
// files; the merge is by Id, last file wins, matching the fork's load order.
type Items struct {
	byID    map[uint32]Item
	byAegis map[string]uint32
}

// LoadItems reads the three item files in rAthena's order.
func (r Root) LoadItems() (*Items, error) {
	files := []string{"item_db_usable.yml", "item_db_equip.yml", "item_db_etc.yml"}
	out := &Items{byID: make(map[uint32]Item), byAegis: make(map[string]uint32)}
	for _, f := range files {
		path := filepath.Join(r.Dir, f)
		if _, err := os.Stat(path); err != nil {
			continue // an operator may prune a category file
		}
		rows, err := readDatabase[Item](path)
		if err != nil {
			return nil, err
		}
		for _, it := range rows {
			if it.ID == 0 {
				continue
			}
			if it.Type == "" {
				it.Type = ItemTypeEtc
			}
			out.byID[it.ID] = it
			if it.AegisName != "" {
				out.byAegis[it.AegisName] = it.ID
			}
		}
	}
	if len(out.byID) == 0 {
		return nil, errors.New("data: item database is empty")
	}
	return out, nil
}

// HpStep and SpStep are one level of job_basepoints.yml's BaseHp/BaseSp table.
type HpStep struct {
	Level int `yaml:"Level"`
	Hp    int `yaml:"Hp"`
}

// SpStep is one level of job_basepoints.yml's BaseSp table.
type SpStep struct {
	Level int `yaml:"Level"`
	Sp    int `yaml:"Sp"`
}

// JobRow is one job_stats.yml row: the job set it claims plus the fields v1
// reads. Defaults are the loader's own (src/map/pc.cpp:13962-13990).
type JobRow struct {
	Jobs         map[string]bool `yaml:"Jobs"`
	MaxWeight    int             `yaml:"MaxWeight"`
	HpFactor     int             `yaml:"HpFactor"`
	HpIncrease   int             `yaml:"HpIncrease"`
	SpFactor     int             `yaml:"SpFactor"`
	SpIncrease   int             `yaml:"SpIncrease"`
	BaseASPD     map[string]int  `yaml:"BaseASPD"`
	MaxBaseLevel int             `yaml:"MaxBaseLevel"`
	// BaseHp and BaseSp are job_basepoints.yml's per-level tables, merged
	// into the same row set the way db/job_stats.yml imports that file.
	BaseHp []HpStep `yaml:"BaseHp"`
	BaseSp []SpStep `yaml:"BaseSp"`
}

// JobStats answers the per-job numbers the status formulas read: the base
// maximum weight (job_stats.yml) and the base attack delay per weapon type
// (job_aspd.yml, which db/job_stats.yml imports as a second file).
type JobStats struct {
	rows []JobRow
}

// LoadJobs reads job_stats.yml, then merges job_aspd.yml and
// job_basepoints.yml over it, which is the order db/job_stats.yml imports them
// in. Both extra files are optional: without job_aspd.yml every job keeps the
// fist's 500 ms, and without job_basepoints.yml the HP/SP curve falls back to
// calc_basehp/calc_basesp (src/map/pc.cpp:13813, :13858).
func (r Root) LoadJobs() (*JobStats, error) {
	rows, err := readDatabase[JobRow](filepath.Join(r.Dir, "job_stats.yml"))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("data: job stats table is empty")
	}
	for _, name := range []string{"job_aspd.yml", "job_basepoints.yml"} {
		path := filepath.Join(r.Dir, name)
		if _, err := os.Stat(path); err != nil {
			continue
		}
		extra, err := readDatabase[JobRow](path)
		if err != nil {
			return nil, err
		}
		rows = append(rows, extra...)
	}
	return &JobStats{rows: rows}, nil
}

// MaxWeight is JobDatabase::get_maxWeight: the base weight of the first row
// that claims job, 20000 when the row leaves it out (pc.cpp:13962). Zero
// reports a job no row claims.
func (j *JobStats) MaxWeight(job string) int {
	for _, row := range j.rows {
		if !row.Jobs[job] {
			continue
		}
		if row.MaxWeight == 0 {
			return 20000
		}
		return row.MaxWeight
	}
	return 0
}

// BaseASPD is the job's attack delay for a weapon type, 500 ms for a fist when
// the row does not name one (job_aspd.yml's Novice Fist).
func (j *JobStats) BaseASPD(job, weapon string) int {
	for _, row := range j.rows {
		if !row.Jobs[job] || len(row.BaseASPD) == 0 {
			continue
		}
		if v, ok := row.BaseASPD[weapon]; ok {
			return v
		}
		if v, ok := row.BaseASPD["Fist"]; ok {
			return v
		}
	}
	return 500
}

// MaxBaseLevel is JobDatabase::get_maxBaseLv: the job's MaxBaseLevel, MAX_LEVEL
// 275 when no row names it (src/map/pc.cpp:14144, src/map/map.hpp:78).
func (j *JobStats) MaxBaseLevel(job string) int {
	for _, row := range j.rows {
		if !row.Jobs[job] || row.MaxBaseLevel == 0 {
			continue
		}
		return row.MaxBaseLevel
	}
	return maxLevel
}

// maxLevel is MAX_LEVEL (src/map/map.hpp:78).
const maxLevel = 275

// BaseHP is JobDatabase::calc_basehp for a level: the job_basepoints.yml row's
// Hp for that level when the table names one, else the formula
// (src/map/pc.cpp:13813):
//
//	base_hp = 35 + floor(level * hp_increase/100)
//	        + sum(i=2..level, floor(hp_factor/100 * i + 0.5))
//
// The pre-renewal Ninja/Gunslinger +90 at level 10 and the Summoner/Super
// Novice bonuses are not applied: v1 serves the first six classes (JobName).
func (j *JobStats) BaseHP(job string, level int) int {
	if level < 1 {
		return 0
	}
	var (
		hp       int
		have     bool
		increase int
		factor   int
	)
	for _, row := range j.rows {
		if !row.Jobs[job] {
			continue
		}
		for _, s := range row.BaseHp {
			if s.Level == level && s.Hp > 0 {
				hp, have = s.Hp, true
			}
		}
		if row.HpIncrease != 0 {
			increase = row.HpIncrease
		}
		if row.HpFactor != 0 {
			factor = row.HpFactor
		}
	}
	if have {
		return hp
	}
	if increase == 0 {
		increase = 500 // pc.cpp:13992's default
	}
	return calcBasePoint(level, 35, increase, factor)
}

// BaseSP is JobDatabase::calc_basesp with job_basepoints.yml's BaseSp table
// when it names the level; the formula starts at 10 (src/map/pc.cpp:13858).
func (j *JobStats) BaseSP(job string, level int) int {
	if level < 1 {
		return 0
	}
	var (
		sp       int
		have     bool
		increase int
		factor   int
	)
	for _, row := range j.rows {
		if !row.Jobs[job] {
			continue
		}
		for _, s := range row.BaseSp {
			if s.Level == level && s.Sp > 0 {
				sp, have = s.Sp, true
			}
		}
		if row.SpIncrease != 0 {
			increase = row.SpIncrease
		}
		if row.SpFactor != 0 {
			factor = row.SpFactor
		}
	}
	if have {
		return sp
	}
	if increase == 0 {
		increase = 100 // pc.cpp:14028's default
	}
	return calcBasePoint(level, 10, increase, factor)
}

// calcBasePoint is the shared body of calc_basehp/calc_basesp: a linear term
// plus the rounded per-level factor sum.
func calcBasePoint(level, base, increase, factor int) int {
	out := float64(base) + math.Floor(float64(level)*float64(increase)/100)
	for i := 2; i <= level; i++ {
		out += math.Floor(float64(factor)/100*float64(i) + 0.5)
	}
	return int(out)
}

// StatPoint is PlayerStatPointDatabase::get_table_point
// (src/map/pc.cpp:8808): the total status points granted through base level.
type StatPoint struct {
	Level  int `yaml:"Level"`
	Points int `yaml:"Points"`
}

// StatPoints is statpoint.yml: level to cumulative status points.
type StatPoints struct {
	byLevel map[int]int
}

// LoadStatPoints reads statpoint.yml, which is optional: without it a level-up
// grants no status points.
func (r Root) LoadStatPoints() (*StatPoints, error) {
	rows, err := readDatabase[StatPoint](filepath.Join(r.Dir, "statpoint.yml"))
	if err != nil {
		return nil, err
	}
	out := &StatPoints{byLevel: make(map[int]int, len(rows))}
	for _, row := range rows {
		if row.Level > 0 {
			out.byLevel[row.Level] = row.Points
		}
	}
	return out, nil
}

// At is get_table_point: the cumulative total at a level, 0 when absent.
func (s *StatPoints) At(level int) int {
	if s == nil {
		return 0
	}
	return s.byLevel[level]
}

// Gain is pc_gets_status_point (src/map/pc.cpp:8824): the points a level-up
// from level to level+1 grants, which is the table's next total minus its
// current one, never negative.
func (s *StatPoints) Gain(level int) uint32 {
	if s == nil {
		return 0
	}
	delta := s.byLevel[level+1] - s.byLevel[level]
	if delta <= 0 {
		return 0
	}
	return uint32(delta) //nolint:gosec // the table's totals are small
}

// healScript matches the item script v1 executes: `itemheal <args>;`. The
// arguments are split by healArgs, since rand(a,b) carries its own comma.
// Anything else is an item the server cannot use (pc_useitem -> run_script
// returns without healing), which the caller answers with result 0.
var healScript = regexp.MustCompile(`^\s*itemheal\s+(.+?)\s*;\s*$`)

// Heal is the outcome of an itemheal script line. HP and SP are the script's
// arguments before pc_itemheal's bonus: an integer or rand(a,b).
type Heal struct {
	HP, SP healAmount
}

// healAmount is one itemheal argument.
type healAmount struct {
	Min, Max int
}

// Roll draws one value from the argument's range, on the caller's PRNG so the
// shard's sequence stays deterministic.
func (a healAmount) Roll(rnd func(lo, hi int) int) int { return rnd(a.Min, a.Max) }

// ParseHeal reads the script as `itemheal <hp>,<sp>`, where each argument is an
// integer or rand(a,b). ok is false for every other script: the v1 ceiling,
// see the package note. ponytail: only itemheal; a real script compiler (M8)
// replaces this.
func ParseHeal(script string) (Heal, bool) {
	m := healScript.FindStringSubmatch(script)
	if m == nil {
		return Heal{}, false
	}
	args := healArgs(m[1])
	if len(args) != 2 {
		return Heal{}, false
	}
	hp, ok := parseHealAmount(args[0])
	if !ok {
		return Heal{}, false
	}
	sp, ok := parseHealAmount(args[1])
	if !ok {
		return Heal{}, false
	}
	return Heal{HP: hp, SP: sp}, true
}

// healArgs splits a script call's arguments at the commas outside parentheses.
func healArgs(s string) []string {
	var (
		out   []string
		depth int
		start int
	)
	for i, c := range s {
		switch c {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// parseHealAmount reads `N` or `rand(a,b)`.
func parseHealAmount(s string) (healAmount, bool) {
	s = strings.TrimSpace(s)
	if rest, found := strings.CutPrefix(s, "rand("); found {
		rest, found = strings.CutSuffix(rest, ")")
		if !found {
			return healAmount{}, false
		}
		lo, hi, found := strings.Cut(rest, ",")
		if !found {
			return healAmount{}, false
		}
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil {
			return healAmount{}, false
		}
		b, err := strconv.Atoi(strings.TrimSpace(hi))
		if err != nil {
			return healAmount{}, false
		}
		if a > b {
			a, b = b, a
		}
		return healAmount{Min: a, Max: b}, true
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return healAmount{}, false
	}
	return healAmount{Min: n, Max: n}, true
}

// ByAegisName resolves an AegisName to an item id, which is the lookup a mob's
// drop table needs: mob_db.yml names its drops, not numbers them.
func (i *Items) ByAegisName(name string) (uint32, bool) {
	id, ok := i.byAegis[name]
	return id, ok
}

// Get returns one item.
func (i *Items) Get(id uint32) (Item, bool) {
	it, ok := i.byID[id]
	return it, ok
}

// Len reports how many items loaded.
func (i *Items) Len() int { return len(i.byID) }

// MobDrop is one row of a mob's Drops table. Item is the item's AegisName; Rate
// is in units of 1/10000, the scale the drop roll uses (`rnd() % 10000 >=
// drop_rate`, src/map/mob.cpp:3335). mob_db.yml's own maximum is 100000
// (src/map/mob.cpp:7118), but the roll and mob_getdroprate's cap are per
// 10000 (src/map/mob.cpp:2879), so a rate above that always drops. LoadMobs
// resolves Item into ID so the shard never looks up a name at runtime.
type MobDrop struct {
	Item string `yaml:"Item"`
	Rate int    `yaml:"Rate"`
	ID   uint32 `yaml:"-"`
}

// Mob is one mob_db row, reduced to what v1 uses.
type Mob struct {
	ID           uint32 `yaml:"Id"`
	AegisName    string `yaml:"AegisName"`
	Name         string `yaml:"Name"`
	Level        int    `yaml:"Level"`
	HP           int    `yaml:"Hp"`
	SP           int    `yaml:"Sp"`
	BaseExp      int    `yaml:"BaseExp"`
	JobExp       int    `yaml:"JobExp"`
	Attack       int    `yaml:"Attack"`
	Attack2      int    `yaml:"Attack2"`
	Defense      int    `yaml:"Defense"`
	MagicDefense int    `yaml:"MagicDefense"`
	Str          int    `yaml:"Str"`
	Agi          int    `yaml:"Agi"`
	Vit          int    `yaml:"Vit"`
	Int          int    `yaml:"Int"`
	Dex          int    `yaml:"Dex"`
	Luk          int    `yaml:"Luk"`
	AttackRange  int    `yaml:"AttackRange"`
	ChaseRange   int    `yaml:"ChaseRange"`
	Size         string `yaml:"Size"`
	Race         string `yaml:"Race"`
	Element      string `yaml:"Element"`
	ElementLevel int    `yaml:"ElementLevel"`
	WalkSpeed    int    `yaml:"WalkSpeed"`
	AttackDelay  int    `yaml:"AttackDelay"`
	AttackMotion int    `yaml:"AttackMotion"`
	DamageMotion int    `yaml:"DamageMotion"`
	// Drops is the mob's normal drop table, capped at MAX_MOB_DROP (10,
	// src/map/mob.hpp:27) the way MobDatabase::parseDropNode enforces it.
	Drops []MobDrop       `yaml:"Drops"`
	Modes map[string]bool `yaml:"Modes"`
}

// AttackMin and AttackMax normalise the pre-renewal attack pair: rAthena reads
// Attack as the minimum and Attack2 as the maximum, and a zero Attack2 means a
// fixed hit.
func (m Mob) AttackMin() int { return m.Attack }

// AttackMax returns the upper bound of the damage roll.
func (m Mob) AttackMax() int {
	if m.Attack2 == 0 {
		return m.Attack
	}
	return m.Attack2
}

// Mobs is the mob database.
type Mobs struct{ byID map[uint32]Mob }

// LoadMobs reads mob_db.yml. Drops are resolved against items when one is
// supplied: a name the item database does not know is skipped, matching
// MobDatabase::parseDropNode ("Item %s does not exist", src/map/mob.cpp:7106).
// Rates are capped at 10000, the roll's scale.
func (r Root) LoadMobs(items *Items) (*Mobs, error) {
	rows, err := readDatabase[Mob](filepath.Join(r.Dir, "mob_db.yml"))
	if err != nil {
		return nil, err
	}
	out := &Mobs{byID: make(map[uint32]Mob, len(rows))}
	for _, m := range rows {
		if m.ID == 0 {
			continue
		}
		if m.Level == 0 {
			m.Level = 1
		}
		if m.HP == 0 {
			m.HP = 1
		}
		m.Drops = resolveDrops(m.Drops, items)
		out.byID[m.ID] = m
	}
	if len(out.byID) == 0 {
		return nil, errors.New("data: mob database is empty")
	}
	return out, nil
}

// maxMobDrop is MAX_MOB_DROP: the rows a mob's table keeps
// (src/map/mob.hpp:27).
const maxMobDrop = 10

// resolveDrops turns a mob's drop rows into ids and applies the fork's bounds:
// at most maxMobDrop rows, a rate in 1..10000, and a name the item database
// knows. Everything else is skipped rather than guessed at.
func resolveDrops(rows []MobDrop, items *Items) []MobDrop {
	var out []MobDrop
	for _, d := range rows {
		if len(out) == maxMobDrop {
			break
		}
		if items == nil || d.Item == "" || d.Rate <= 0 {
			continue
		}
		id, ok := items.ByAegisName(d.Item)
		if !ok {
			continue
		}
		if d.Rate > 10000 {
			d.Rate = 10000
		}
		d.ID = id
		out = append(out, d)
	}
	return out
}

// Get returns one mob.
func (m *Mobs) Get(id uint32) (Mob, bool) {
	v, ok := m.byID[id]
	return v, ok
}

// Set replaces one row. It exists for tests that need a controlled drop table
// without editing mob_db.yml; the loader is still the only production writer.
func (m *Mobs) Set(id uint32, mob Mob) { m.byID[id] = mob }

// Len reports how many mobs loaded.
func (m *Mobs) Len() int { return len(m.byID) }

// JobExp is the experience curve for one job group, as job_exp.yml defines it:
// a job set plus per-level rows for base and job experience.
type JobExp struct {
	Jobs         map[string]bool `yaml:"Jobs"`
	MaxBaseLevel int             `yaml:"MaxBaseLevel"`
	MaxJobLevel  int             `yaml:"MaxJobLevel"`
	BaseExp      []ExpStep       `yaml:"BaseExp"`
	JobExp       []ExpStep       `yaml:"JobExp"`
}

// ExpStep is one level's requirement.
type ExpStep struct {
	Level int    `yaml:"Level"`
	Exp   uint64 `yaml:"Exp"`
}

// ExpTable answers experience questions the map server asks: how much is
// needed for the next level, given a class.
type ExpTable struct {
	rows []JobExp
}

// LoadExp reads job_exp.yml.
func (r Root) LoadExp() (*ExpTable, error) {
	rows, err := readDatabase[JobExp](filepath.Join(r.Dir, "job_exp.yml"))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("data: experience table is empty")
	}
	return &ExpTable{rows: rows}, nil
}

// BaseToNextLevel returns the base experience needed to leave baseLevel. The
// job's curve is spread over every row that claims it — a later row overrides
// an earlier one's steps, which is how job_exp.yml adds a job's own JobExp
// after the shared table (job_exp.yml:88 and :564 both claim Novice) — so the
// last row carrying a BaseExp table answers. Levels below 1 or past the table
// return 0, which callers treat as "no further level".
func (e *ExpTable) BaseToNextLevel(job string, baseLevel int) uint64 {
	if baseLevel < 1 {
		return 0
	}
	var out uint64
	for _, row := range e.rows {
		if len(row.Jobs) > 0 && !row.Jobs[job] {
			continue
		}
		if len(row.BaseExp) == 0 {
			continue
		}
		out = stepExp(row.BaseExp, baseLevel)
	}
	return out
}

// stepExp finds the requirement to leave level, tolerating a table that is not
// indexed by level (rAthena allows Level values to start elsewhere).
func stepExp(steps []ExpStep, level int) uint64 {
	for _, s := range steps {
		if s.Level == level {
			return s.Exp
		}
	}
	return 0
}

// JobToNextLevel is BaseToNextLevel for job experience. The pre-renewal table
// keeps JobExp in a later row than BaseExp for the same job (job_exp.yml:568 for
// Novice), so a job's own step list wins over an earlier row's absence.
func (e *ExpTable) JobToNextLevel(job string, jobLevel int) uint64 {
	if jobLevel < 1 {
		return 0
	}
	var out uint64
	for _, row := range e.rows {
		if len(row.Jobs) > 0 && !row.Jobs[job] {
			continue
		}
		if len(row.JobExp) == 0 {
			continue
		}
		out = stepExp(row.JobExp, jobLevel)
	}
	return out
}

// MaxJobLevel is JobDatabase::get_maxJobLv (src/map/pc.cpp:8660): the
// MaxJobLevel of the first row claiming the job, MAX_LEVEL when none names one.
func (e *ExpTable) MaxJobLevel(job string) int {
	if e != nil {
		for _, row := range e.rows {
			if len(row.Jobs) > 0 && !row.Jobs[job] {
				continue
			}
			if row.MaxJobLevel > 0 {
				return row.MaxJobLevel
			}
		}
	}
	return maxLevel
}

// MaxBaseLevel is the base half of MaxJobLevel; job_stats.yml names it, so
// this is the job_exp.yml fallback for a caller without a JobStats.
func (e *ExpTable) MaxBaseLevel(job string) int {
	if e != nil {
		for _, row := range e.rows {
			if len(row.Jobs) > 0 && !row.Jobs[job] {
				continue
			}
			if row.MaxBaseLevel > 0 {
				return row.MaxBaseLevel
			}
		}
	}
	return maxLevel
}

// JobName normalises a job id to the token job_exp.yml and the client use.
// v1 only needs the first classes; anything else falls back to the novice row,
// which every fork's table claims.
func JobName(jobID uint16) string {
	switch jobID {
	case 0:
		return "Novice"
	case 1:
		return "Swordman"
	case 2:
		return "Mage"
	case 3:
		return "Archer"
	case 4:
		return "Acolyte"
	case 5:
		return "Merchant"
	case 6:
		return "Thief"
	default:
		return "Novice"
	}
}
