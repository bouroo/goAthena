package world

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// SpawnPoint is one parsed `monster` line: npc/pre-re/mobs' spawn syntax.
//
// The fork parses the same lines with its script engine (npc_parse_mob,
// src/map/npc.cpp:5215). M5 implements the `monster` command and its documented
// forms only, as the fork's comment at src/map/npc.cpp:5228 spells them:
//
//	<map>{,<x>,<y>{,<xs>,<ys>}} <TAB> monster <TAB> <name> <TAB> <id>,<count>{,<delay1>{,<delay2>{,<event>{,<size>{,<ai>}}}}}
//
// `boss_monster` is the same shape with a flag (src/map/npc.cpp:5226). Anything
// else — `script` NPCs, `mapflag`, warps, shops — is a parse-time error carrying
// file:line, because a spawn tree half-parsed would look like an empty world.
type SpawnPoint struct {
	Map    string
	MobID  uint32
	Name   string
	X, Y   uint16
	XS, YS uint16
	Count  int
	// DelayMS is the line's delay1: how long after death the mob returns.
	// 0 means "the shard default" (ShardConfig.RespawnMS).
	DelayMS int64
	Boss    bool
	// File and Line locate the definition, for logs and errors.
	File string
	Line int
}

// spawnState is a SpawnPoint plus how many of it are up.
type spawnState struct {
	point SpawnPoint
	alive int
}

// supportedSpawnCommands are the commands this parser accepts. npc_parse_mob
// reads both monster and boss_monster (dispatched at src/map/npc.cpp:5810).
var supportedSpawnCommands = map[string]bool{
	"monster":      true,
	"boss_monster": true,
}

// LoadSpawns reads every .txt under dir and returns the spawn points of the
// given maps. A line for a map outside wanted is parsed and then dropped: a
// syntax error in the same tree still fails the boot, since a partial load is
// worse than a loud stop.
//
// minRespawnMS is rAthena's floor for a line's own delay: npc_parse_mob falls
// back to 5000 when delay1 is below battle_config.mob_respawn_time
// (src/map/npc.cpp:5283, value 1000 in conf/battle/monster.conf:333).
func LoadSpawns(dir string, wanted map[string]bool, minRespawnMS int64) ([]SpawnPoint, error) {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".txt") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("world: walk spawn dir %s: %w", dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("world: no spawn files under %s", dir)
	}
	sort.Strings(files)

	var out []SpawnPoint
	for _, path := range files {
		points, err := parseSpawnFile(path, wanted, minRespawnMS)
		if err != nil {
			return nil, err
		}
		out = append(out, points...)
	}
	return out, nil
}

// LoadSpawnFiles reads an explicit list of spawn files. It is the form the
// configuration uses: the fork keeps spawns and script NPCs in the same tree
// (npc/pre-re/mobs/dungeons, .../fields), and a strict loader pointed at the
// whole tree would stop on the first `script` line. A deployment names the
// files it wants spawned; every line of those files must still be a
// `monster`/`boss_monster` line or the boot fails with file:line.
func LoadSpawnFiles(files []string, wanted map[string]bool, minRespawnMS int64) ([]SpawnPoint, error) {
	if len(files) == 0 {
		return nil, errors.New("world: no spawn files configured")
	}
	var out []SpawnPoint
	for _, path := range files {
		points, err := parseSpawnFile(path, wanted, minRespawnMS)
		if err != nil {
			return nil, err
		}
		out = append(out, points...)
	}
	return out, nil
}

// parseSpawnFile reads one spawn script file.
func parseSpawnFile(path string, wanted map[string]bool, minRespawnMS int64) ([]SpawnPoint, error) {
	f, err := os.Open(path) //nolint:gosec // operator-configured data root
	if err != nil {
		return nil, fmt.Errorf("world: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return parseSpawns(f, path, wanted, minRespawnMS)
}

// parseSpawns is the parser proper, split from the file read so a test can feed
// it bytes and still see the file:line contract.
func parseSpawns(r io.Reader, path string, wanted map[string]bool, minRespawnMS int64) ([]SpawnPoint, error) {
	var out []SpawnPoint
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "//") {
			continue
		}
		// The fork splits a script line into four tab-separated words and
		// refuses a line with fewer than two (npc_parsesrcfile,
		// src/map/npc.cpp:5641).
		fields := strings.Split(sc.Text(), "\t")
		if len(fields) < 2 {
			return nil, spawnError(path, line, "expected at least 2 tab-separated words")
		}
		command := strings.TrimSpace(fields[1])
		if !supportedSpawnCommands[command] {
			return nil, spawnError(path, line,
				"unsupported command %q: M5 parses only monster and boss_monster", command)
		}
		if len(fields) < 4 {
			return nil, spawnError(path, line, "%s needs map, name and id,count", command)
		}
		sp, err := parseMonsterLine(fields, minRespawnMS)
		if err != nil {
			return nil, spawnError(path, line, "%v", err)
		}
		sp.Line, sp.File = line, path
		sp.Boss = command == "boss_monster"
		if wanted[sp.Map] {
			out = append(out, sp)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("world: read %s: %w", path, err)
	}
	return out, nil
}

// parseMonsterLine decodes the four words of a monster line; the shapes are the
// ones npc_parse_mob's sscanf calls accept (src/map/npc.cpp:5231-5234).
func parseMonsterLine(fields []string, minRespawnMS int64) (SpawnPoint, error) {
	var sp SpawnPoint
	if err := parseSpawnLocation(strings.TrimSpace(fields[0]), &sp); err != nil {
		return sp, err
	}
	// w3 is `<name>{,<level>}`: the level is accepted and ignored, because v1
	// takes the mob's level from mob_db.yml.
	name := strings.SplitN(strings.TrimSpace(fields[2]), ",", 2)[0]
	if name == "" {
		return sp, fmt.Errorf("empty mob name")
	}
	sp.Name = name

	w4 := strings.Split(strings.TrimSpace(fields[3]), ",")
	if len(w4) < 2 {
		return sp, fmt.Errorf("%q needs <id>,<count>", fields[3])
	}
	id, err := strconv.ParseUint(strings.TrimSpace(w4[0]), 10, 32)
	if err != nil {
		return sp, fmt.Errorf("mob id %q: %w", w4[0], err)
	}
	if id == 0 {
		return sp, fmt.Errorf("mob id 0")
	}
	sp.MobID = uint32(id)

	count, err := strconv.Atoi(strings.TrimSpace(w4[1]))
	if err != nil {
		return sp, fmt.Errorf("count %q: %w", w4[1], err)
	}
	// npc_parse_mob: `if( num < 1 || num > 1000 )` (src/map/npc.cpp:5277).
	if count < 1 || count > 1000 {
		return sp, fmt.Errorf("count %d: want 1..1000", count)
	}
	sp.Count = count

	if len(w4) < 3 {
		return sp, nil
	}
	delay, err := strconv.Atoi(strings.TrimSpace(w4[2]))
	if err != nil {
		return sp, fmt.Errorf("delay1 %q: %w", w4[2], err)
	}
	switch {
	case delay == 0:
		sp.DelayMS = 0
	case int64(delay) < minRespawnMS:
		// npc_parse_mob's warning names 5 seconds as the replacement
		// (src/map/npc.cpp:5283).
		sp.DelayMS = 5000
	default:
		sp.DelayMS = int64(delay)
	}
	// delay2 (variance), event, size and ai are accepted and ignored: none of
	// them changes what a client sees at M5.
	return sp, nil
}

// parseSpawnLocation reads `<map>{,<x>,<y>{,<xs>,<ys>}}`, npc_parse_mob's w1.
func parseSpawnLocation(w1 string, sp *SpawnPoint) error {
	parts := strings.Split(w1, ",")
	if len(parts) != 1 && len(parts) != 3 && len(parts) != 5 {
		return fmt.Errorf("spawn location %q: want map{,x,y{,xs,ys}}", w1)
	}
	sp.Map = strings.TrimSpace(parts[0])
	if sp.Map == "" {
		return fmt.Errorf("empty map name")
	}
	if len(parts) == 1 {
		return nil
	}
	x, err := parseCoord(parts[1])
	if err != nil {
		return fmt.Errorf("spawn x: %w", err)
	}
	y, err := parseCoord(parts[2])
	if err != nil {
		return fmt.Errorf("spawn y: %w", err)
	}
	sp.X, sp.Y = x, y
	if len(parts) == 5 {
		xs, err := parseCoord(parts[3])
		if err != nil {
			return fmt.Errorf("spawn xs: %w", err)
		}
		ys, err := parseCoord(parts[4])
		if err != nil {
			return fmt.Errorf("spawn ys: %w", err)
		}
		sp.XS, sp.YS = xs, ys
	}
	return nil
}

func parseCoord(s string) (uint16, error) {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 16)
	if err != nil {
		return 0, err
	}
	return uint16(v), nil
}

// spawnError is the file:line form every parser error takes, matching the
// plan's "unsupported opcode -> parse-time error listing file:line".
func spawnError(path string, line int, format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", path, line, fmt.Sprintf(format, args...))
}
