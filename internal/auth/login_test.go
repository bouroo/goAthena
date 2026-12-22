package auth

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/persistence"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
)

// startLogin starts the login role on a random port and returns its address.
func startLogin(t *testing.T, login *LoginServer) string {
	t.Helper()
	srv := &gonet.Server{
		Addr:        "127.0.0.1:0",
		Name:        "login",
		Table:       protocol.TableLogin,
		Handler:     login,
		Log:         slog.New(slog.DiscardHandler),
		IdleTimeout: 5 * time.Second,
	}
	if err := srv.Bind(); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		srv.Close()
		<-done
	})
	return srv.BoundAddr()
}

func dialLogin(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// readFramed reads a packet that carries its own length: the opcode, the
// length and the body.
func readFramed(t *testing.T, conn net.Conn) (uint16, []byte) {
	t.Helper()
	head := make([]byte, 4)
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, head); err != nil {
		t.Fatalf("read header: %v", err)
	}
	opcode := binary.LittleEndian.Uint16(head)
	length := binary.LittleEndian.Uint16(head[2:])
	if length < 4 {
		t.Fatalf("length = %d, want at least 4", length)
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(conn, body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return opcode, body
}

// readFixed reads a packet of a known size: the opcode and the body.
func readFixed(t *testing.T, conn net.Conn, size int) (uint16, []byte) {
	t.Helper()
	buf := make([]byte, size)
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read %d bytes: %v", size, err)
	}
	return binary.LittleEndian.Uint16(buf), buf[2:]
}

// caLogin builds the 55-byte CA_LOGIN packet.
func caLogin(user, pass string) []byte {
	out := make([]byte, 2+53)
	binary.LittleEndian.PutUint16(out, protocol.HeaderCALogin)
	binary.LittleEndian.PutUint32(out[2:], 55)
	copy(out[6:], user)
	copy(out[6+protocol.NameLength:], pass)
	return out
}

//nolint:gocyclo // one assertion per field; splitting hides the layout
func TestLoginAcceptsAndMintsSession(t *testing.T) {
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": {AccountID: 2000001, UserID: "hero", UserPass: "secret", Sex: "M"}}}
	store := session.NewMemory()
	login := &LoginServer{
		Auth:        Authenticator{Accounts: accs},
		Sessions:    store,
		SessionTTL:  time.Minute,
		CharServers: []protocol.CharServer{{IP: [4]byte{10, 0, 0, 5}, Port: 6121, Name: "char"}},
		Log:         slog.New(slog.DiscardHandler),
	}
	addr := startLogin(t, login)
	conn := dialLogin(t, addr)

	// Ask for a salt, then log in with the clear-text password.
	reqHash := make([]byte, 2)
	binary.LittleEndian.PutUint16(reqHash, protocol.HeaderCAReqHash)
	if _, err := conn.Write(reqHash); err != nil {
		t.Fatal(err)
	}
	opcode, body := readFramed(t, conn)
	if opcode != protocol.HeaderACAckHash {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACAckHash)
	}
	if len(body) != 20 {
		t.Fatalf("salt = %d bytes, want 20", len(body))
	}

	if _, err := conn.Write(caLogin("hero", "secret")); err != nil {
		t.Fatal(err)
	}
	opcode, body = readFramed(t, conn)
	if opcode != protocol.HeaderACAcceptLogin {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACAcceptLogin)
	}
	if want := 60 + 160; len(body) != want {
		t.Fatalf("body = %d bytes, want %d", len(body), want)
	}
	if got := binary.LittleEndian.Uint32(body[4:]); got != 2000001 {
		t.Fatalf("AID = %d, want 2000001", got)
	}
	if body[42] != 1 {
		t.Fatalf("sex = %d, want 1 (SEX_MALE)", body[42])
	}
	// The advertised char server: ip, port, name.
	if body[60] != 10 || body[61] != 0 || body[62] != 0 || body[63] != 5 {
		t.Fatalf("char server ip = %v", body[60:64])
	}
	if got := binary.LittleEndian.Uint16(body[64:]); got != 6121 {
		t.Fatalf("char server port = %d, want 6121", got)
	}
	if got := cString(body[66:86]); got != "char" {
		t.Fatalf("char server name = %q", got)
	}

	// The session the char server will claim carries the same login ids.
	record, ok, err := store.Get(context.Background(), 2000001)
	if err != nil || !ok {
		t.Fatalf("session: %v, found %v", err, ok)
	}
	if record.LoginID1 != binary.LittleEndian.Uint32(body[0:]) ||
		record.LoginID2 != binary.LittleEndian.Uint32(body[8:]) {
		t.Fatalf("session ids %d/%d do not match the packet %d/%d",
			record.LoginID1, record.LoginID2,
			binary.LittleEndian.Uint32(body[0:]), binary.LittleEndian.Uint32(body[8:]))
	}
	if record.Sex != 1 {
		t.Fatalf("session sex = %d, want 1", record.Sex)
	}
	if touched := accs.touchCount(); len(touched) != 1 || touched[0] != 2000001 {
		t.Fatalf("TouchLogin calls = %v", touched)
	}
}

func TestLoginRefusesWrongPassword(t *testing.T) {
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": {AccountID: 2000001, UserID: "hero", UserPass: "secret", Sex: "M"}}}
	login := &LoginServer{
		Auth:     Authenticator{Accounts: accs},
		Sessions: session.NewMemory(),
		Log:      slog.New(slog.DiscardHandler),
	}
	conn := dialLogin(t, startLogin(t, login))

	if _, err := conn.Write(caLogin("hero", "nope")); err != nil {
		t.Fatal(err)
	}
	opcode, body := readFixed(t, conn, 26)
	if opcode != protocol.HeaderACRefuseLogin {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACRefuseLogin)
	}
	if got := binary.LittleEndian.Uint32(body); got != RefuseWrongPassword {
		t.Fatalf("error = %d, want %d", got, RefuseWrongPassword)
	}
}

func TestLoginRefusesUnknownAccount(t *testing.T) {
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{}}
	login := &LoginServer{
		Auth:     Authenticator{Accounts: accs},
		Sessions: session.NewMemory(),
		Log:      slog.New(slog.DiscardHandler),
	}
	conn := dialLogin(t, startLogin(t, login))

	if _, err := conn.Write(caLogin("ghost", "whatever")); err != nil {
		t.Fatal(err)
	}
	opcode, body := readFixed(t, conn, 26)
	if opcode != protocol.HeaderACRefuseLogin {
		t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACRefuseLogin)
	}
	if got := binary.LittleEndian.Uint32(body); got != RefuseUnregisteredID {
		t.Fatalf("error = %d, want %d", got, RefuseUnregisteredID)
	}
}

// cString reads a NUL-terminated field, the way the client reads a name.
func cString(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// caLoginPCBang builds the 84-byte CA_LOGIN_PCBANG packet: CA_LOGIN plus
// ip[16] and mac[13] (packets.hpp:390-399).
func caLoginPCBang(user, pass string) []byte {
	out := make([]byte, 2+82)
	binary.LittleEndian.PutUint16(out, protocol.HeaderCALoginPCBang)
	binary.LittleEndian.PutUint32(out[2:], 84)
	copy(out[6:], user)
	copy(out[6+protocol.NameLength:], pass)
	copy(out[55:], "10.1.2.3")
	copy(out[71:], "aa:bb:cc:dd:ee")
	return out
}

// caLoginChannel builds the 85-byte CA_LOGIN_CHANNEL packet: CA_LOGIN_PCBANG
// plus is_gravity (packets.hpp:454-463).
func caLoginChannel(user, pass string) []byte {
	out := make([]byte, 2+83)
	binary.LittleEndian.PutUint16(out, protocol.HeaderCALoginChannel)
	binary.LittleEndian.PutUint32(out[2:], 85)
	copy(out[6:], user)
	copy(out[6+protocol.NameLength:], pass)
	copy(out[55:], "10.1.2.3")
	copy(out[71:], "aa:bb:cc:dd:ee")
	out[84] = 1
	return out
}

// TestLoginAcceptsPCBangAndChannel is the clear-text sibling proof: both
// opcodes run the same logclif_parse_reqauth_raw path and mint a session for
// the same account.
func TestLoginAcceptsPCBangAndChannel(t *testing.T) {
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": {AccountID: 2000001, UserID: "hero", UserPass: "secret", Sex: "M"}}}
	store := session.NewMemory()
	login := &LoginServer{
		Auth:       Authenticator{Accounts: accs},
		Sessions:   store,
		SessionTTL: time.Minute,
		Log:        slog.New(slog.DiscardHandler),
	}
	addr := startLogin(t, login)

	for _, c := range []struct {
		name string
		pkt  []byte
	}{
		{"CA_LOGIN_PCBANG", caLoginPCBang("hero", "secret")},
		{"CA_LOGIN_CHANNEL", caLoginChannel("hero", "secret")},
	} {
		t.Run(c.name, func(t *testing.T) {
			conn := dialLogin(t, addr)
			if _, err := conn.Write(c.pkt); err != nil {
				t.Fatal(err)
			}
			opcode, body := readFramed(t, conn)
			if opcode != protocol.HeaderACAcceptLogin {
				t.Fatalf("opcode = 0x%04X, want 0x%04X", opcode, protocol.HeaderACAcceptLogin)
			}
			if got := binary.LittleEndian.Uint32(body[4:]); got != 2000001 {
				t.Fatalf("AID = %d, want 2000001", got)
			}
			// A wrong password on the same packet is still refused as wrong.
			conn2 := dialLogin(t, addr)
			bad := append([]byte(nil), c.pkt...)
			copy(bad[6+protocol.NameLength:], "wrong")
			for i := 6 + protocol.NameLength + 5; i < 6+2*protocol.NameLength; i++ {
				bad[i] = 0
			}
			if _, err := conn2.Write(bad); err != nil {
				t.Fatal(err)
			}
			opcode, body = readFixed(t, conn2, 26)
			// AC_REFUSE_LOGIN: opcode, uint32 error@2, 20-byte time.
			if opcode != protocol.HeaderACRefuseLogin || binary.LittleEndian.Uint32(body) != 1 {
				t.Fatalf("wrong password: opcode 0x%04X code %d, want refusal 1", opcode, binary.LittleEndian.Uint32(body))
			}
		})
	}
}
