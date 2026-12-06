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
	"time"

	"github.com/bouroo/goAthena/internal/protocol"
)

func main() {
	loginAddr := flag.String("addr", "127.0.0.1:6900", "login server address")
	charAddr := flag.String("char", "127.0.0.1:6121", "char server address")
	mapAddr := flag.String("map", "127.0.0.1:5121", "map server address (empty skips the map leg)")
	user := flag.String("user", "e2e", "account name")
	charName := flag.String("name", "E2EHero", "character to create when the account has none")
	pass := flag.String("pass", "secret", "account password")
	flag.Parse()

	if err := run(*loginAddr, *charAddr, *mapAddr, *user, *pass, *charName); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
}

//nolint:gocyclo // a linear script: each step is one protocol exchange
func run(loginAddr, charAddr, mapAddr, user, pass, charName string) error {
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
			return enterMap(charConn, mapAddr, aid, loginID1, sex, first.id, first.slot, first.name)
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
func enterMap(conn net.Conn, mapAddr string, aid, loginID1 uint32, sex uint8, charID uint32, slot uint8, name string) error {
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
	return enterWalk(mapAddr, aid, charID, loginID1, sex, name)
}

// enterWalk enters the map, reads the accept reply, the status burst and the
// stand entry, then walks one cell east.
func enterWalk(mapAddr string, aid, charID, authCode uint32, sex uint8, name string) error {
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

	// sendStatus's burst: 8 ZC_COUPLESTATUS, 9 ZC_PAR_CHANGE, 1
	// ZC_LONGPAR_CHANGE and 2 ZC_LONGLONGPAR_CHANGE.
	const burst = 8 + 9 + 1 + 2
	for range burst {
		opcode, body, err = readMapPacket(conn) //nolint:staticcheck // the last body is read, not used
		if err != nil {
			return fmt.Errorf("map packet: %w", err)
		}
		if opcode != 0x0141 && opcode != 0x00B0 && opcode != 0x00B1 && opcode != 0x0ACB {
			return fmt.Errorf("status burst: unexpected opcode 0x%04X", opcode)
		}
		_ = body
	}
	fmt.Printf("status burst: %d packets\n", burst)

	// The character appears when the client says the map finished loading.
	if err := writeFrame(conn, 0x007D, nil); err != nil {
		return fmt.Errorf("map load end: %w", err)
	}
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
	// entities already in view. M5's evidence is a mob among them.
	reportArea(conn)

	// One cell east, packed the way the client packs RBUFPOS.
	return walkOne(conn, x, y)
}

// reportArea drains the area burst that follows the stand entry and prints what
// is in view. A map with no spawns sends nothing, so a read timeout is the
// expected end of the burst, not an error.
func reportArea(conn net.Conn) {
	// A 400x400 field holds its mobs spread over the whole map, so an empty
	// view is the normal answer there and not a failure; say so instead of
	// printing nothing.
	seen := 0
	defer func() { fmt.Printf("area: %d units in view\n", seen) }()
	for {
		if err := conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
			return
		}
		head := make([]byte, 2)
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		opcode := binary.LittleEndian.Uint16(head)
		switch opcode {
		case 0x09FF:
			lenBuf := make([]byte, 2)
			if _, err := io.ReadFull(conn, lenBuf); err != nil {
				return
			}
			body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
			kind := "player"
			if body[0] == 5 {
				kind = "mob"
			}
			seen++
			fmt.Printf("area: %s %s at %d,%d\n", kind, cString(body[80:104]),
				uint16(body[59])<<2|uint16(body[60])>>6,
				uint16(body[60]&0x3f)<<4|uint16(body[61])>>4)
		case 0x009D:
			body := make([]byte, 17)
			if _, err := io.ReadFull(conn, body); err != nil {
				return
			}
			seen++
			fmt.Printf("area: floor item %d x%d at %d,%d\n",
				binary.LittleEndian.Uint32(body[4:]), binary.LittleEndian.Uint16(body[13:]),
				binary.LittleEndian.Uint16(body[9:]), binary.LittleEndian.Uint16(body[11:]))
		default:
			fmt.Printf("area: packet 0x%04X\n", opcode)
			return
		}
	}
}

// walkOne requests the cell east of x,y and prints the move notification.
func walkOne(conn net.Conn, x, y uint16) error {
	walk := make([]byte, 3)
	protocol.PackPosDir(walk, x+1, y, 0)
	if err := writeFrame(conn, 0x0881, walk); err != nil {
		return fmt.Errorf("map walk: %w", err)
	}
	// Skip the area burst: with a second client connected the shard also sends
	// that client's unit entries and moves before the walk reply.
	var (
		opcode uint16
		body   []byte
		err    error
	)
	for {
		opcode, body, err = readMapPacket(conn)
		if err != nil {
			return fmt.Errorf("map walk reply: %w", err)
		}
		if opcode == 0x0087 {
			break
		}
		if len(body) < 9 {
			return fmt.Errorf("map walk reply: opcode 0x%04X while waiting for 0x0087", opcode)
		}
	}
	fx := uint16(body[4])<<2 | uint16(body[5])>>6
	fy := uint16(body[5]&0x3f)<<4 | uint16(body[6])>>4
	tx := uint16(body[6]&0x0f)<<6 | uint16(body[7])>>2
	ty := uint16(body[7]&0x03)<<8 | uint16(body[8])
	fmt.Printf("walk: %d,%d -> %d,%d\n", fx, fy, tx, ty)
	return nil
}

// caLogin builds the 53-byte CA_LOGIN body.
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

func readFull(conn net.Conn, buf []byte) error {
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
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
		// ZC_NOTIFY_MOVEENTRY11: another player walking through the area.
		0x09FD: 112,
		// ZC_ITEM_ENTRY and ZC_ITEM_DISAPPEAR, so a third client's drop does
		// not abort this one.
		0x009D: 17, 0x00A1: 4,
	}
	if n, ok := fixed[opcode]; ok {
		body := make([]byte, n)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	}
	switch opcode {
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
