// Command e2e drives the login→char→map spine against a running server: it logs
// in over TCP, claims the session at the char server, reads the character list,
// selects the first character, enters the map and walks one cell.
//
// It is a manual tool, not a test: it needs a server and a database.
//
//	go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -map 127.0.0.1:5121 -user e2e -pass secret
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

func main() {
	loginAddr := flag.String("addr", "127.0.0.1:6900", "login server address")
	charAddr := flag.String("char", "127.0.0.1:6121", "char server address")
	mapAddr := flag.String("map", "127.0.0.1:5121", "map server address (empty skips the map leg)")
	mapAddr2 := flag.String("map2", "", "second map server address: where a ZC_NPCACK_SERVERMOVE redirect is followed (empty keeps the single-shard run)")
	user := flag.String("user", "e2e", "account name")
	charName := flag.String("name", "E2EHero", "character to create when the account has none")
	pass := flag.String("pass", "secret", "account password")
	flag.Parse()

	if err := run(*loginAddr, *charAddr, *mapAddr, *mapAddr2, *user, *pass, *charName); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
}

//nolint:gocyclo // a linear script: each step is one protocol exchange
func run(loginAddr, charAddr, mapAddr, mapAddr2, user, pass, charName string) error {
	login, err := net.Dial("tcp", loginAddr)
	if err != nil {
		return fmt.Errorf("dial login: %w", err)
	}
	defer func() { _ = login.Close() }()

	// Ask for the session salt.
	if err := writeFrame(login, 0x01DB, nil); err != nil {
		return fmt.Errorf("salt request: %w", err)
	}
	opcode, body, err := readFrame(login)
	if err != nil {
		return fmt.Errorf("salt reply: %w", err)
	}
	if opcode != 0x01DC {
		return fmt.Errorf("salt reply opcode = 0x%04X, want 0x01DC", opcode)
	}
	fmt.Printf("salt: %s\n", body)

	// Log in with the clear-text password.
	if err := writeFrame(login, 0x0064, caLogin(user, pass)); err != nil {
		return fmt.Errorf("login: %w", err)
	}
	opcode, body, err = readFrame(login)
	if err != nil {
		return fmt.Errorf("login reply: %w", err)
	}
	if opcode != 0x0AC4 {
		if opcode == 0x083E {
			return fmt.Errorf("login refused with code %d", binary.LittleEndian.Uint32(body))
		}
		return fmt.Errorf("login reply opcode = 0x%04X, want 0x0AC4", opcode)
	}
	loginID1 := binary.LittleEndian.Uint32(body[0:])
	aid := binary.LittleEndian.Uint32(body[4:])
	loginID2 := binary.LittleEndian.Uint32(body[8:])
	sex := body[42]
	fmt.Printf("accepted: account %d login ids %d/%d sex %d\n", aid, loginID1, loginID2, sex)

	// Continue at the char server.
	charConn, err := net.Dial("tcp", charAddr)
	if err != nil {
		return fmt.Errorf("dial char: %w", err)
	}
	defer func() { _ = charConn.Close() }()

	connect := make([]byte, 15)
	binary.LittleEndian.PutUint32(connect[0:], aid)
	binary.LittleEndian.PutUint32(connect[4:], loginID1)
	binary.LittleEndian.PutUint32(connect[8:], loginID2)
	connect[14] = sex
	if err := writeFrame(charConn, 0x0065, connect); err != nil {
		return fmt.Errorf("char connect: %w", err)
	}

	echo := make([]byte, 4)
	if err := readFull(charConn, echo); err != nil {
		return fmt.Errorf("char account echo: %w", err)
	}
	if got := binary.LittleEndian.Uint32(echo); got != aid {
		return fmt.Errorf("char echoed account %d, want %d", got, aid)
	}

	// The char server sends the slot layout, the list, the page count and the
	// blocked list; the map leg starts only once the whole burst is read.
	var list []struct {
		id   uint32
		slot uint8
		name string
	}
	for {
		opcode, body, err := readCharPacket(charConn)
		if err != nil {
			return fmt.Errorf("char packet: %w", err)
		}
		switch opcode {
		case 0x082D:
			fmt.Printf("slot layout: normal %d producible %d total %d\n", body[0], body[3], body[4])
		case 0x006B:
			count := (len(body) - 23) / 175
			fmt.Printf("character list: %d characters\n", count)
			var chars []struct {
				id   uint32
				slot uint8
				name string
			}
			for i := range count {
				info := body[23+i*175:]
				chars = append(chars, struct {
					id   uint32
					slot uint8
					name string
				}{binary.LittleEndian.Uint32(info), info[138], cString(info[108:132])})
				fmt.Printf("  %s (slot %d)\n", chars[i].name, chars[i].slot)
			}
			list = chars
		case 0x020D:
			// Last packet of the burst.
			if mapAddr == "" {
				return nil
			}
			var first struct {
				id   uint32
				slot uint8
				name string
			}
			if len(list) == 0 {
				created, err := createCharacter(charConn, charName)
				if err != nil {
					return err
				}
				first = created
			} else {
				first = list[0]
			}
			return enterMap(charConn, mapAddr, mapAddr2, aid, loginID1, sex, first.id, first.slot, first.name)
		case 0x006C:
			return fmt.Errorf("char server refused the session")
		default:
			fmt.Printf("packet 0x%04X (%d bytes)\n", opcode, len(body))
		}
	}
}

// createCharacter makes the first character on an empty account, the way the
// char role expects it: name, slot, hair colour, hair style, job and sex.
func createCharacter(conn net.Conn, name string) (struct {
	id   uint32
	slot uint8
	name string
}, error,
) {
	out := struct {
		id   uint32
		slot uint8
		name string
	}{}
	body := make([]byte, 34)
	copy(body[0:], name)
	body[24] = 0 // slot
	binary.LittleEndian.PutUint16(body[25:], 0)
	binary.LittleEndian.PutUint16(body[27:], 1)
	binary.LittleEndian.PutUint32(body[29:], 0) // novice
	body[33] = 1
	if err := writeFrame(conn, 0x0A39, body); err != nil {
		return out, fmt.Errorf("create character: %w", err)
	}
	opcode, resp, err := readCharPacket(conn)
	if err != nil {
		return out, fmt.Errorf("create reply: %w", err)
	}
	if opcode != 0x0B6F {
		if opcode == 0x006E {
			return out, fmt.Errorf("char server refused the creation with code %d", resp[0])
		}
		return out, fmt.Errorf("create reply opcode = 0x%04X, want 0x0B6F", opcode)
	}
	out.id = binary.LittleEndian.Uint32(resp)
	out.slot = resp[138]
	out.name = name
	fmt.Printf("created character: %s (slot %d, id %d)\n", out.name, out.slot, out.id)
	return out, nil
}

// enterMap selects the character on the open char connection, then enters the
// map it hands out and walks one cell east.
func enterMap(conn net.Conn, mapAddr, mapAddr2 string, aid, loginID1 uint32, sex uint8, charID uint32, slot uint8, name string) error {
	if err := writeFrame(conn, 0x0066, []byte{slot}); err != nil {
		return fmt.Errorf("char select: %w", err)
	}
	opcode, body, err := readCharPacket(conn)
	if err != nil {
		return fmt.Errorf("char select reply: %w", err)
	}
	if opcode != 0x0AC5 {
		return fmt.Errorf("char select reply opcode = 0x%04X, want 0x0AC5", opcode)
	}
	if got := binary.LittleEndian.Uint32(body); got != charID {
		return fmt.Errorf("char select CID = %d, want %d", got, charID)
	}
	fmt.Printf("map handoff: %s %d.%d.%d.%d:%d\n", cString(body[4:20]),
		body[20], body[21], body[22], body[23], binary.LittleEndian.Uint16(body[24:]))

	// The fork hands the client the map address; the flag keeps the test
	// pointing at the address it was given, so a NAT'd compose stack works.
	return enterWalk(mapAddr, mapAddr2, aid, charID, loginID1, sex, name)
}

// statusBurst is sendStatus's packet count: 1 ZC_STATUS, 8 ZC_COUPLESTATUS
// (STR..LUK, weight, max weight), 9 ZC_PAR_CHANGE, 1 ZC_LONGPAR_CHANGE (zeny)
// and 4 ZC_LONGLONGPAR_CHANGE (the two exp totals and the two next levels).
const statusBurst = 1 + 8 + 9 + 1 + 4

// player is the login the map leg re-uses. A shard handoff needs no new
// credential: the login session the login role minted authorises CZ_ENTER on
// every shard, which is what makes a redirect work without a ticket scheme.
type player struct {
	aid      uint32
	charID   uint32
	authCode uint32
	sex      uint8
	name     string
}

// initialStatus is the ZC_STATUS the enter burst carries, kept so the equip
// step can prove the attack value moved.
var initialStatus statusView

// statusView is the part of ZC_STATUS the e2e reads: the six stored stats and
// the derived block (src/map/packets.hpp:909-939).
type statusView struct {
	attack   int16
	refining int16
	itemDef  int16
	plusDef  int16
	hit      int16
	flee     int16
	crit     int16
	aspd     int16
}

// decodeStatus reads a ZC_STATUS body: point@0, six (value, need) pairs at 2,
// fourteen int16 from 14.
func decodeStatus(body []byte) statusView {
	derived := func(i int) int16 {
		return int16(binary.LittleEndian.Uint16(body[14+2*i:])) //nolint:gosec // signed by design
	}
	return statusView{
		attack: derived(0), refining: derived(1), itemDef: derived(4), plusDef: derived(5),
		hit: derived(8), flee: derived(9), crit: derived(11), aspd: derived(12),
	}
}

func (s statusView) String() string {
	return fmt.Sprintf("status: atk %d..%d def %d hit %d flee %d cri %d aspd %d",
		s.attack, s.attack+s.refining, s.itemDef+s.plusDef, s.hit, s.flee, s.crit, s.aspd)
}

// enterWalk enters the map, reads the accept reply, the status burst and the
// stand entry, then walks one cell east.
//
//nolint:gocyclo // a linear script: each step is one protocol exchange
func enterWalk(mapAddr, mapAddr2 string, aid, charID, authCode uint32, sex uint8, name string) error {
	p := player{aid: aid, charID: charID, authCode: authCode, sex: sex, name: name}
	conn, err := net.Dial("tcp", mapAddr)
	if err != nil {
		return fmt.Errorf("dial map: %w", err)
	}
	defer func() { _ = conn.Close() }()

	enter := make([]byte, 17)
	binary.LittleEndian.PutUint32(enter[0:], aid)
	binary.LittleEndian.PutUint32(enter[4:], charID)
	binary.LittleEndian.PutUint32(enter[8:], authCode)
	binary.LittleEndian.PutUint32(enter[12:], 1)
	enter[16] = sex
	if err := writeFrame(conn, 0x0888, enter); err != nil {
		return fmt.Errorf("map enter: %w", err)
	}

	opcode, body, err := readMapPacket(conn)
	if err != nil {
		return fmt.Errorf("map enter reply: %w", err)
	}
	if opcode != 0x02EB {
		if opcode == 0x006A {
			// The fork's hand-rolled refusal: 23 bytes, error byte at 2.
			return fmt.Errorf("map refused the entry with code %d", body[0])
		}
		return fmt.Errorf("map enter reply opcode = 0x%04X, want 0x02EB", opcode)
	}
	x := uint16(body[4])<<2 | uint16(body[5])>>6
	y := uint16(body[5]&0x3f)<<4 | uint16(body[6])>>4
	dir := body[6] & 0x0f
	fmt.Printf("map enter: %s at %d,%d dir %d\n", name, x, y, dir)

	// sendStatus's burst: 1 ZC_STATUS, 8 ZC_COUPLESTATUS, 9 ZC_PAR_CHANGE, 1
	// ZC_LONGPAR_CHANGE and 4 ZC_LONGLONGPAR_CHANGE.
	const burst = statusBurst
	for i := range burst {
		opcode, body, err = readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("map packet: %w", err)
		}
		switch opcode {
		case 0x00BD:
			initialStatus = decodeStatus(body)
			fmt.Printf("%s\n", initialStatus)
		case 0x0141, 0x00B0, 0x00B1, 0x0ACB:
		default:
			return fmt.Errorf("status burst: packet %d has unexpected opcode 0x%04X", i, opcode)
		}
	}
	fmt.Printf("status burst: %d packets\n", burst)

	// The character appears when the client says the map finished loading.
	if err := writeFrame(conn, 0x007D, nil); err != nil {
		return fmt.Errorf("map load end: %w", err)
	}
	// clif_parse_LoadEndAck sends the inventory list first
	// (clif_inventorylist), framed by ZC_INVENTORY_START and
	// ZC_INVENTORY_END.
	items, err := readItemList(conn)
	if err != nil {
		return fmt.Errorf("inventory list: %w", err)
	}
	fmt.Printf("inventory: %d rows\n", items)
	if opcode, body, err = readMapPacket(conn); err != nil {
		return fmt.Errorf("stand entry: %w", err)
	}
	if opcode != 0x09FF {
		return fmt.Errorf("after CZ_LOAD_END_ACK: opcode = 0x%04X, want 0x09FF", opcode)
	}
	fmt.Printf("stand entry: %s at %d,%d (%d bytes)\n", cString(body[80:104]),
		uint16(body[59])<<2|uint16(body[60])>>6,
		uint16(body[60]&0x3f)<<4|uint16(body[61])>>4, len(body))

	// Everything the shard sends after the stand entry is the area: the
	// entities already in view. M5's evidence is a mob among them, and M6
	// fights the first one.
	units := reportArea(conn)

	// The M6 evidence: kill a mob and print the damage, its HP, the exp
	// gained and the drop. A field map spreads its mobs over 400x400, so a
	// spawn-free view is normal there and the seek below walks until one is
	// in sight.
	mob, ok := nearestMob(units, x, y)
	if !ok {
		if mob, err = seekMob(conn, x, y); err != nil {
			return err
		}
	}
	if mob.id == 0 {
		fmt.Println("combat: no mob found within the search radius, skipping the attack step")
		if err := inventLeg(conn, 0); err != nil {
			return err
		}
		return finishNPC(conn, units, mapAddr2, p)
	}
	// A bare hand reaches one cell and v1 does not path toward a target
	// (a mob chases, a player rather walks). Stand beside it first.
	if _, mob, err = chase(conn, cell2{x: x, y: y}, mob); err != nil {
		return err
	}
	hp, err := attackLoop(conn, aid, mob)
	if err != nil {
		return err
	}
	if err := inventLeg(conn, hp); err != nil {
		return err
	}
	return finishNPC(conn, units, mapAddr2, p)
}

// finishNPC runs the dialog legs and follows a cross-shard redirect when the
// script warped to a map another shard serves.
func finishNPC(conn net.Conn, units []unit, mapAddr2 string, p player) error {
	red, err := npcLeg(conn, units)
	if err != nil || red == nil {
		return err
	}
	fmt.Printf("shard redirect: %s %d,%d at %d.%d.%d.%d:%d\n", red.mapName, red.x, red.y,
		red.ip[0], red.ip[1], red.ip[2], red.ip[3], red.port)
	if mapAddr2 == "" {
		fmt.Println("shard redirect: no -map2, not following it")
		return nil
	}
	return followRedirect(mapAddr2, red, p)
}

// followRedirect is M9's client half: read ZC_NPCACK_SERVERMOVE, connect to the
// address it names and enter there with the same login session. The connect and
// the accept are the evidence; the printed packet is not.
//
//nolint:gocyclo // a linear script: each step is one protocol exchange
func followRedirect(mapAddr2 string, red *redirect, p player) error {
	// The redirect's port is what the zone directory holds for the other
	// shard. Comparing it with -map2 proves the endpoint came from the
	// directory rather than a self-redirect onto this process.
	_, wantPort, err := net.SplitHostPort(mapAddr2)
	if err != nil {
		return fmt.Errorf("redirect: -map2 %q: %w", mapAddr2, err)
	}
	if got := fmt.Sprint(red.port); got != wantPort {
		return fmt.Errorf("redirect: the directory named port %s, -map2 is port %s: this is not the second shard", got, wantPort)
	}

	conn, err := net.Dial("tcp", mapAddr2)
	if err != nil {
		return fmt.Errorf("redirect: dial %s: %w", mapAddr2, err)
	}
	defer func() { _ = conn.Close() }()
	fmt.Printf("redirect: connected to %s\n", mapAddr2)

	enter := make([]byte, 17)
	binary.LittleEndian.PutUint32(enter[0:], p.aid)
	binary.LittleEndian.PutUint32(enter[4:], p.charID)
	binary.LittleEndian.PutUint32(enter[8:], p.authCode)
	binary.LittleEndian.PutUint32(enter[12:], 1)
	enter[16] = p.sex
	if err := writeFrame(conn, 0x0888, enter); err != nil { // CZ_ENTER
		return fmt.Errorf("redirect: enter: %w", err)
	}
	opcode, body, err := readMapPacket(conn)
	if err != nil {
		return fmt.Errorf("redirect: enter reply: %w", err)
	}
	if opcode != 0x02EB {
		if opcode == 0x006A {
			return fmt.Errorf("redirect: the second shard refused the entry with code %d", body[0])
		}
		return fmt.Errorf("redirect: enter reply opcode = 0x%04X, want ZC_ACCEPT_ENTER", opcode)
	}
	x := uint16(body[4])<<2 | uint16(body[5])>>6
	y := uint16(body[5]&0x3f)<<4 | uint16(body[6])>>4
	if x != red.x || y != red.y {
		return fmt.Errorf("redirect: the second shard placed %s at %d,%d, the redirect named %d,%d",
			p.name, x, y, red.x, red.y)
	}
	fmt.Printf("redirect: second CZ_ENTER accepted, %s at %d,%d\n", p.name, x, y)
	for range statusBurst {
		if _, _, err := readMapPacket(conn); err != nil {
			return fmt.Errorf("redirect: status burst: %w", err)
		}
	}
	if err := writeFrame(conn, 0x007D, nil); err != nil { // CZ_LOAD_END_ACK
		return fmt.Errorf("redirect: load end: %w", err)
	}
	if _, err := readItemList(conn); err != nil {
		return fmt.Errorf("redirect: inventory list: %w", err)
	}
	opcode, body, err = readMapPacket(conn)
	if err != nil {
		return fmt.Errorf("redirect: stand entry: %w", err)
	}
	if opcode != 0x09FF {
		return fmt.Errorf("redirect: after CZ_LOAD_END_ACK: opcode = 0x%04X, want the stand entry", opcode)
	}
	fmt.Printf("redirect: stand entry on the second shard at %d,%d\n",
		uint16(body[59])<<2|uint16(body[60])>>6, uint16(body[60]&0x3f)<<4|uint16(body[61])>>4)
	return nil
}

// inventLeg is M7's evidence path. The kit is char.start_items, whose rows the
// char role writes on creation with the configured equip mask already set, so
// the character enters wearing the start Knife (conf/char_athena.conf:125's
// `1201,1,2` auto-equips it, and src/char/char.cpp:1518 inserts the row as-is).
// The leg therefore takes the weapon off first, which is the only way to see
// the bare-hand value on a fresh character, then equips it again and compares
// the two status windows.
//
// Slot order is config order: the Knife is server slot 0 (client index 2) and
// the Red Potion stack the demo stack adds is slot 2 (client index 4).
//
//nolint:gocyclo // a linear script: unequip, equip, read two status windows
func inventLeg(conn net.Conn, hp int32) error {
	// CZ_REQ_TAKEOFF_EQUIP is 4 bytes: opcode, index u16.
	takeoff := make([]byte, 2)
	binary.LittleEndian.PutUint16(takeoff, 2) // client index of the Knife
	if err := writeFrame(conn, 0x00AB, takeoff); err != nil {
		return fmt.Errorf("unequip: %w", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	var bare statusView
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("unequip reply: %w (no start kit? see char.start_items)", err)
		}
		switch opcode {
		case 0x099A:
			flag := body[6]
			fmt.Printf("unequip: Knife index %d flag %d (0 = ok, clif.cpp:4343 inverts it)\n",
				binary.LittleEndian.Uint16(body), flag)
			if flag != 0 {
				return fmt.Errorf("unequip refused with flag %d", flag)
			}
		case 0x00BD:
			bare = decodeStatus(body)
			fmt.Printf("%s\n", bare)
			goto equipKnife
		}
	}
equipKnife:
	// CZ_REQ_WEAR_EQUIP_V5: opcode, index u16, position u32.
	wear := make([]byte, 6)
	binary.LittleEndian.PutUint16(wear, 2)     // client index of the Knife
	binary.LittleEndian.PutUint32(wear[2:], 2) // EQP_HAND_R
	if err := writeFrame(conn, 0x0998, wear); err != nil {
		return fmt.Errorf("equip: %w", err)
	}
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("equip reply: %w", err)
		}
		switch opcode {
		case 0x0999:
			result := body[8]
			loc := binary.LittleEndian.Uint32(body[2:])
			fmt.Printf("equip: Knife index %d location 0x%X result %d (0 = ok)\n",
				binary.LittleEndian.Uint16(body), loc, result)
			if result != 0 {
				return fmt.Errorf("equip refused with result %d", result)
			}
		case 0x00BD:
			view := decodeStatus(body)
			fmt.Printf("%s\n", view)
			if view.attack <= bare.attack {
				return fmt.Errorf("equip did not raise atk: %d bare, %d armed", bare.attack, view.attack)
			}
			fmt.Printf("inventory: atk %d -> %d with the Knife\n", bare.attack, view.attack)
			if hp <= 0 {
				fmt.Println("heal: no damage taken this run, skipping the potion")
				return nil
			}
			return usePotion(conn, hp)
		}
	}
}

// usePotion is CZ_USE_ITEM at the potion's client slot, then the heal's status
// updates: ZC_USE_ITEM_ACK, the new SP_HP, and the weight.
func usePotion(conn net.Conn, hp int32) error {
	use := make([]byte, 6)
	binary.LittleEndian.PutUint16(use, 4) // client index of the seeded Red Potion
	if err := writeFrame(conn, 0x0439, use); err != nil {
		return fmt.Errorf("use item: %w", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("use item reply: %w", err)
		}
		switch opcode {
		case 0x01C8:
			fmt.Printf("heal: use item %d amount %d result %d\n",
				binary.LittleEndian.Uint32(body[2:]),
				binary.LittleEndian.Uint16(body[10:]), body[12])
		case 0x00B0:
			variable := binary.LittleEndian.Uint16(body)
			value := int32(binary.LittleEndian.Uint32(body[2:])) //nolint:gosec // signed by design
			switch variable {
			case 5:
				fmt.Printf("heal: HP %d -> %d (%+d)\n", hp, value, value-hp)
				return nil
			case 7, 24, 25:
				fmt.Printf("heal: status %d = %d\n", variable, value)
			}
		}
	}
}

// nearestMob picks the closest mob an area burst announced, so the walk is as
// short as the view allows.
func nearestMob(units []unit, x, y uint16) (unit, bool) {
	best := unit{}
	bestD := int(^uint(0) >> 1)
	for _, u := range units {
		if !fightable(u) {
			continue
		}
		d := maxAxis(int(u.x)-int(x), int(u.y)-int(y))
		if d < bestD {
			best, bestD = u, d
		}
	}
	return best, bestD != int(^uint(0)>>1)
}

// fightable reports whether a mob is one a level-1 Novice can kill: a Poring
// has 50 HP against the start Knife's 19 a swing, so it dies in three, while a
// Pupa's 427 HP outlasts the character's 40. The demo therefore fights the
// weakest mob the field spawns.
func fightable(u unit) bool {
	return u.kind == "mob" && u.name == "Poring"
}

// cell2 is one map position.
type cell2 struct{ x, y uint16 }

// unit is one actor an area burst announced.
type unit struct {
	id   uint32
	x, y uint16
	kind string
	name string
}

// reportArea drains the area burst that follows the stand entry and prints what
// is in view. A map with no spawns sends nothing, so a read timeout is the
// expected end of the burst, not an error. It returns the units it saw so the
// fight step has a target.
func reportArea(conn net.Conn) (units []unit) {
	seen := 0
	defer func() { fmt.Printf("area: %d units in view\n", seen) }()
	for {
		if err := conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
			return units
		}
		head := make([]byte, 2)
		if _, err := io.ReadFull(conn, head); err != nil {
			return units
		}
		opcode := binary.LittleEndian.Uint16(head)
		switch opcode {
		case 0x09FF:
			lenBuf := make([]byte, 2)
			if _, err := io.ReadFull(conn, lenBuf); err != nil {
				return units
			}
			body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
			if _, err := io.ReadFull(conn, body); err != nil {
				return units
			}
			kind := "player"
			switch body[0] {
			case 5:
				kind = "mob"
			case 6:
				kind = "npc"
			}
			seen++
			u := unit{
				id:   binary.LittleEndian.Uint32(body[1:]),
				kind: kind, name: cString(body[80:104]),
				x: uint16(body[59])<<2 | uint16(body[60])>>6,
				y: uint16(body[60]&0x3f)<<4 | uint16(body[61])>>4,
			}
			units = append(units, u)
			fmt.Printf("area: %s %s (#%d) at %d,%d\n", kind, u.name, u.id, u.x, u.y)
		case 0x009D:
			body := make([]byte, 17)
			if _, err := io.ReadFull(conn, body); err != nil {
				return units
			}
			seen++
			fmt.Printf("area: floor item %d x%d at %d,%d\n",
				binary.LittleEndian.Uint32(body[4:]), binary.LittleEndian.Uint16(body[13:]),
				binary.LittleEndian.Uint16(body[9:]), binary.LittleEndian.Uint16(body[11:]))
		default:
			fmt.Printf("area: packet 0x%04X\n", opcode)
			return units
		}
	}
}

// seekMob sweeps the map until a mob enters view: a time-bounded spiral of
// sample cells around the entry point, each approached in legs the shard
// accepts.
//
// A field map spreads its mobs over 400x400, so a spawn-free view is normal
// there. With the fork's 140 mobs on prt_fild08 a 29x29 view holds one about
// half the time, so a handful of samples almost always finds one. Legs are
// capped at maxLeg (well inside the shard's 32-cell plan limit) and the whole
// sweep at seekBudget, so a mobless map costs seconds, not minutes.
//
//nolint:gocyclo // a nested sweep; the branches are the ring geometry
func seekMob(conn net.Conn, x, y uint16) (unit, error) {
	const (
		step    = 14
		west    = 6
		east    = 394
		north   = 6
		south   = 394
		maxLeg  = 16
		maxRing = 8
	)
	deadline := time.Now().Add(seekBudget)
	start := cell2{x: x, y: y}
	pos := start
	ring := func(dx, dy int) cell2 {
		tx := min(max(int(start.x)+dx*step, west), east)
		ty := min(max(int(start.y)+dy*step, north), south)
		return cell2{x: uint16(tx), y: uint16(ty)} //nolint:gosec // clamped above
	}
	for r := 1; r <= maxRing && time.Now().Before(deadline); r++ {
		var targets []cell2
		for d := -r; d <= r; d++ {
			targets = append(targets, ring(d, -r), ring(d, r))
			if d > -r && d < r {
				targets = append(targets, ring(-r, d), ring(r, d))
			}
		}
		for _, target := range targets {
			if !time.Now().Before(deadline) {
				break
			}
			// At most two legs per sample: one to get within reach of it,
			// one to finish.
			for leg := 0; leg < 2; leg++ {
				tx, ty := approach(pos, target, maxLeg)
				if tx == pos.x && ty == pos.y {
					break
				}
				dest, mob, err := walkAndWatch(conn, tx, ty)
				if err != nil {
					return unit{}, err
				}
				if mob.id != 0 {
					return mob, nil
				}
				if dest.x == 0 || (dest.x == pos.x && dest.y == pos.y) {
					break
				}
				pos = dest
				if pos.x == target.x && pos.y == target.y {
					break
				}
			}
		}
	}
	return unit{}, nil
}

// seekBudget bounds the mob hunt, so a map with nothing to fight falls through
// to the item leg in seconds.
const seekBudget = 90 * time.Second

// approach is the cell one leg from pos toward target: the target when it is
// within maxLeg cells, else maxLeg cells along the same line.
func approach(pos, target cell2, maxLeg int) (uint16, uint16) {
	dx, dy := int(target.x)-int(pos.x), int(target.y)-int(pos.y)
	span := maxAxis(dx, dy)
	if span <= maxLeg {
		return target.x, target.y
	}
	return uint16(int(pos.x) + dx*maxLeg/span), //nolint:gosec // within the map
		uint16(int(pos.y) + dy*maxLeg/span) //nolint:gosec // same
}

// chase walks toward a mob until one of the four cells beside it is in reach.
// A bare hand reaches one cell and v1 does not path toward a target, so the
// walk is the caller's job.
func chase(conn net.Conn, pos cell2, mob unit) (cell2, unit, error) {
	for range 12 {
		dx, dy := int(mob.x)-int(pos.x), int(mob.y)-int(pos.y)
		if absInt(dx) <= 1 && absInt(dy) <= 1 && absInt(dx)+absInt(dy) > 0 {
			return pos, mob, nil
		}
		// Aim for the cell one step back along the dominant axis, so the
		// character stops beside the mob instead of on it.
		tx, ty := int(mob.x), int(mob.y)
		if absInt(dx) >= absInt(dy) && dx != 0 {
			tx -= signInt(dx)
		} else if dy != 0 {
			ty -= signInt(dy)
		}
		if tx < 5 || ty < 5 {
			return pos, mob, nil
		}
		dest, seen, err := walkAndWatch(conn, uint16(tx), uint16(ty)) //nolint:gosec // map cells
		if err != nil {
			return pos, mob, err
		}
		if dest.x != 0 {
			pos = dest
		}
		if seen.id != 0 {
			mob = seen
		}
		if dest.x == 0 {
			return pos, mob, nil
		}
	}
	return pos, mob, nil
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func signInt(v int) int {
	if v < 0 {
		return -1
	}
	return 1
}

// walkAndWatch walks one leg and returns the first mob that entered view on the
// way, plus the cell the walk actually ends on.
//
// The shard's plan can stop short of the requested cell (a blocked line ends the
// path), so the destination comes from ZC_NOTIFY_PLAYERMOVE, not from the
// request. After that the leg is read out with a short silence window: the walk
// announces its destination once, the area packets follow, and 600 ms of quiet
// means the leg is done. A refused cell answers nothing and costs one window.
func walkAndWatch(conn net.Conn, x, y uint16) (cell2, unit, error) {
	walk := make([]byte, 3)
	protocol.PackPosDir(walk, x, y, 0)
	if err := writeFrame(conn, 0x0881, walk); err != nil {
		return cell2{}, unit{}, fmt.Errorf("seek walk: %w", err)
	}
	prev := readTimeout
	// A refused request answers nothing, so the silence window is the whole
	// cost of a blocked leg: 300 ms keeps a long sweep affordable.
	readTimeout = 300 * time.Millisecond
	defer func() { readTimeout = prev }()
	defer func() { _ = conn.SetReadDeadline(time.Now().Add(prev)) }()

	var (
		dest cell2
		mob  unit
	)
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return dest, mob, nil
		}
		switch opcode {
		case 0x0087:
			if len(body) < 9 {
				continue
			}
			fx := uint16(body[4])<<2 | uint16(body[5])>>6
			fy := uint16(body[5]&0x3f)<<4 | uint16(body[6])>>4
			tx := uint16(body[6]&0x0f)<<6 | uint16(body[7])>>2
			ty := uint16(body[7]&0x03)<<8 | uint16(body[8])
			fmt.Printf("walk: %d,%d -> %d,%d\n", fx, fy, tx, ty)
			dest = cell2{x: tx, y: ty}
			// The walk plays out over the cells; widen the window so a
			// long leg is not cut short by its own pacing.
			cells := maxAxis(int(tx)-int(fx), int(ty)-int(fy))
			readTimeout = time.Duration(cells*160+700) * time.Millisecond
		case 0x09FF:
			if len(body) >= 104 && mob.id == 0 {
				if u := mobFrom(body); fightable(u) {
					fmt.Printf("area: mob %s (#%d) at %d,%d\n", u.name, u.id, u.x, u.y)
					mob = u
					if dest.x != 0 {
						return dest, mob, nil
					}
				}
			}
		}
	}
}

// playerMaxHP is a level-1 Novice's HP, the value job_stats.yml gives Novice
// (db/pre-re/job_stats.yml, the BaseHP row) and the character row starts with.
const playerMaxHP int32 = 40

// mobFrom decodes a mob's stand entry.
func mobFrom(body []byte) unit {
	return unit{
		id:   binary.LittleEndian.Uint32(body[1:]),
		kind: "mob", name: cString(body[80:104]),
		x: uint16(body[59])<<2 | uint16(body[60])>>6,
		y: uint16(body[60]&0x3f)<<4 | uint16(body[61])>>4,
	}
}

// maxAxis is the square distance the shard uses.
func maxAxis(dx, dy int) int {
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	if dx > dy {
		return dx
	}
	return dy
}

// attackLoop is the M6 evidence path: swing until the mob dies, printing every
// damage packet, the experience the server granted and the items it dropped. It
// also returns the player's HP at the first swing that hurt it, which is the
// potion leg's "below max HP" precondition.
//
// A v1 character enters with the start kit equipped: the Knife makes it 19 a
// swing against a Poring's 50 HP, so the fight is three hits. The Poring answers
// at its own 672ms cadence for 6..9, which is the damage the potion then heals.
//
//nolint:gocyclo // one case per packet the fight produces
func attackLoop(conn net.Conn, aid uint32, mob unit) (int32, error) {
	fmt.Printf("combat: target %s (#%d) at %d,%d\n", mob.name, mob.id, mob.x, mob.y)
	defer func() { _ = conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)) }()

	dead := false
	deaths := 0
	var totalDamage int32
	// hurt is the first HP the server reported below full while the character
	// was alive: the potion leg heals from there. A death clears it, since the
	// respawn restores full HP.
	var hurt int32
	hpNow := int32(0)
	for swing := 1; swing <= 60 && !dead; swing++ {
		// Attack() drops a request that arrives before atkReady (amotion 647
		// for the start Knife) without answering, so pace the loop past that
		// gate: the drain below spends 900ms and this padding covers the rest
		// of the round trip.
		if swing > 1 {
			time.Sleep(120 * time.Millisecond)
		}
		// CZ_REQUEST_ACT is 7 bytes on the wire: opcode, targetID u32,
		// action u8. The body after the opcode is 5 bytes.
		req := make([]byte, 5)
		binary.LittleEndian.PutUint32(req, mob.id)
		req[4] = 0 // DMG_NORMAL
		if err := writeFrame(conn, 0x088E, req); err != nil {
			return 0, fmt.Errorf("attack request: %w", err)
		}
		// Drain this swing's packets with one absolute deadline. It must not
		// be re-armed per packet: the mob's retaliation chain never goes
		// quiet, so a refreshing window would never expire. 900ms covers the
		// Poring's 672ms answer plus the round trip.
		if err := conn.SetReadDeadline(time.Now().Add(900 * time.Millisecond)); err != nil {
			return 0, err
		}
		prevTimeout := readTimeout
		readTimeout = 0
		playerDead := false
		for {
			opcode, body, err := readMapPacket(conn)
			if err != nil {
				break
			}
			switch opcode {
			case 0x08C8: // ZC_NOTIFY_ACT
				dst := binary.LittleEndian.Uint32(body[4:])
				damage := int32(binary.LittleEndian.Uint32(body[20:])) //nolint:gosec // signed damage
				kind := "hit"
				switch body[27] {
				case 10:
					kind = "critical"
				case 0:
					if damage == 0 {
						kind = "miss"
					}
				}
				who := "mob->you"
				if dst == mob.id {
					who = "you->mob"
					totalDamage += damage
				}
				fmt.Printf("combat: %s %s %d (sum %d)\n", who, kind, damage, totalDamage)
			case 0x0080: // ZC_NOTIFY_VANISH
				switch binary.LittleEndian.Uint32(body) {
				case mob.id:
					dead = true
					fmt.Printf("combat: %s died at swing %d (%d damage dealt)\n",
						mob.name, swing, totalDamage)
				case aid:
					playerDead = true
				}
			case 0x0ACB: // experience
				varID := binary.LittleEndian.Uint16(body)
				amount := int64(binary.LittleEndian.Uint64(body[2:])) //nolint:gosec // signed by design
				switch varID {
				case 1:
					fmt.Printf("combat: base exp total %d\n", amount)
				case 2:
					fmt.Printf("combat: job exp total %d\n", amount)
				}
			case 0x0ADD: // a drop hitting the floor
				fmt.Printf("combat: drop item %d x%d at %d,%d\n",
					binary.LittleEndian.Uint32(body[4:]),
					binary.LittleEndian.Uint16(body[17:]),
					binary.LittleEndian.Uint16(body[9:]),
					binary.LittleEndian.Uint16(body[11:]))
			case 0x00B0: // your own HP
				if binary.LittleEndian.Uint16(body) == 5 {
					hpNow = int32(binary.LittleEndian.Uint32(body[2:])) //nolint:gosec // signed by design
					fmt.Printf("combat: your HP %d\n", hpNow)
					if hpNow > 0 && hpNow < playerMaxHP {
						hurt = hpNow
					}
				}
			}
			if dead {
				break
			}
		}
		readTimeout = prevTimeout
		if dead {
			break
		}
		if playerDead {
			deaths++
			fmt.Printf("combat: you died (death %d); sending CZ_RESTART\n", deaths)
			if err := restart(conn); err != nil {
				return 0, err
			}
			hurt = 0
		}
	}
	if !dead {
		return 0, fmt.Errorf("combat: %s survived 60 swings in %d lives", mob.name, deaths+1)
	}
	fmt.Printf("combat: killed %s in %d lives\n", mob.name, deaths+1)
	// Let the drop and the experience land.
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		return 0, err
	}
	prevTimeout := readTimeout
	readTimeout = 0
	defer func() { readTimeout = prevTimeout }()
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return hurt, nil
		}
		switch opcode {
		case 0x0ADD:
			fmt.Printf("combat: drop item %d x%d\n",
				binary.LittleEndian.Uint32(body[4:]), binary.LittleEndian.Uint16(body[17:]))
		case 0x0ACB:
			if binary.LittleEndian.Uint16(body) == 1 {
				fmt.Printf("combat: base exp total %d\n",
					int64(binary.LittleEndian.Uint64(body[2:]))) //nolint:gosec // signed by design
			}
		case 0x00B0:
			if binary.LittleEndian.Uint16(body) == 5 {
				hpNow = int32(binary.LittleEndian.Uint32(body[2:])) //nolint:gosec // signed by design
				if hpNow > 0 && hpNow < playerMaxHP {
					hurt = hpNow
				}
			}
		}
	}
}

// restart answers the death screen: CZ_RESTART type 0, which the map role answers
// with ZC_NPCACK_MAPMOVE and a fresh stand entry.
func restart(conn net.Conn) error {
	if err := writeFrame(conn, 0x00B2, []byte{0}); err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	seenMove := false
	for !seenMove {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("restart reply: %w", err)
		}
		switch opcode {
		case 0x0091: // ZC_NPCACK_MAPMOVE
			seenMove = true
			fmt.Printf("combat: respawn on %s at %d,%d\n",
				cString(body[0:16]), binary.LittleEndian.Uint16(body[16:]),
				binary.LittleEndian.Uint16(body[18:]))
		case 0x09FF:
			fmt.Printf("combat: stand entry %s\n", cString(body[80:104]))
		}
	}
	return nil
}

// npcLeg is M8's evidence path: open the kafra window and move the Red Potion
// in and back out, then click the guide, read its dialog, pick a menu entry and
// take its warp.
//
// The NPCs come from scripts/npc_demo.txt at prt_fild08 197,200 (Kafra) and
// 203,200 (Guide) — three cells either side of the compose stack's start cell
// (200,200) — so the area burst that follows the stand entry already holds
// them. The kafra leg runs first because the guide's warp leaves the map.
func npcLeg(conn net.Conn, units []unit) (*redirect, error) {
	guide, kafra := findNPCs(units)
	if guide.id == 0 && kafra.id == 0 {
		// The character's stored position can be anywhere on the field
		// (every leg here moves it, and the row is saved on disconnect),
		// so walk back to the cell scripts/npc_demo.txt places its NPCs
		// beside: prt_fild08 200,200, the compose stack's start.
		fmt.Println("npc: no demo NPC in view, walking to the demo anchor 200,200")
		units = append(units, walkToCell(conn, 200, 200)...)
		guide, kafra = findNPCs(units)
	}
	if kafra.id == 0 {
		fmt.Println("npc: no Kafra in view, skipping the storage leg (see scripts/npc_demo.txt)")
	} else {
		fmt.Printf("npc: kafra %s (#%d) at %d,%d\n", kafra.name, kafra.id, kafra.x, kafra.y)
		if err := approachNPC(conn, kafra); err != nil {
			return nil, err
		}
		if err := storageLeg(conn, kafra.id); err != nil {
			return nil, err
		}
	}
	if guide.id == 0 {
		fmt.Println("npc: no Guide in view, skipping the dialog leg")
		return nil, nil
	}
	fmt.Printf("npc: guide %s (#%d) at %d,%d\n", guide.name, guide.id, guide.x, guide.y)
	if err := approachNPC(conn, guide); err != nil {
		return nil, err
	}
	if err := contactNPC(conn, guide.id); err != nil {
		return nil, err
	}
	// The guide's script: mes, next, mes, select, mes, warp, close.
	if err := readDialog(conn, "ask"); err != nil {
		return nil, err
	}
	if err := writeFrame(conn, 0x00B9, u32Body(guide.id)); err != nil { // CZ_NEXT_DIALOG
		return nil, fmt.Errorf("npc: next: %w", err)
	}
	if err := readDialog(conn, "menu"); err != nil {
		return nil, err
	}
	// Entry 1 is "Prontera", which the script's warp then sends.
	if err := writeFrame(conn, 0x00B8, choiceBody(guide.id, 1)); err != nil { // CZ_SELECT_MENU
		return nil, fmt.Errorf("npc: select: %w", err)
	}
	return readWarp(conn)
}

// approachNPC walks to the cell beside an NPC, which npc_checknear requires:
// the click is refused outside the AREA_SIZE+1 square (src/map/npc.cpp:2143).
func approachNPC(conn net.Conn, npc unit) error {
	tx, ty := npc.x, npc.y
	if npc.y > 1 {
		ty = npc.y - 1
	}
	walkToCell(conn, tx, ty)
	return nil
}

// findNPCs picks the demo guide and kafra out of an area burst.
func findNPCs(units []unit) (guide, kafra unit) {
	for _, u := range units {
		switch {
		case u.kind == "npc" && strings.HasPrefix(u.name, "Guide"):
			guide = u
		case u.kind == "npc" && strings.HasPrefix(u.name, "Kafra"):
			kafra = u
		}
	}
	return guide, kafra
}

// walkToCell walks one leg toward a cell and returns the entities that came
// into view on the way. The destination is capped at one plan's length, which
// is the shard's MAX_WALKPATH.
func walkToCell(conn net.Conn, x, y uint16) (units []unit) {
	walk := make([]byte, 3)
	protocol.PackPosDir(walk, x, y, 0)
	if err := writeFrame(conn, 0x0881, walk); err != nil {
		return nil
	}
	prev := readTimeout
	readTimeout = 250 * time.Millisecond
	defer func() {
		readTimeout = prev
		_ = conn.SetReadDeadline(time.Now().Add(prev))
	}()
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return units
		}
		switch opcode {
		case 0x0087: // the walk started; give it time to play out
			readTimeout = 4 * time.Second
		case 0x09FF:
			kind := "player"
			switch body[0] {
			case 5:
				kind = "mob"
			case 6:
				kind = "npc"
			}
			u := unit{
				id:   binary.LittleEndian.Uint32(body[1:]),
				kind: kind, name: cString(body[80:104]),
				x: uint16(body[59])<<2 | uint16(body[60])>>6,
				y: uint16(body[60]&0x3f)<<4 | uint16(body[61])>>4,
			}
			units = append(units, u)
			fmt.Printf("area: %s %s (#%d) at %d,%d\n", u.kind, u.name, u.id, u.x, u.y)
		}
	}
}

// redirect is what ZC_NPCACK_SERVERMOVE carries: the map and cell to enter on
// another map server, and its address.
type redirect struct {
	mapName string
	x, y    uint16
	ip      [4]byte
	port    uint16
}

// readWarp waits for the script's warp packet, prints it, then drains the stand
// entry and the close button the rest of the block produces. A same-shard warp
// answers ZC_NPCACK_MAPMOVE and a cross-shard one ZC_NPCACK_SERVERMOVE; the
// latter is returned so the caller can follow it.
func readWarp(conn net.Conn) (*redirect, error) {
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return nil, err
	}
	warped := false
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			if warped {
				return nil, nil
			}
			return nil, fmt.Errorf("npc: no warp packet: %w", err)
		}
		switch opcode {
		case 0x0091: // ZC_NPCACK_MAPMOVE
			fmt.Printf("npc: warp %s %d,%d\n", cString(body[:16]),
				binary.LittleEndian.Uint16(body[16:]), binary.LittleEndian.Uint16(body[18:]))
			warped = true
		case 0x0AC7: // ZC_NPCACK_SERVERMOVE
			red := &redirect{
				mapName: cString(body[:16]),
				x:       binary.LittleEndian.Uint16(body[16:]),
				y:       binary.LittleEndian.Uint16(body[18:]),
				ip:      [4]byte{body[20], body[21], body[22], body[23]},
				port:    binary.LittleEndian.Uint16(body[24:]),
			}
			fmt.Printf("npc: shard move %s %d,%d\n", red.mapName, red.x, red.y)
			// The client leaves this map server now; the rest of the block
			// is not sent to it.
			return red, nil
		case 0x00B4:
			fmt.Printf("dialog: %s\n", cString(body[4:]))
		case 0x00B6:
			fmt.Println("dialog: [close]")
			return nil, nil
		case 0x09FF, 0x09FD, 0x0080, 0x009D, 0x00A1, 0x0ADD:
			// The warp's own area traffic.
		}
	}
}

// storageLeg walks one kafra dialog: mes, next, menu, storage, then the move
// in, the move out and the close. Each ack is printed as it arrives.
//
//nolint:gocyclo // one leg per wire exchange, in order
func storageLeg(conn net.Conn, npcID uint32) error {
	if err := contactNPC(conn, npcID); err != nil {
		return err
	}
	if err := readDialog(conn, "ask"); err != nil {
		return err
	}
	if err := writeFrame(conn, 0x00B9, u32Body(npcID)); err != nil {
		return fmt.Errorf("kafra: next: %w", err)
	}
	if err := readDialog(conn, "menu"); err != nil {
		return err
	}
	if err := writeFrame(conn, 0x00B8, choiceBody(npcID, 1)); err != nil { // "Use storage"
		return fmt.Errorf("kafra: select: %w", err)
	}
	// The window burst: start, the rows, end, count.
	if err := readStorageWindow(conn); err != nil {
		return err
	}

	// Move one Red Potion in: client index 4 is the stack's slot (the start
	// kit's third row). One unit rather than the stack, so the leg does not
	// depend on how many the potion test already healed with.
	if err := storageMove(conn, 0x08AC, 4, 1); err != nil {
		return err
	}
	if err := readStorageAcks(conn, "in"); err != nil {
		return err
	}
	// Take it back out: storage client index 1.
	if err := storageMove(conn, 0x0874, 1, 1); err != nil {
		return err
	}
	if err := readStorageAcks(conn, "out"); err != nil {
		return err
	}
	// One more potion stays in storage, so the run leaves a row the operator
	// can read back out of the `storage` table: the acks above prove the
	// packets, this proves the write.
	if err := storageMove(conn, 0x08AC, 4, 1); err != nil {
		return err
	}
	if err := readStorageAcks(conn, "keep"); err != nil {
		return err
	}
	if err := writeFrame(conn, 0x0193, nil); err != nil { // CZ_CLOSE_STORE
		return fmt.Errorf("kafra: close: %w", err)
	}
	opcode, _, err := readMapPacket(conn)
	if err != nil {
		return fmt.Errorf("kafra: close reply: %w", err)
	}
	if opcode != 0x00F8 {
		return fmt.Errorf("kafra: after CZ_CLOSE_STORE: opcode 0x%04X, want ZC_CLOSE_STORE", opcode)
	}
	fmt.Println("kafra: window closed (one potion left in the `storage` table)")
	return nil
}

// contactNPC clicks an NPC by its object id.
func contactNPC(conn net.Conn, npcID uint32) error {
	if err := writeFrame(conn, 0x0090, contactBody(npcID)); err != nil {
		return fmt.Errorf("npc: contact: %w", err)
	}
	return nil
}

// readDialog reads a script's output until it blocks. stage is "ask" for the
// mes/next run and "menu" for a select: a fixed window means the gate is the
// packet's own length, so a short silence ends the read either way.
func readDialog(conn net.Conn, stage string) error {
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	lines, waiting := 0, false
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			if lines == 0 {
				return fmt.Errorf("npc: no dialog packet after the click (want stage %q): %w", stage, err)
			}
			return nil
		}
		switch opcode {
		case 0x00B4: // ZC_SAY_DIALOG
			fmt.Printf("dialog: %s\n", cString(body[4:]))
			lines++
		case 0x00B5: // ZC_WAIT_DIALOG
			fmt.Println("dialog: [next]")
			waiting = true
			if stage == "ask" {
				return nil
			}
		case 0x00B7: // ZC_MENU_LIST
			fmt.Printf("dialog: [menu] %s\n", cString(body[4:]))
			return nil
		case 0x00B6: // ZC_CLOSE_DIALOG
			fmt.Println("dialog: [close]")
			return nil
		case 0x09FF, 0x09FD, 0x0080:
			// The warp's own entries; the e2e only prints the dialog.
		default:
			if waiting {
				return nil
			}
		}
	}
}

// readItemList drains the inventory burst clif_parse_LoadEndAck sends and
// reports how many rows it carried.
func readItemList(conn net.Conn) (int, error) {
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return 0, err
	}
	rows := 0
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return rows, err
		}
		switch opcode {
		case 0x0B08: // ZC_INVENTORY_START
		case 0x0B09: // stackable rows, 34 bytes each
			rows += (len(body) - 1) / 34
		case 0x0B39: // equippable rows, 68 bytes each
			rows += (len(body) - 1) / 68
		case 0x0B0B: // ZC_INVENTORY_END
			return rows, nil
		default:
			return rows, fmt.Errorf("inventory list: unexpected opcode 0x%04X", opcode)
		}
	}
}

// readStorageWindow drains the open burst and prints the row count.
func readStorageWindow(conn net.Conn) error {
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	rows := 0
	for {
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("kafra: no window burst: %w", err)
		}
		switch opcode {
		case 0x0B08: // start: invType@0, the name after it
			fmt.Printf("kafra: window %q\n", cString(body[1:]))
		case 0x0B09: // stackable rows, 34 bytes each
			rows += (len(body) - 1) / 34
		case 0x0B39: // equippable rows, 68 bytes each
			rows += (len(body) - 1) / 68
		case 0x0B0B: // end
			fmt.Printf("kafra: %d rows\n", rows)
		case 0x00F2: // count
			fmt.Printf("kafra: slots %d/%d\n",
				binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint16(body[2:]))
			return nil
		default:
			return fmt.Errorf("kafra: window burst: unexpected opcode 0x%04X", opcode)
		}
	}
}

// storageMove sends one kafra move: CZ_MOVE_ITEM_FROM_BODY_TO_STORE (0x08AC)
// for `in`, CZ_MOVE_ITEM_FROM_STORE_TO_BODY (0x0874) for `out`.
func storageMove(conn net.Conn, opcode uint16, index uint16, amount uint32) error {
	body := make([]byte, 6)
	binary.LittleEndian.PutUint16(body, index)
	binary.LittleEndian.PutUint32(body[2:], amount)
	if err := writeFrame(conn, opcode, body); err != nil {
		return fmt.Errorf("kafra: move: %w", err)
	}
	return nil
}

// readStorageAcks prints the answers to one move and returns after the count
// line, which is the last packet of both directions.
func readStorageAcks(conn net.Conn, dir string) error {
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	for {
		// The count line may come before or after the weight update (the
		// fork's storage_additem runs before pc_delitem, and the reverse leg
		// runs the other way round), so the end of a move is a short silence
		// that clearTimeout collapses into readTimeout.
		if err := conn.SetReadDeadline(time.Now().Add(400 * time.Millisecond)); err != nil {
			return err
		}
		opcode, body, err := readMapPacket(conn)
		if err != nil {
			return nil
		}
		switch opcode {
		case 0x0B44: // ZC_ADD_ITEM_TO_STORE
			fmt.Printf("kafra %s: add item %d x%d at slot %d\n", dir,
				binary.LittleEndian.Uint32(body[6:]), binary.LittleEndian.Uint32(body[2:]),
				binary.LittleEndian.Uint16(body))
		case 0x07FA: // ZC_DELETE_ITEM_FROM_BODY
			fmt.Printf("kafra %s: inventory slot %d lost %d (reason %d)\n", dir,
				binary.LittleEndian.Uint16(body[2:]), int16(binary.LittleEndian.Uint16(body[4:])), //nolint:gosec // signed by design
				int16(binary.LittleEndian.Uint16(body))) //nolint:gosec // same
		case 0x0B41: // ZC_ITEM_PICKUP_ACK: the inventory row the item came back as
			fmt.Printf("kafra %s: ack item %d x%d result %d\n", dir,
				binary.LittleEndian.Uint32(body[4:]), binary.LittleEndian.Uint16(body[2:]), body[31])
		case 0x00F6: // ZC_DELETE_ITEM_FROM_STORE
			fmt.Printf("kafra %s: storage slot %d lost %d\n", dir,
				binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint32(body[2:]))
		case 0x00F2: // count
			fmt.Printf("kafra %s: slots %d/%d\n", dir,
				binary.LittleEndian.Uint16(body), binary.LittleEndian.Uint16(body[2:]))
		case 0x00B0: // the weight update
			fmt.Printf("kafra %s: weight %d\n", dir, binary.LittleEndian.Uint32(body[2:]))
		default:
			return fmt.Errorf("kafra %s: unexpected opcode 0x%04X", dir, opcode)
		}
	}
}

// u32Body is a little-endian uint32: CZ_NEXT_DIALOG and CZ_CLOSE_DIALOG carry
// the NPC id and nothing else.
func u32Body(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

// choiceBody is CZ_SELECT_MENU's body: the NPC id and the 1-based choice.
func choiceBody(v uint32, choice uint8) []byte {
	b := make([]byte, 5)
	binary.LittleEndian.PutUint32(b, v)
	b[4] = choice
	return b
}

// contactBody is CZ_CONTACTNPC's body: the clicked object id and a type byte
// the fork ignores.
func contactBody(v uint32) []byte {
	return choiceBody(v, 0)
}

func caLogin(user, pass string) []byte {
	body := make([]byte, 53)
	binary.LittleEndian.PutUint32(body[0:], 55)
	copy(body[4:], user)
	copy(body[4+24:], pass)
	return body
}

// writeFrame writes a client packet. rAthena's client packets have a fixed
// size and carry no length field, so the body follows the opcode directly.
func writeFrame(conn net.Conn, opcode uint16, body []byte) error {
	out := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(out, opcode)
	copy(out[2:], body)
	_, err := conn.Write(out)
	return err
}

// readFrame reads a packet that carries its own length.
func readFrame(conn net.Conn) (uint16, []byte, error) {
	head := make([]byte, 4)
	if err := readFull(conn, head); err != nil {
		return 0, nil, err
	}
	opcode := binary.LittleEndian.Uint16(head)
	length := int(binary.LittleEndian.Uint16(head[2:]))
	if length < 4 {
		return 0, nil, fmt.Errorf("length %d", length)
	}
	body := make([]byte, length-4)
	if err := readFull(conn, body); err != nil {
		return 0, nil, err
	}
	return opcode, body, nil
}

// readCharPacket reads one char-server packet, honouring the framing of each
// opcode.
func readCharPacket(conn net.Conn) (uint16, []byte, error) {
	head := make([]byte, 2)
	if err := readFull(conn, head); err != nil {
		return 0, nil, err
	}
	opcode := binary.LittleEndian.Uint16(head)

	// Fixed-size replies, keyed by opcode body length. HC_ACCEPT_ENTER2's
	// body starts with its packetLength, which is stripped below.
	fixed := map[uint16]int{
		0x0AC5: 154, 0x0B6F: 175, 0x09A0: 4,
		0x006C: 1, 0x006E: 1, 0x0070: 1,
	}
	if n, ok := fixed[opcode]; ok {
		body := make([]byte, n)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	}

	switch opcode {
	case 0x082D: // 29 bytes: opcode + packetLength + the layout
		rest := make([]byte, 27)
		if err := readFull(conn, rest); err != nil {
			return 0, nil, err
		}
		return opcode, rest[2:], nil
	case 0x006B, 0x020D: // variable length
		lenBuf := make([]byte, 2)
		if err := readFull(conn, lenBuf); err != nil {
			return 0, nil, err
		}
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	case 0x006F:
		return opcode, nil, nil
	default:
		return 0, nil, fmt.Errorf("unexpected opcode 0x%04X", opcode)
	}
}

// readTimeout is how long one read waits before it gives up. It is a variable
// because the map steps need two different waits: a fixed one for a protocol
// exchange, and a short one to notice that a burst has ended.
var readTimeout = 5 * time.Second

// readFull reads a fixed field and arms the next read with readTimeout. A
// non-positive readTimeout means the caller owns the deadline: a drain loop
// that re-armed per packet would never end while the peer keeps sending, and a
// mob's retaliation chain is exactly that.
func readFull(conn net.Conn, buf []byte) error {
	if readTimeout > 0 {
		if err := conn.SetReadDeadline(time.Now().Add(readTimeout)); err != nil {
			return err
		}
	}
	if _, err := io.ReadFull(conn, buf); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("connection closed")
		}
		return err
	}
	return nil
}

func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

// readMapPacket reads one map-server packet, honouring the framing of each
// opcode.
func readMapPacket(conn net.Conn) (uint16, []byte, error) {
	head := make([]byte, 2)
	if err := readFull(conn, head); err != nil {
		return 0, nil, err
	}
	opcode := binary.LittleEndian.Uint16(head)
	// Fixed-size map packets, keyed by opcode; the variable-length stand
	// entry carries its own length.
	fixed := map[uint16]int{
		0x02EB: 11, 0x0087: 10, 0x00B0: 6, 0x00B1: 6, 0x0ACB: 10, 0x007F: 6,
		0x009C: 7, 0x08C8: 32, 0x006A: 21, 0x0141: 12,
		// ZC_NOTIFY_VANISH (7 bytes), ZC_ITEM_FALL_ENTRY (24) and
		// ZC_NPCACK_MAPMOVE (22): a unit leaving view, a drop, a respawn.
		// ZC_NPCACK_SERVERMOVE is 156 bytes: 154 of body.
		0x0080: 5, 0x0ADD: 22, 0x0091: 20, 0x0AC7: 154,
		// ZC_NOTIFY_MOVEENTRY11: another player walking through the area.
		0x09FD: 112,
		// ZC_ITEM_ENTRY and ZC_ITEM_DISAPPEAR, so a third client's drop does
		// not abort this one.
		0x009D: 17, 0x00A1: 4,
		// M7: ZC_STATUS, ZC_USE_ITEM_ACK2, ZC_REQ_WEAR_EQUIP_ACK and
		// ZC_REQ_TAKEOFF_EQUIP_ACK.
		0x00BD: 42, 0x01C8: 13, 0x0999: 9, 0x099A: 7,
		// M8: the dialog's fixed packets (ZC_WAIT_DIALOG, ZC_CLOSE_DIALOG,
		// ZC_OPEN_EDITDLG), the kafra window's end/count/close/delete frames
		// and ZC_ADD_ITEM_TO_STORE (58) and ZC_DELETE_ITEM_FROM_BODY (8).
		0x00B5: 4, 0x00B6: 4, 0x0142: 4, 0x0B0B: 2, 0x00F2: 4,
		0x00F8: 0, 0x00F6: 6, 0x0B44: 56, 0x07FA: 6, 0x0B41: 68,
	}
	if n, ok := fixed[opcode]; ok {
		body := make([]byte, n)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	}
	switch opcode {
	// M8: variable-length dialog and list packets, each with its own uint16
	// length at offset 2.
	case 0x00B4, 0x00B7, 0x0B08, 0x0B09, 0x0B39:
		lenBuf := make([]byte, 2)
		if err := readFull(conn, lenBuf); err != nil {
			return 0, nil, err
		}
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	case 0x09FF:
		lenBuf := make([]byte, 2)
		if err := readFull(conn, lenBuf); err != nil {
			return 0, nil, err
		}
		length := int(binary.LittleEndian.Uint16(lenBuf))
		body := make([]byte, length-4)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	default:
		return 0, nil, fmt.Errorf("unexpected map opcode 0x%04X", opcode)
	}
}
