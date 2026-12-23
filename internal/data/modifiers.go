package data

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// elementIndex maps rAthena element names (case-insensitive) to 0..9.
var elementIndex = map[string]int{
	"neutral": 0,
	"water":   1,
	"earth":   2,
	"fire":    3,
	"wind":    4,
	"poison":  5,
	"holy":    6,
	"dark":    7,
	"ghost":   8,
	"undead":  9,
}

// sizeIndex maps rAthena target size names (case-insensitive) to 0..2.
var sizeIndex = map[string]int{
	"small":  0,
	"medium": 1,
	"large":  2,
}

// attrFixRow mirrors one level block of db/pre-re/attr_fix.yml.
type attrFixRow struct {
	Level   int              `yaml:"Level"`
	Neutral map[string]int32 `yaml:"Neutral"`
	Water   map[string]int32 `yaml:"Water"`
	Earth   map[string]int32 `yaml:"Earth"`
	Fire    map[string]int32 `yaml:"Fire"`
	Wind    map[string]int32 `yaml:"Wind"`
	Poison  map[string]int32 `yaml:"Poison"`
	Holy    map[string]int32 `yaml:"Holy"`
	Dark    map[string]int32 `yaml:"Dark"`
	Ghost   map[string]int32 `yaml:"Ghost"`
	Undead  map[string]int32 `yaml:"Undead"`
}

func (r attrFixRow) columns() [10]map[string]int32 {
	return [10]map[string]int32{
		r.Neutral, r.Water, r.Earth, r.Fire, r.Wind,
		r.Poison, r.Holy, r.Dark, r.Ghost, r.Undead,
	}
}

// AttrTable stores elemental damage percentages indexed by
// [defLevel-1][atkElement][defElement].
type AttrTable [4][10][10]int32

// DefaultAttrTable returns an all-100% elemental table.
func DefaultAttrTable() AttrTable {
	var t AttrTable
	for lvl := range t {
		for a := range t[lvl] {
			for d := range t[lvl][a] {
				t[lvl][a][d] = 100
			}
		}
	}
	return t
}

// LoadAttrFix loads db/pre-re/attr_fix.yml.
func (r Root) LoadAttrFix() (AttrTable, error) {
	path := filepath.Join(r.Dir, "attr_fix.yml")
	rows, err := readDatabase[attrFixRow](path)
	if err != nil {
		return AttrTable{}, err
	}
	t := DefaultAttrTable()
	for _, row := range rows {
		if row.Level < 1 || row.Level > len(t) {
			return AttrTable{}, fmt.Errorf("data: attr_fix level %d out of range 1..4", row.Level)
		}
		for atk, cols := range row.columns() {
			for defName, val := range cols {
				def, ok := elementIndex[strings.ToLower(defName)]
				if !ok {
					continue
				}
				t[row.Level-1][atk][def] = val
			}
		}
	}
	return t, nil
}

// Ratio returns the percentage modifier (default 100) for atkElem hitting a
// target with defElem at defLevel (1..4).
func (t AttrTable) Ratio(defLevel int, atkElem, defElem string) int32 {
	if defLevel < 1 {
		defLevel = 1
	}
	if defLevel > len(t) {
		defLevel = len(t)
	}
	atk, ok := elementIndex[strings.ToLower(atkElem)]
	if !ok {
		return 100
	}
	def, ok := elementIndex[strings.ToLower(defElem)]
	if !ok {
		return 100
	}
	return t[defLevel-1][atk][def]
}

// Apply scales damage by the elemental modifier percentage (battle_attr_fix:
// damage * ratio / 100).
func (t AttrTable) Apply(damage int32, defLevel int, atkElem, defElem string) int32 {
	ratio := t.Ratio(defLevel, atkElem, defElem)
	if ratio == 100 {
		return damage
	}
	return damage * ratio / 100
}

type sizeFixRow struct {
	Weapon string `yaml:"Weapon"`
	Small  *int32 `yaml:"Small"`
	Medium *int32 `yaml:"Medium"`
	Large  *int32 `yaml:"Large"`
}

// SizeTable stores weapon-to-target-size damage percentages (0=Small,
// 1=Medium, 2=Large).
type SizeTable map[string][3]int32

// LoadSizeFix loads db/size_fix.yml and overlays db/pre-re/size_fix.yml when
// present (matching the base file's Footer.Imports).
func (r Root) LoadSizeFix() (SizeTable, error) {
	out := make(SizeTable)
	basePath := filepath.Join(filepath.Dir(r.Dir), "size_fix.yml")
	if err := mergeSizeFix(out, basePath, false); err != nil {
		return nil, err
	}
	overridePath := filepath.Join(r.Dir, "size_fix.yml")
	if err := mergeSizeFix(out, overridePath, true); err != nil {
		return nil, err
	}
	return out, nil
}

func mergeSizeFix(dst SizeTable, path string, optional bool) error {
	rows, err := readDatabase[sizeFixRow](path)
	if err != nil {
		if optional && errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, row := range rows {
		key := strings.ToLower(row.Weapon)
		vals, ok := dst[key]
		if !ok {
			vals = [3]int32{100, 100, 100}
		}
		if row.Small != nil {
			vals[0] = *row.Small
		}
		if row.Medium != nil {
			vals[1] = *row.Medium
		}
		if row.Large != nil {
			vals[2] = *row.Large
		}
		dst[key] = vals
	}
	return nil
}

// Ratio returns the percentage modifier (default 100) for weaponSubType hitting
// a target of targetSize.
func (s SizeTable) Ratio(weaponSubType, targetSize string) int32 {
	if s == nil || weaponSubType == "" {
		return 100
	}
	vals, ok := s[strings.ToLower(weaponSubType)]
	if !ok {
		return 100
	}
	idx, ok := sizeIndex[strings.ToLower(targetSize)]
	if !ok {
		return 100
	}
	return vals[idx]
}
