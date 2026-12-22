// Command gen regenerates internal/protocol/lengths_map.go or a YAML opcode
// profile for any PACKETVER from the rAthena fork's client packet table.
//
// It does not parse C++. It compiles a throwaway C++ TU against
// third_party/rathenaThailand that redefines packet()/parseable_packet() to
// print their arguments, so the emitted table is exactly what the fork's
// preprocessor produced at the requested PACKETVER — including every #if that a
// hand transcription would get wrong (0x0436 is FriendsListAdd at 20250604, not
// CZ_ENTER).
//
// Usage, from the repo root:
//
//	go run ./internal/protocol/gen
//	go run ./internal/protocol/gen -packetver 20211103 -format yaml -out config/opcodes/20211103.yml
//
// Requires clang++ and the third_party submodule checked out.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/bouroo/goAthena/internal/protocol"
)

// probeTemplate is the translation unit the generator compiles: it includes the
// fork's own packet DB after redefining the registration macros to print.
const probeTemplate = `#include <map/packets.hpp>
#include <cstdio>
#include "%[1]s/stubs.hpp"
#define PDB(cmd, len, handler) printf("0x%%04X\t%%d\t%%s\n", (unsigned)(cmd), (int)(len), handler);
void gen(){
#include "%[1]s/packetdb.hpp"
}
int main(){ gen(); return 0; }
`

const tableHeader = `// Code generated from third_party/rathenaThailand/src/map/clif_packetdb.hpp at
// PACKETVER %d. DO NOT EDIT.

package protocol

// mapInboundLengths is the map server client-packet table: every opcode a
// client may send to :5121 and its declared wire length, with -1 for a
// variable-length packet that carries its own uint16 length at offset 2.
// Opcodes absent from this map do not exist at this PACKETVER and close the
// connection.
var mapInboundLengths = map[uint16]int{
`

var handlerToCanonical = map[string]string{
	"clif_parse_WantToConnection":    "CZ_ENTER",
	"clif_parse_WalkToXY":            "CZ_REQUEST_MOVE",
	"clif_parse_ChangeDir":           "CZ_CHANGE_DIRECTION",
	"clif_parse_ActionRequest":       "CZ_REQUEST_ACT",
	"clif_parse_TickSend":            "CZ_TICK_SEND",
	"clif_parse_LoadEndAck":          "CZ_NOTIFY_ACTORINIT",
	"clif_parse_blocking_playcancel": "CZ_BLOCKING_PLAY_CANCEL",
	"clif_parse_Restart":             "CZ_RESTART",
	"clif_parse_UseItem":             "CZ_USE_ITEM",
	"clif_parse_EquipItem":           "CZ_REQ_WEAR_EQUIP",
	"clif_parse_UnequipItem":         "CZ_REQ_TAKEOFF_EQUIP",
	"clif_parse_TakeItem":            "CZ_ITEM_PICKUP",
	"clif_parse_NpcClicked":          "CZ_CONTACTNPC",
	"clif_parse_NpcSelectMenu":       "CZ_CHOOSE_MENU",
	"clif_parse_NpcNextClicked":      "CZ_REQ_NEXT_SCRIPT",
	"clif_parse_NpcAmountInput":      "CZ_INPUT_EDITDLG",
	"clif_parse_NpcCloseClicked":     "CZ_CLOSE_DIALOG",
	"clif_parse_MoveToKafra":         "CZ_MOVE_ITEM_FROM_BODY_TO_STORE",
	"clif_parse_MoveFromKafra":       "CZ_MOVE_ITEM_FROM_STORE_TO_BODY",
	"clif_parse_CloseKafra":          "CZ_CLOSE_STORE",
}

func main() {
	packetver := flag.Int("packetver", protocol.PacketVersion, "rAthena PACKETVER (YYYYMMDD)")
	format := flag.String("format", "go", "output format: go or yaml")
	out := flag.String("out", "", "output file path (default internal/protocol/lengths_map.go for go)")
	src := flag.String("src", filepath.Join("third_party", "rathenaThailand", "src"), "path to rAthena src directory")
	flag.Parse()

	if err := run(*src, *packetver, *format, *out); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

func run(src string, packetver int, format, outPath string) error {
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("rAthena fork not found at %s: %w", src, err)
	}
	if format != "go" && format != "yaml" {
		return fmt.Errorf("unknown format %q: want go or yaml", format)
	}
	if outPath == "" && format == "go" {
		outPath = filepath.Join("internal", "protocol", "lengths_map.go")
	}

	raw, err := compileAndRunProbe(src, packetver)
	if err != nil {
		return err
	}

	rows, remaps := lastWins(raw)
	var content string
	if format == "go" {
		content = formatGo(packetver, rows)
	} else {
		content = formatYAML(packetver, rows, remaps)
	}

	if outPath == "" {
		_, err := os.Stdout.WriteString(content)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil { //nolint:gosec // operator output path
		return err
	}
	return os.WriteFile(outPath, []byte(content), 0o600) //nolint:gosec // operator output path
}

func compileAndRunProbe(src string, packetver int) (string, error) {
	packetdb, err := os.ReadFile(filepath.Join(src, "map", "clif_packetdb.hpp")) //nolint:gosec // operator-specified fork path
	if err != nil {
		return "", err
	}
	rewritten := strings.ReplaceAll(string(packetdb),
		"#define packet(cmd,length) packetdb_addpacket(cmd,length,nullptr,0)",
		`#define packet(cmd,length) PDB(cmd,length,"-")`)
	rewritten = strings.ReplaceAll(rewritten,
		"#define parseable_packet(cmd,length,func,...) packetdb_addpacket(cmd,length,func,__VA_ARGS__,0)",
		`#define parseable_packet(cmd,length,func,...) PDB(cmd,length,#func)`)

	tmp, err := os.MkdirTemp("", "goathena-gen-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	if err := os.WriteFile(filepath.Join(tmp, "packetdb.hpp"), []byte(rewritten), 0o600); err != nil { //nolint:gosec // private temp dir
		return "", err
	}
	handlers := handlerNames(string(packetdb))
	var stubs strings.Builder
	for _, h := range handlers {
		fmt.Fprintf(&stubs, "void %s(void);\n", h)
	}
	if err := os.WriteFile(filepath.Join(tmp, "stubs.hpp"), []byte(stubs.String()), 0o600); err != nil { //nolint:gosec // private temp dir
		return "", err
	}
	genPath := filepath.Join(tmp, "gen.cpp")
	if err := os.WriteFile(genPath, []byte(fmt.Sprintf(probeTemplate, tmp)), 0o600); err != nil { //nolint:gosec // private temp dir
		return "", err
	}

	args := []string{"-std=c++17", "-w", fmt.Sprintf("-DPACKETVER=%d", packetver)}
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

	if out, err := exec.Command("clang++", args...).CombinedOutput(); err != nil { //nolint:gosec // operator-specified fork path and numeric PACKETVER
		return "", fmt.Errorf("clang++: %w\n%s", err, out)
	}
	raw, err := exec.Command(binPath).Output() //nolint:gosec // binary just built by this command
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

type row struct{ opcode, length string }

// lastWins keeps the final registration per opcode (matching packetdb_addpacket)
// and per canonical handler name.
func lastWins(raw string) ([]row, map[string]string) {
	seen := make(map[string]string)
	remaps := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		seen[parts[0]] = parts[1]
		if len(parts) >= 3 {
			if canon, ok := handlerToCanonical[parts[2]]; ok {
				remaps[canon] = parts[0]
			}
		}
	}
	out := make([]row, 0, len(seen))
	for opcode, length := range seen {
		out = append(out, row{opcode, length})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].opcode < out[j].opcode })
	return out, remaps
}

func formatGo(packetver int, rows []row) string {
	var b strings.Builder
	fmt.Fprintf(&b, tableHeader, packetver)
	for _, r := range rows {
		fmt.Fprintf(&b, "\t%s: %s,\n", r.opcode, r.length)
	}
	b.WriteString("}\n")
	return b.String()
}

func formatYAML(packetver int, mapRows []row, remaps map[string]string) string {
	def := protocol.DefaultProfile()
	var b strings.Builder
	fmt.Fprintf(&b, "# Generated by go run ./internal/protocol/gen -packetver %d -format yaml\n", packetver)
	fmt.Fprintf(&b, "packet_version: %d\n", packetver)
	b.WriteString("inherit_default: false\n\n")

	b.WriteString("opcodes:\n")
	names := make([]string, 0, len(remaps))
	for k := range remaps {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&b, "  %s: %s\n", name, remaps[name])
	}

	b.WriteString("\ninbound:\n")
	writeLenSection(&b, "  login:", def.InboundTable(protocol.TableLogin))
	writeLenSection(&b, "  char:", def.InboundTable(protocol.TableChar))
	b.WriteString("  map:\n")
	for _, r := range mapRows {
		fmt.Fprintf(&b, "    %s: %s\n", r.opcode, r.length)
	}

	b.WriteString("\noutbound:\n")
	writeOutSection(&b, def)
	return b.String()
}

func writeLenSection(b *strings.Builder, header string, m map[uint16]int) {
	b.WriteString(header + "\n")
	keys := make([]uint16, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	for _, k := range keys {
		fmt.Fprintf(b, "    0x%04X: %d\n", k, m[k])
	}
}

func writeOutSection(b *strings.Builder, def *protocol.Profile) {
	// Emit every built-in outbound opcode length so the generated YAML is self-contained.
	outOps := []uint16{
		protocol.HeaderACAckHash, protocol.HeaderACAcceptLogin, protocol.HeaderACRefuseLogin,
		protocol.HeaderHCAcceptEnter, protocol.HeaderHCRefuseEnter, protocol.HeaderHCAcceptMakeChar,
		protocol.HeaderHCRefuseMakeChar, protocol.HeaderHCAcceptDelete, protocol.HeaderHCRefuseDelete,
		protocol.HeaderHCNotifyZoneSvr, protocol.HeaderHCDeleteChar3Reserved, protocol.HeaderHCDeleteChar3,
		protocol.HeaderHCDeleteChar3Cancel, protocol.HeaderHCAcceptEnter2, protocol.HeaderHCCharListNotify,
		protocol.HeaderHCBlockCharacter, protocol.HeaderHCAckCharInfoPerPage, protocol.HeaderHCAckIsValidName,
		protocol.HeaderHCAckChangeName, protocol.HeaderHCAckChangeSlot, protocol.HeaderHCNotifyAccessibleMap,
		protocol.HeaderZCAcceptEnter, protocol.HeaderZCRefuseEnter, protocol.HeaderZCNotifyMove,
		protocol.HeaderZCChangeDir, protocol.HeaderZCNotifyVanish, protocol.HeaderZCNpcAckMapMove,
		protocol.HeaderZCNpcAckServerMove, protocol.HeaderSCNotifyBan, protocol.HeaderZCLongLongParChange,
		protocol.HeaderZCNotifyTime, protocol.HeaderZCParChange, protocol.HeaderZCLongParChange,
		protocol.HeaderZCNotifyStandEntry, protocol.HeaderZCNotifyMoveEntry, protocol.HeaderZCNotifyAct,
		protocol.HeaderZCItemEntry, protocol.HeaderZCItemFallEntry, protocol.HeaderZCItemDisappear,
		protocol.HeaderZCCoupleStatus, protocol.HeaderZCItemPickupAck, protocol.HeaderZCUseItemAck,
		protocol.HeaderZCReqWearEquipAck, protocol.HeaderZCReqTakeoffEquipAck, protocol.HeaderZCStatus,
		protocol.HeaderZCNotifyEffect, protocol.HeaderZCSayDialog, protocol.HeaderZCWaitDialog,
		protocol.HeaderZCMenuList, protocol.HeaderZCCloseDialog, protocol.HeaderZCOpenEditDlg,
		protocol.HeaderZCInventoryStart, protocol.HeaderZCInventoryEnd, protocol.HeaderZCItemListNormal,
		protocol.HeaderZCItemListEquip, protocol.HeaderZCStoreItemCount, protocol.HeaderZCAddItemToStore,
		protocol.HeaderZCDeleteItemFromStore, protocol.HeaderZCCloseStore, protocol.HeaderZCDeleteItemFromBody,
	}
	sort.Slice(outOps, func(i, j int) bool { return outOps[i] < outOps[j] })
	for _, k := range outOps {
		if n, ok := def.OutLength(k); ok {
			fmt.Fprintf(b, "  0x%04X: %d\n", k, n)
		}
	}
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
