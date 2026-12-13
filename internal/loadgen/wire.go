package loadgen

// The framing helpers below are copied verbatim from cmd/e2e/main.go: the wire
// format is the fork's at PACKETVER 20250604 and the load generator must speak
// exactly what the proven manual client speaks, so the byte layouts are not
// re-derived here. Each helper cites the cmd/e2e line it came from.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// caLogin builds the 53-byte CA_LOGIN body (cmd/e2e/main.go:1492): the packet
// version 55 at offset 0, the 24-byte user field at 4, the 24-byte password at
// 28.
func caLogin(user, pass string) []byte {
	body := make([]byte, 53)
	binary.LittleEndian.PutUint32(body[0:], 55)
	copy(body[4:], user)
	copy(body[4+24:], pass)
	return body
}

// writeFrame writes a client packet (cmd/e2e/main.go:1502). rAthena's client
// packets have a fixed size and carry no length field, so the body follows the
// opcode directly.
func writeFrame(conn net.Conn, opcode uint16, body []byte) error {
	out := make([]byte, 2+len(body))
	binary.LittleEndian.PutUint16(out, opcode)
	copy(out[2:], body)
	_, err := conn.Write(out)
	return err
}

// readFrame reads a packet that carries its own length (cmd/e2e/main.go:1511):
// the login role's replies are framed opcode + uint16 length + body.
func readFrame(r *reader, conn net.Conn) (uint16, []byte, error) {
	head := make([]byte, 4)
	if err := r.readFull(conn, head); err != nil {
		return 0, nil, err
	}
	opcode := binary.LittleEndian.Uint16(head)
	length := int(binary.LittleEndian.Uint16(head[2:]))
	if length < 4 {
		return 0, nil, fmt.Errorf("length %d", length)
	}
	body := make([]byte, length-4)
	if err := r.readFull(conn, body); err != nil {
		return 0, nil, err
	}
	return opcode, body, nil
}

// readCharPacket reads one char-server packet, honouring the framing of each
// opcode (cmd/e2e/main.go:1530).
func readCharPacket(r *reader, conn net.Conn) (uint16, []byte, error) {
	head := make([]byte, 2)
	if err := r.readFull(conn, head); err != nil {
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
		if err := r.readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	}

	switch opcode {
	case 0x082D: // 29 bytes: opcode + packetLength + the layout
		rest := make([]byte, 27)
		if err := r.readFull(conn, rest); err != nil {
			return 0, nil, err
		}
		return opcode, rest[2:], nil
	case 0x006B, 0x020D: // variable length
		lenBuf := make([]byte, 2)
		if err := r.readFull(conn, lenBuf); err != nil {
			return 0, nil, err
		}
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		if err := r.readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	case 0x006F:
		return opcode, nil, nil
	default:
		return 0, nil, fmt.Errorf("unexpected opcode 0x%04X", opcode)
	}
}

// reader arms every read with a per-run deadline. Run builds one from
// Options.ReadTimeout and each session goroutine reads through it, so the
// timeout travels with the run instead of a package variable two concurrent
// Runs would race on. The fork's client owns its deadline per phase
// (cmd/e2e/main.go:1578).
type reader struct {
	timeout time.Duration
}

// readFull reads a fixed field and arms the next read with the reader's
// timeout (cmd/e2e/main.go:1584).
func (r *reader) readFull(conn net.Conn, buf []byte) error {
	if r.timeout > 0 {
		if err := conn.SetReadDeadline(time.Now().Add(r.timeout)); err != nil {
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

// cString reads a NUL-terminated field (cmd/e2e/main.go:1599).
func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return string(b[:i])
	}
	return string(b)
}

// readMapPacket reads one map-server packet, honouring the framing of each
// opcode (cmd/e2e/main.go:1608).
func readMapPacket(r *reader, conn net.Conn) (uint16, []byte, error) {
	head := make([]byte, 2)
	if err := r.readFull(conn, head); err != nil {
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
		if err := r.readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	}
	switch opcode {
	// M8: variable-length dialog and list packets, each with its own uint16
	// length at offset 2.
	case 0x00B4, 0x00B7, 0x0B08, 0x0B09, 0x0B0A:
		lenBuf := make([]byte, 2)
		if err := r.readFull(conn, lenBuf); err != nil {
			return 0, nil, err
		}
		body := make([]byte, int(binary.LittleEndian.Uint16(lenBuf))-4)
		if err := r.readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	case 0x09FF:
		lenBuf := make([]byte, 2)
		if err := r.readFull(conn, lenBuf); err != nil {
			return 0, nil, err
		}
		length := int(binary.LittleEndian.Uint16(lenBuf))
		body := make([]byte, length-4)
		if err := r.readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	default:
		return 0, nil, fmt.Errorf("unexpected map opcode 0x%04X", opcode)
	}
}
