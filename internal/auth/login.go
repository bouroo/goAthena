package auth

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"time"

	gonet "github.com/bouroo/goAthena/internal/net"
	"github.com/bouroo/goAthena/internal/platform/telemetry"
	"github.com/bouroo/goAthena/internal/protocol"
	"github.com/bouroo/goAthena/internal/session"
)

// dbTracer scopes the login role's database child spans.
var dbTracer = telemetry.Tracer("goathena.auth")

// saltLength is the md5key length rAthena's login server hands out
// (sizeof(login_session_data::md5key)).
const saltLength = 20

// IPBans reports whether an address is banned.
type IPBans interface {
	Banned(ctx context.Context, ip string) (bool, error)
}

// LoginServer serves the login role: it authenticates a client and hands it
// the addresses of the char servers it may pick a character on.
//
// rAthena keeps the authenticated session in its own memory and the char
// server asks it over an inter-server socket. Here the session is minted into
// the shared session store, so no role needs to know where the others run.
type LoginServer struct {
	// Auth verifies the credentials. It carries the account repository.
	Auth Authenticator
	// Sessions holds the minted sessions the char role claims.
	Sessions session.Store
	// CharServers are advertised to clients in AC_ACCEPT_LOGIN.
	CharServers []protocol.CharServer
	// SessionTTL bounds how long a minted session stays claimable. The
	// default is five minutes, rAthena's AUTH_TIMEOUT.
	SessionTTL time.Duration
	// IPBans reports banned addresses. A nil value disables the check.
	IPBans IPBans
	// Rand returns the login ids handed to the client. A nil value uses
	// crypto/rand.
	Rand func() uint32
	// Log receives the server's own events.
	Log *slog.Logger
}

// loginState is the per-connection state of the login role.
type loginState struct {
	// salt is the session salt handed to the client in AC_ACK_HASH.
	salt string
	// ipChecked records that the address ban list was consulted once.
	ipChecked bool
}

// Handle serves one decoded client frame. ctx carries the frame's span, so the
// role's database child spans link to goathena.frame.
func (s *LoginServer) Handle(ctx context.Context, sess *gonet.Session, f protocol.Frame) error {
	st, ok := sess.State.(*loginState)
	if !ok {
		st = &loginState{}
		sess.State = st
	}

	switch f.Opcode {
	case protocol.HeaderCAReqHash:
		return s.handleReqHash(sess, st)
	case protocol.HeaderCALogin, protocol.HeaderCALoginPCBang, protocol.HeaderCALoginChannel,
		protocol.HeaderCALogin2, protocol.HeaderCALogin3, protocol.HeaderCALogin4:
		return s.handleLogin(ctx, sess, st, f)
	case protocol.HeaderCAConnectInfoChanged:
		// The client reports a network change. rAthena only logs it.
		return nil
	case protocol.HeaderCAExeHashCheck:
		// The client hash check is off by default in rAthena, and the hash
		// is not used for anything else.
		return nil
	default:
		return fmt.Errorf("auth: unexpected opcode 0x%04X", f.Opcode)
	}
}

// Closed releases the per-connection state.
func (s *LoginServer) Closed(*gonet.Session) {}

// handleReqHash answers a salt request. The client mixes the salt into the
// digest it sends with CA_LOGIN2.
func (s *LoginServer) handleReqHash(sess *gonet.Session, st *loginState) error {
	salt, err := newSalt()
	if err != nil {
		return err
	}
	st.salt = salt
	pkt, err := protocol.ACAckHash{Salt: salt}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// handleLogin authenticates a login attempt and answers it.
func (s *LoginServer) handleLogin(ctx context.Context, sess *gonet.Session, st *loginState, f protocol.Frame) error {
	req, err := loginRequest(f, st.salt)
	if err != nil {
		return err
	}

	ip := remoteIP(sess)
	if err := s.checkIP(ctx, sess, st, ip); err != nil {
		return err
	}

	ctx, span := dbTracer.Start(ctx, "db.auth.account")
	acc, err := s.Auth.Authenticate(ctx, req)
	span.End()
	if err != nil {
		var refusal *Refusal
		if errors.As(err, &refusal) {
			s.log().Warn("login refused", "user", req.UserID, "ip", ip, "code", refusal.Code)
			return s.refuse(sess, refusal)
		}
		return err
	}

	loginID1 := s.random()
	loginID2 := s.random()
	ttl := s.SessionTTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	record := session.Session{
		AccountID:   acc.AccountID,
		LoginID1:    loginID1,
		LoginID2:    loginID2,
		Sex:         SexNumber(acc.Sex),
		IP:          ip,
		ExpiresAt:   time.Now().Add(ttl),
		TraceParent: telemetry.InjectTraceParent(ctx),
	}
	ctx, span = dbTracer.Start(ctx, "db.auth.session")
	err = s.Sessions.Put(ctx, record)
	span.End()
	if err != nil {
		return err
	}

	if err := s.Auth.Accounts.TouchLogin(ctx, acc.AccountID, ip); err != nil {
		return err
	}

	pkt, err := protocol.ACAcceptLogin{
		LoginID1: loginID1,
		AID:      acc.AccountID,
		LoginID2: loginID2,
		Sex:      record.Sex,
		Token:    acc.WebAuthToken,
		Servers:  s.CharServers,
	}.Encode()
	if err != nil {
		return err
	}
	s.log().Info("login accepted", "user", acc.UserID, "account", acc.AccountID, "ip", ip)
	return sess.Send(pkt)
}

// checkIP consults the ban list once per connection. A ban list that cannot
// be read refuses the connection, the way rAthena's ipban_check does.
func (s *LoginServer) checkIP(ctx context.Context, sess *gonet.Session, st *loginState, ip string) error {
	if st.ipChecked || s.IPBans == nil {
		return nil
	}
	st.ipChecked = true
	banned, err := s.IPBans.Banned(ctx, ip)
	if err != nil {
		s.log().Error("ip ban list unavailable", "err", err)
		banned = true
	}
	if banned {
		s.log().Warn("login refused", "ip", ip, "code", RefuseRejected)
		return s.refuse(sess, &Refusal{Code: RefuseRejected})
	}
	return nil
}

// refuse sends an AC_REFUSE_LOGIN with the refusal's code.
func (s *LoginServer) refuse(sess *gonet.Session, r *Refusal) error {
	pkt, err := protocol.ACRefuseLogin{Error: r.Code, UnblockTime: r.UnblockTime}.Encode()
	if err != nil {
		return err
	}
	return sess.Send(pkt)
}

// loginRequest decodes a login packet into a Request.
func loginRequest(f protocol.Frame, salt string) (Request, error) {
	switch f.Opcode {
	case protocol.HeaderCALogin:
		p, err := protocol.DecodeCALogin(f.Body)
		if err != nil {
			return Request{}, err
		}
		return Request{UserID: p.Username, Password: p.Password, Mode: PasswordPlain, Salt: salt}, nil
	// CA_LOGIN_PCBANG and CA_LOGIN_CHANNEL are the same clear-text request
	// with the client's ip/mac (and is_gravity) appended: the fork's
	// logclif_parse_reqauth_raw template reads only name, password and client
	// type from every one of the three (src/login/loginclif.cpp:266-283), so
	// the tails are decoded and dropped.
	case protocol.HeaderCALoginPCBang:
		p, err := protocol.DecodeCALoginPCBang(f.Body)
		if err != nil {
			return Request{}, err
		}
		return Request{UserID: p.Username, Password: p.Password, Mode: PasswordPlain, Salt: salt}, nil
	case protocol.HeaderCALoginChannel:
		p, err := protocol.DecodeCALoginChannel(f.Body)
		if err != nil {
			return Request{}, err
		}
		return Request{UserID: p.Username, Password: p.Password, Mode: PasswordPlain, Salt: salt}, nil
	case protocol.HeaderCALogin2:
		p, err := protocol.DecodeCALogin2(f.Body)
		if err != nil {
			return Request{}, err
		}
		return Request{
			UserID:   p.Username,
			Password: hex.EncodeToString(p.PasswordMD5[:]),
			Mode:     PasswordDigest,
			Salt:     salt,
		}, nil
	case protocol.HeaderCALogin3:
		p, err := protocol.DecodeCALogin3(f.Body)
		if err != nil {
			return Request{}, err
		}
		return Request{
			UserID:   p.Username,
			Password: hex.EncodeToString(p.PasswordMD5[:]),
			Mode:     PasswordDigest,
			Salt:     salt,
		}, nil
	case protocol.HeaderCALogin4:
		p, err := protocol.DecodeCALogin4(f.Body)
		if err != nil {
			return Request{}, err
		}
		return Request{
			UserID:   p.Username,
			Password: hex.EncodeToString(p.PasswordMD5[:]),
			Mode:     PasswordDigest,
			Salt:     salt,
		}, nil
	default:
		return Request{}, fmt.Errorf("auth: unexpected login opcode 0x%04X", f.Opcode)
	}
}

// SexNumber maps the account table's sex to the number the client expects:
// SEX_FEMALE is 0 and SEX_MALE is 1 in e_sex.
func SexNumber(sex string) uint8 {
	switch sex {
	case "F":
		return 0
	case "M":
		return 1
	default:
		return 3 // SEX_SERVER
	}
}

// remoteIP is the client's address without the port.
func remoteIP(sess *gonet.Session) string {
	if sess.Remote == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(sess.Remote.String())
	if err != nil {
		return sess.Remote.String()
	}
	return host
}

// newSalt returns the random session salt handed to the client. rAthena uses
// a 20-byte alphanumeric string.
func newSalt() (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	out := make([]byte, saltLength)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", fmt.Errorf("auth: salt: %w", err)
		}
		out[i] = alphabet[n.Int64()]
	}
	return string(out), nil
}

// random returns a login id. rAthena draws them from the random pool; the
// client echoes them back to the char server, so they must be unguessable.
func (s *LoginServer) random() uint32 {
	if s.Rand != nil {
		return s.Rand()
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		// A failing system random cannot be ignored: a predictable login id
		// would let a client claim another account's session.
		s.log().Error("system random unavailable", "err", err)
		return 0
	}
	return binary.LittleEndian.Uint32(b[:])
}

func (s *LoginServer) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}
