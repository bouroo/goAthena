// Package auth authenticates CA_LOGIN requests against the legacy account
// table, reproducing rAthena's password modes and refusal results.
package auth

import (
	"context"
	"crypto/md5" //nolint:gosec // rAthena stores the MD5 digest of the password
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/bouroo/goAthena/internal/persistence"
)

// Refuse codes carried by AC_REFUSE_LOGIN. The numbering is the client's, from
// the message list in logclif_auth_failed.
const (
	RefuseUnregisteredID uint32 = 0
	RefuseWrongPassword  uint32 = 1
	RefuseExpiredID      uint32 = 2
	RefuseRejected       uint32 = 3
	RefuseBanned         uint32 = 6
)

// passwdLength is the stored password width: 32 hex chars for an MD5 digest.
const passwdLength = 32

// Mode selects how the client sent the password.
type Mode int

const (
	// PasswordPlain is CA_LOGIN: the password travels in clear text.
	PasswordPlain Mode = iota
	// PasswordDigest is CA_LOGIN2/3/4: the client sends the hex MD5 digest
	// it computed from the session salt and the stored password. rAthena
	// accepts both md5(salt+pass) and md5(pass+salt).
	PasswordDigest
)

// Accounts is the account lookup this package needs.
type Accounts interface {
	ByUserID(ctx context.Context, userID string) (persistence.Account, error)
	// TouchLogin records a successful login: the counter, the time and the
	// source address.
	TouchLogin(ctx context.Context, accountID uint32, ip string) error
}

// Request is one login attempt, already decoded from the wire.
type Request struct {
	UserID string
	// Password is the clear-text password (PasswordPlain) or the 32-char hex
	// MD5 digest (PasswordDigest).
	Password string
	Mode     Mode
	// Salt is the session salt the client received in AC_ACK_HASH. It is
	// required in PasswordDigest mode.
	Salt string
}

// Refusal reports a failed login with the code the client displays.
type Refusal struct {
	Code uint32
	// UnblockTime fills AC_REFUSE_LOGIN's 20-byte field for code 6.
	UnblockTime string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("auth: login refused with code %d", r.Code)
}

// Authenticator verifies credentials.
type Authenticator struct {
	Accounts Accounts
	// MD5Passwords mirrors login_athena.conf's use_MD5_passwords: when set,
	// the account table stores the MD5 hex digest of the password instead of
	// the password itself, and digest-mode logins are refused.
	MD5Passwords bool
	// Now is the clock used for expiry and ban checks.
	Now func() time.Time
}

// Authenticate returns the account on success, or a *Refusal.
func (a Authenticator) Authenticate(ctx context.Context, req Request) (persistence.Account, error) {
	acc, err := a.Accounts.ByUserID(ctx, req.UserID)
	if errors.Is(err, persistence.ErrNotFound) {
		return persistence.Account{}, &Refusal{Code: RefuseUnregisteredID}
	}
	if err != nil {
		return persistence.Account{}, err
	}

	// A server account may not log in as a client: rAthena checks SEX_SERVER.
	if acc.Sex == "S" {
		return persistence.Account{}, &Refusal{Code: RefuseUnregisteredID}
	}

	// rAthena refuses digest logins outright when the table stores digests.
	if req.Mode == PasswordDigest && a.MD5Passwords {
		return persistence.Account{}, &Refusal{Code: RefuseRejected}
	}

	if !a.passwordMatches(req, acc.UserPass) {
		return persistence.Account{}, &Refusal{Code: RefuseWrongPassword}
	}

	now := a.now()
	if acc.ExpirationTime != 0 && int64(acc.ExpirationTime) < now.Unix() {
		return persistence.Account{}, &Refusal{Code: RefuseExpiredID}
	}
	if acc.UnbanTime != 0 && int64(acc.UnbanTime) > now.Unix() {
		return persistence.Account{}, &Refusal{
			Code:        RefuseBanned,
			UnblockTime: formatUnixTime(int64(acc.UnbanTime)),
		}
	}
	// rAthena returns acc.state - 1 for any non-zero state, client-decoded.
	if acc.State != 0 {
		return persistence.Account{}, &Refusal{Code: acc.State - 1}
	}
	return acc, nil
}

func (a Authenticator) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// passwordMatches compares the request against the stored password the way
// rAthena's login_check_password does.
func (a Authenticator) passwordMatches(req Request, stored string) bool {
	if req.Mode == PasswordDigest {
		if req.Salt == "" {
			return false
		}
		// PASSWORDENC is 3: both the salt-first and the password-first
		// digests are accepted.
		for _, candidate := range []string{
			md5Hex(req.Salt + stored),
			md5Hex(stored + req.Salt),
		} {
			if secureEqual(req.Password, candidate) {
				return true
			}
		}
		return false
	}

	got, want := req.Password, stored
	if a.MD5Passwords {
		// The table holds the digest, the client sent the password.
		got = md5Hex(req.Password)
	}
	return secureEqual(got, want)
}

// md5Hex is the hex MD5 digest rAthena's MD5_String produces.
func md5Hex(s string) string {
	sum := md5.Sum([]byte(s)) //nolint:gosec // rAthena stores exactly this digest
	return hex.EncodeToString(sum[:])
}

// secureEqual compares two secrets without leaking their content through
// timing. Both sides are at most passwdLength bytes: a hex digest or a
// password from the account table.
func secureEqual(got, want string) bool {
	if want == "" || len(want) > passwdLength {
		return false
	}
	if len(got) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// formatUnixTime formats a ban expiry the way rAthena's date_format does for
// the client's "prohibited until %s" message.
func formatUnixTime(sec int64) string {
	return time.Unix(sec, 0).Format("2006-01-02 15:04:05")
}
