// Command gen regenerates internal/protocol/lengths_map.go from the rAthena
// fork's client packet table.
//
// It does not parse C++. It compiles a throwaway C++ TU against
// third_party/rathenaThailand that redefines packet()/parseable_packet() to
// print their arguments, so the emitted table is exactly what the fork's
// preprocessor produced at PACKETVER 20250604 — including every #if that a
// hand transcription would get wrong (0x0436 is FriendsListAdd here, not
// CZ_ENTER).
//
// Usage, from the repo root:
//
//	go run ./internal/protocol/gen
//
// Requires clang++ and the third_party submodule checked out.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// probeTemplate is the translation unit the generator compiles: it includes the
// fork's own packet DB after redefining the registration macros to print.
const probeTemplate = `#include <map/packets.hpp>
#include <cstdio>
#include "%[1]s/stubs.hpp"
#define PDB(cmd, len, handler) printf("0x%%04X\t%%d\n", (unsigned)(cmd), (int)(len));
void gen(){
#include "%[1]s/packetdb.hpp"
}
int main(){ gen(); return 0; }
`

const (
	tableHeader = `// Code generated from third_party/rathenaThailand/src/map/clif_packetdb.hpp at
// PACKETVER 20250604. DO NOT EDIT.

package protocol

// mapInboundLengths is the map server client-packet table: every opcode a
// client may send to :5121 and its declared wire length, with -1 for a
// variable-length packet that carries its own uint16 length at offset 2.
// Opcodes absent from this map do not exist at this PACKETVER and close the
// connection.
var mapInboundLengths = map[uint16]int{
`
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run() error {
	src := filepath.Join("third_party", "rathenaThailand", "src")
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("rAthena fork not found at %s: %w", src, err)
	}

	packetdb, err := os.ReadFile(filepath.Join(src, "map", "clif_packetdb.hpp")) //nolint:gosec // fixed path under the checked-out fork
	if err != nil {
		return err
	}
	rewritten := strings.ReplaceAll(string(packetdb),
		"#define packet(cmd,length) packetdb_addpacket(cmd,length,nullptr,0)",
		`#define packet(cmd,length) PDB(cmd,length,"-")`)
	rewritten = strings.ReplaceAll(rewritten,
		"#define parseable_packet(cmd,length,func,...) packetdb_addpacket(cmd,length,func,__VA_ARGS__,0)",
		`#define parseable_packet(cmd,length,func,...) PDB(cmd,length,#func)`)
	tmp, err := os.MkdirTemp("", "goathena-gen-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := os.WriteFile(filepath.Join(tmp, "packetdb.hpp"), []byte(rewritten), 0o600); err != nil { //nolint:gosec // private 0700 temp dir
		return err
	}

	// The packet table names ~290 handlers; declare them so the TU compiles.
	handlers := handlerNames(string(packetdb))
	var stubs strings.Builder
	for _, h := range handlers {
		fmt.Fprintf(&stubs, "void %s(void);\n", h)
	}
	if err := os.WriteFile(filepath.Join(tmp, "stubs.hpp"), []byte(stubs.String()), 0o600); err != nil { //nolint:gosec // private 0700 temp dir
		return err
	}

	genPath := filepath.Join(tmp, "gen.cpp")
	if err := os.WriteFile(genPath, []byte(fmt.Sprintf(probeTemplate, tmp)), 0o600); err != nil { //nolint:gosec // private 0700 temp dir
		return err
	}
	args := []string{"-std=c++17", "-w"}
	for _, inc := range []string{
		filepath.Join(src, "..", "3rdparty", "libconfig"),
		filepath.Join(src, "..", "3rdparty", "rapidyaml", "src"),
		filepath.Join(src, "..", "3rdparty", "rapidyaml", "ext", "c4core", "src"),
		filepath.Join(src, "..", "3rdparty", "mysql", "include"),
		src,
		filepath.Join(src, "..", "3rdparty"),
	} {
		args = append(args, "-I", inc)
	}
	binPath := filepath.Join(tmp, "gen")
	args = append(args, "-o", binPath, genPath)

	if out, err := exec.Command("clang++", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("clang++: %w\n%s", err, out)
	}
	raw, err := exec.Command(binPath).Output() //nolint:gosec // binary just built by this command
	if err != nil {
		return err
	}

	rows := lastWins(string(raw))
	var b strings.Builder
	b.WriteString(tableHeader)
	for _, r := range rows {
		fmt.Fprintf(&b, "\t%s: %s,\n", r.opcode, r.length)
	}
	b.WriteString("}\n")
	return os.WriteFile(filepath.Join("internal", "protocol", "lengths_map.go"), []byte(b.String()), 0o600)
}

type row struct{ opcode, length string }

// lastWins keeps the final registration per opcode, which is what rAthena's
// packetdb_addpacket does: later blocks overwrite earlier ones.
func lastWins(raw string) []row {
	seen := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 2 {
			continue
		}
		seen[parts[0]] = parts[1]
	}
	out := make([]row, 0, len(seen))
	for opcode, length := range seen {
		out = append(out, row{opcode, length})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].opcode < out[j].opcode })
	return out
}

func handlerNames(packetdb string) []string {
	seen := make(map[string]bool)
	for _, f := range strings.Fields(packetdb) {
		if _, name, ok := strings.Cut(f, "clif_parse_"); ok {
			name = "clif_parse_" + strings.TrimRight(name, "(),;")
			if i := strings.IndexAny(name, "(),;"); i >= 0 {
				name = name[:i]
			}
			seen[name] = true
		}
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}
