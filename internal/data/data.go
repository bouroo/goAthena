// Package data loads rAthena's YAML game databases (pre-renewal tree) into
// read-only Go tables. The files are the authority, not this package: every
// field a loader understands is documented against the rAthena schema, and
// anything it does not understand is ignored rather than guessed at.
package data

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
func Open(dir string) (Root, error) {
	for _, want := range []string{"item_db_usable.yml", "mob_db.yml"} {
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
	ID            uint32   `yaml:"Id"`
	AegisName     string   `yaml:"AegisName"`
	Name          string   `yaml:"Name"`
	Type          ItemType `yaml:"Type"`
	SubType       string   `yaml:"SubType"`
	Buy           int      `yaml:"Buy"`
	Sell          int      `yaml:"Sell"`
	Weight        int      `yaml:"Weight"`
	Attack        int      `yaml:"Attack"`
	Defense       int      `yaml:"Defense"`
	Slots         int      `yaml:"Slots"`
	EquipLevelMin int      `yaml:"EquipLevelMin"`
	Script        string   `yaml:"Script"`
	OnEquipScript string   `yaml:"OnEquipScript"`
}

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

// BaseToNextLevel returns the base experience needed to leave baseLevel, for
// the first job group that claims job. Levels below 1 or past the table return
// 0, which callers treat as "no further level".
func (e *ExpTable) BaseToNextLevel(job string, baseLevel int) uint64 {
	if baseLevel < 1 {
		return 0
	}
	for _, row := range e.rows {
		if len(row.Jobs) > 0 && !row.Jobs[job] {
			continue
		}
		return stepExp(row.BaseExp, baseLevel)
	}
	return 0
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

// JobToNextLevel is BaseToNextLevel for job experience.
func (e *ExpTable) JobToNextLevel(job string, jobLevel int) uint64 {
	if jobLevel < 1 {
		return 0
	}
	for _, row := range e.rows {
		if len(row.Jobs) > 0 && !row.Jobs[job] {
			continue
		}
		return stepExp(row.JobExp, jobLevel)
	}
	return 0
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
