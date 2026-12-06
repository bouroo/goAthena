// Command e2e drives the login→char spine against a running server: it
// creates an account, logs in over TCP, claims the session at the char server
// and reads the character list.
//
// It is a manual tool, not a test: it needs a server and a database.
//
//	go run ./cmd/e2e -addr 127.0.0.1:6900 -char 127.0.0.1:6121 -user e2e -pass secret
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
)

func main() {
	loginAddr := flag.String("addr", "127.0.0.1:6900", "login server address")
	charAddr := flag.String("char", "127.0.0.1:6121", "char server address")
	user := flag.String("user", "e2e", "account name")
	pass := flag.String("pass", "secret", "account password")
	flag.Parse()

	if err := run(*loginAddr, *charAddr, *user, *pass); err != nil {
		fmt.Fprintln(os.Stderr, "e2e:", err)
		os.Exit(1)
	}
}

//nolint:gocyclo // a linear script: each step is one protocol exchange
func run(loginAddr, charAddr, user, pass string) error {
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
			for i := range count {
				info := body[23+i*175:]
				fmt.Printf("  %s\n", cString(info[108:132]))
			}
			return nil
		case 0x006C:
			return fmt.Errorf("char server refused the session")
		default:
			fmt.Printf("packet 0x%04X (%d bytes)\n", opcode, len(body))
		}
	}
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
	switch opcode {
	case 0x082D:
		body := make([]byte, 27)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body[2:], nil
	case 0x006B, 0x020D:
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
	case 0x09A0:
		body := make([]byte, 4)
		if err := readFull(conn, body); err != nil {
			return 0, nil, err
		}
		return opcode, body, nil
	case 0x006C, 0x006E, 0x0070:
		body := make([]byte, 1)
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
