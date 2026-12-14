package world

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/bouroo/goAthena/internal/protocol"
)

// This file is M8's NPC half: the parser for `script` NPC lines, the compiler
// for the deliberately tiny script subset, and the NPC entities themselves.
//
// The fork parses the same lines with its script engine (npc_parsesrcfile,
// src/map/npc.cpp:5641) and runs ~29k lines of script.cpp. v1 accepts seven
// statements and refuses every other one with file:line, because a script that
// half-runs is worse than one that refuses to load.

// NPC is one parsed `script` line.
type NPC struct {
	Map    string
	X, Y   uint16
	Dir    uint8
	Name   string
	Sprite uint16
	Script *Script
	File   string
	Line   int
}

// Script is a compiled NPC body: one statement per line of text.
type Script struct {
	Stmts []Stmt
}

// op is the statement kind the compiler recognises.
type op uint8

const (
	opMes op = iota
	opNext
	opSelect
	opInput
	opClose
	opWarp
	opStorage
)

// Stmt is one compiled statement.
type Stmt struct {
	Op op
	// Text is the mes body or the select's entry list (entries are split on
	// ':' by the caller), and the warp's map name.
	Text string
	// Var is the input statement's variable name, with its leading '@'.
	Var string
	// X, Y are the warp's destination.
	X, Y uint16
	Line int
}

// scriptCommand maps a statement name to its op. Every name here is a fork
// builtin of the same name (BUILDIN_DEF at src/map/script.cpp:28104 onward),
// except `storage`, which is this tree's stand-in for `openstorage` (see
// docs/handoff.md §6).
var scriptCommand = map[string]op{
	"mes":     opMes,
	"next":    opNext,
	"select":  opSelect,
	"input":   opInput,
	"close":   opClose,
	"warp":    opWarp,
	"storage": opStorage,
}

// maxScriptStatements bounds a compiled body. A v1 NPC is a dialog of a few
// lines; the bound keeps a malformed file from compiling an unbounded list.
const maxScriptStatements = 256

// LoadNPCs reads the configured NPC script files and returns the NPCs of the
// wanted maps. A `duplicate(...)` line is skipped, because v1 has no shared
// script objects to clone; every other line must be a `script` NPC or the boot
// fails with file:line.
func LoadNPCs(files []string, wanted map[string]bool) ([]NPC, error) {
	var out []NPC
	for _, path := range files {
		npcs, err := parseNPCFile(path, wanted)
		if err != nil {
			return nil, err
		}
		out = append(out, npcs...)
	}
	return out, nil
}

// parseNPCFile reads one NPC script file.
func parseNPCFile(path string, wanted map[string]bool) ([]NPC, error) {
	f, err := os.Open(path) //nolint:gosec // operator-configured data root
	if err != nil {
		return nil, fmt.Errorf("world: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	return parseNPCs(f, path, wanted)
}

// parseNPCs is the parser proper, split from the file read so a test can feed
// it bytes and still see the file:line contract.
//
// A script body starts after the fourth tab-separated word and runs to the
// closing brace, which may be on a later line; the body's own newlines and
// colons separate statements (see splitStatements).
func parseNPCs(r io.Reader, path string, wanted map[string]bool) ([]NPC, error) {
	var out []NPC
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" || strings.HasPrefix(text, "//") {
			continue
		}
		parsed, skip, err := parseNPCHeader(sc.Text(), path, line)
		if err != nil {
			return nil, err
		}
		if skip {
			continue
		}
		// The body: everything after the sprite's comma, plus as many
		// following lines as the braces need.
		for !bracesBalanced(parsed.body) {
			if !sc.Scan() {
				return nil, npcError(path, line, "unterminated script body")
			}
			line++
			parsed.body += "\n" + sc.Text()
		}
		script, err := compileScript(parsed.body, path, line)
		if err != nil {
			return nil, err
		}
		parsed.Script = script
		if wanted[parsed.Map] {
			out = append(out, parsed.NPC)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("world: read %s: %w", path, err)
	}
	return out, nil
}

// parsedLine is an NPC line whose body has not been read yet.
type parsedLine struct {
	NPC
	body string
}

// parseNPCHeader reads the four tab-separated words of a script line. skip is
// true for a duplicate(...) line, which names a script object v1 has no
// registry for.
func parseNPCHeader(text, path string, line int) (parsedLine, bool, error) {
	var out parsedLine
	fields := strings.Split(text, "\t")
	if len(fields) < 2 {
		return out, false, npcError(path, line, "expected at least 2 tab-separated words")
	}
	command := strings.TrimSpace(fields[1])
	if strings.HasPrefix(command, "duplicate") {
		return out, true, nil
	}
	if command != "script" {
		return out, false, npcError(path, line,
			"unsupported command %q: this loader parses script NPCs and skips duplicates only", command)
	}
	if len(fields) < 4 {
		return out, false, npcError(path, line, "script needs map, name and sprite")
	}
	out.File, out.Line = path, line
	if err := parseNPCLocation(fields[0], &out.NPC); err != nil {
		return out, false, npcError(path, line, "%v", err)
	}
	out.Name = npcDisplayName(strings.TrimSpace(fields[2]))
	if out.Name == "" {
		return out, false, npcError(path, line, "empty NPC name")
	}
	sprite := strings.SplitN(strings.TrimSpace(fields[3]), ",", 2)[0]
	id, err := parseCoord(sprite)
	if err != nil {
		return out, false, npcError(path, line, "sprite %q: %v", sprite, err)
	}
	out.Sprite = id
	// A tab after the sprite is common in hand-written files, so the rest of
	// the line is joined before the body is trimmed.
	rest := strings.Join(fields[3:], "\t")
	body := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), sprite))
	out.body = strings.TrimPrefix(body, ",")
	return out, false, nil
}

// parseNPCLocation reads `<map>,<x>,<y>,<dir>`.
func parseNPCLocation(w string, npc *NPC) error {
	parts := strings.Split(w, ",")
	if len(parts) < 3 {
		return fmt.Errorf("location %q needs map,x,y", w)
	}
	npc.Map = strings.TrimSpace(parts[0])
	if npc.Map == "" {
		return fmt.Errorf("empty map name")
	}
	x, err := parseCoord(parts[1])
	if err != nil {
		return fmt.Errorf("x %q: %w", parts[1], err)
	}
	y, err := parseCoord(parts[2])
	if err != nil {
		return fmt.Errorf("y %q: %w", parts[2], err)
	}
	npc.X, npc.Y = x, y
	if len(parts) > 3 {
		dir, err := parseCoord(parts[3])
		if err != nil {
			return fmt.Errorf("dir %q: %w", parts[3], err)
		}
		npc.Dir = uint8(dir % 8)
	}
	return nil
}

// npcDisplayName is the name the client draws: everything before the `#`
// unique tag and the `::` label (npc_parsesrcfile splits the same way).
func npcDisplayName(raw string) string {
	if i := strings.Index(raw, "::"); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.Index(raw, "#"); i >= 0 {
		raw = raw[:i]
	}
	return strings.TrimSpace(raw)
}

// bracesBalanced reports whether the body already holds its closing brace.
func bracesBalanced(body string) bool {
	depth, inString := 0, false
	for _, c := range body {
		switch {
		case c == '"':
			inString = !inString
		case inString:
		case c == '{':
			depth++
		case c == '}':
			depth--
		}
	}
	return depth <= 0
}

// splitStatements cuts a script body into statement texts. It drops the
// enclosing braces, the `//` comments, and every separator: ';', a newline and
// an unquoted ':'. A quoted string keeps its separators, which is what makes
// `select("Yes:No")` one statement.
func splitStatements(body string) []string {
	var (
		out      []string
		cur      strings.Builder
		inString bool
	)
	flush := func() {
		if s := strings.TrimSpace(cur.String()); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for i := range len(body) {
		c := body[i]
		switch {
		case c == '"':
			inString = !inString
			cur.WriteByte(c)
		case inString:
			cur.WriteByte(c)
		case c == '/' && i+1 < len(body) && body[i+1] == '/':
			for i < len(body) && body[i] != '\n' {
				i++
			}
			flush()
		case strings.ContainsRune(";\n:{}", rune(c)):
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// compileScript compiles one body. Every statement outside the subset is an
// error naming file:line and the statement itself.
func compileScript(body, path string, startLine int) (*Script, error) {
	stmts := splitStatements(body)
	if len(stmts) == 0 {
		return nil, npcError(path, startLine, "empty script body")
	}
	if len(stmts) > maxScriptStatements {
		return nil, npcError(path, startLine, "script has %d statements, the bound is %d", len(stmts), maxScriptStatements)
	}
	script := &Script{Stmts: make([]Stmt, 0, len(stmts))}
	for _, text := range stmts {
		name, rest := splitWord(text)
		kind, ok := scriptCommand[name]
		if !ok {
			return nil, npcError(path, startLine, "unsupported statement %q", text)
		}
		st := Stmt{Op: kind, Line: startLine}
		switch kind {
		case opMes:
			msg, err := parseStringArg(rest)
			if err != nil {
				return nil, npcError(path, startLine, "mes: %v", err)
			}
			st.Text = msg
		case opSelect:
			list, err := parseSelectArg(rest)
			if err != nil {
				return nil, npcError(path, startLine, "select: %v", err)
			}
			st.Text = list
		case opInput:
			v := strings.TrimSpace(rest)
			if !isScriptVar(v) {
				return nil, npcError(path, startLine, "input: want a @variable, got %q", v)
			}
			st.Var = v
		case opWarp:
			mapName, x, y, err := parseWarpArg(rest)
			if err != nil {
				return nil, npcError(path, startLine, "warp: %v", err)
			}
			st.Text, st.X, st.Y = mapName, x, y
		case opNext, opClose, opStorage:
			if strings.TrimSpace(rest) != "" {
				return nil, npcError(path, startLine, "%s takes no arguments, got %q", name, rest)
			}
		}
		script.Stmts = append(script.Stmts, st)
	}
	return script, nil
}

// splitWord cuts a statement into its command and the remaining argument text.
func splitWord(s string) (string, string) {
	s = strings.TrimSpace(s)
	for i := range len(s) {
		switch s[i] {
		case ' ', '\t', '(':
			return s[:i], s[i:]
		}
	}
	return s, ""
}

// parseStringArg reads one double-quoted string and nothing else.
func parseStringArg(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '"' {
		return "", fmt.Errorf("want a quoted string, got %q", s)
	}
	end := strings.IndexByte(s[1:], '"')
	if end < 0 {
		return "", fmt.Errorf("unterminated string %q", s)
	}
	if strings.TrimSpace(s[end+2:]) != "" {
		return "", fmt.Errorf("unexpected text after the string: %q", s[end+2:])
	}
	return s[1 : end+1], nil
}

// parseSelectArg reads `("a:b:c")`, the form the fork's select takes.
func parseSelectArg(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "(")
	s = strings.TrimSuffix(strings.TrimSpace(s), ")")
	list, err := parseStringArg(s)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(list) == "" {
		return "", fmt.Errorf("empty menu")
	}
	return list, nil
}

// parseWarpArg reads `"map",x,y`.
func parseWarpArg(s string) (string, uint16, uint16, error) {
	s = strings.TrimSpace(s)
	mapName, err := parseStringArg(strings.SplitN(s, ",", 2)[0])
	if err != nil {
		return "", 0, 0, err
	}
	rest := strings.TrimPrefix(s, strings.SplitN(s, ",", 2)[0])
	parts := strings.Split(strings.TrimPrefix(rest, ","), ",")
	if len(parts) != 2 {
		return "", 0, 0, fmt.Errorf(`want "map",x,y, got %q`, s)
	}
	x, err := parseCoord(parts[0])
	if err != nil {
		return "", 0, 0, fmt.Errorf("x %q: %w", parts[0], err)
	}
	y, err := parseCoord(parts[1])
	if err != nil {
		return "", 0, 0, fmt.Errorf("y %q: %w", parts[1], err)
	}
	return mapName, x, y, nil
}

// isScriptVar accepts the fork's `@name` temporary-variable form.
func isScriptVar(s string) bool {
	if len(s) < 2 || s[0] != '@' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// npcError is the file:line form every parser error takes, matching the mob
// loader's contract.
func npcError(path string, line int, format string, args ...any) error {
	return fmt.Errorf("%s:%d: %s", path, line, fmt.Sprintf(format, args...))
}

// spawnNPC places one parsed NPC and announces it. An NPC never walks, fights
// or respawns; it is a fixed object with a script.
func (s *Shard) spawnNPC(n NPC) {
	e := &entity{
		id:   s.nextMob,
		kind: kindNpc,
		m:    s.mapFor(n.Map),
		name: n.Name,
		x:    n.X,
		y:    n.Y,
		dir:  n.Dir,
		npc:  &n,
	}
	s.nextMob++
	e.look = appearance{
		job:   n.Sprite,
		level: 1,
		speed: protocol.DefaultWalkSpeed,
		maxHP: -1,
		hp:    -1,
		xSize: 0,
		ySize: 0,
		sex:   1,
	}
	buildEntry(e)
	s.add(e)
	s.announce(e)
}
