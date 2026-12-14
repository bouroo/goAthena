package auth

import (
	"context"
	"crypto/md5" //nolint:gosec // the digest mirrors the server's
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/persistence"
)

// fakeAccounts is an in-memory account table. The mutex matters: the login
// handler runs on a gnet event loop, so TouchLogin writes while the test
// goroutine reads.
type fakeAccounts struct {
	mu       sync.Mutex
	byUserID map[string]persistence.Account
	touched  []uint32
}

func (f *fakeAccounts) ByUserID(_ context.Context, userID string) (persistence.Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	acc, ok := f.byUserID[userID]
	if !ok {
		return persistence.Account{}, fmt.Errorf("%w: account %q", persistence.ErrNotFound, userID)
	}
	return acc, nil
}

func (f *fakeAccounts) TouchLogin(_ context.Context, accountID uint32, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.touched = append(f.touched, accountID)
	return nil
}

// touchCount is a locked read of the TouchLogin calls.
func (f *fakeAccounts) touchCount() []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uint32(nil), f.touched...)
}

func md5Of(s string) string {
	sum := md5.Sum([]byte(s)) //nolint:gosec // the digest mirrors the server's
	return hex.EncodeToString(sum[:])
}

func newAuthenticator(accs *fakeAccounts, md5Passwords bool) Authenticator {
	return Authenticator{
		Accounts:     accs,
		MD5Passwords: md5Passwords,
		Now:          func() time.Time { return time.Unix(1_700_000_000, 0) },
	}
}

func account(pass string) persistence.Account {
	return persistence.Account{AccountID: 2000001, UserID: "hero", UserPass: pass, Sex: "M"}
}

// refusalCode returns the refusal code of an error, or -1 when the error is
// not a refusal.
func refusalCode(t *testing.T, err error) uint32 {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("err = %v, want a *Refusal", err)
	}
	return r.Code
}

func TestAuthenticatePlainPassword(t *testing.T) {
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": account("secret")}}
	a := newAuthenticator(accs, false)

	acc, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "secret"})
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if acc.AccountID != 2000001 {
		t.Fatalf("account = %+v", acc)
	}

	_, err = a.Authenticate(context.Background(), Request{UserID: "hero", Password: "wrong"})
	if got := refusalCode(t, err); got != RefuseWrongPassword {
		t.Fatalf("code = %d, want %d", got, RefuseWrongPassword)
	}
}

func TestAuthenticateMD5StoredPassword(t *testing.T) {
	// use_MD5_passwords: the table stores md5(password) and the client sends
	// the password in clear text.
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": account(md5Of("secret"))}}
	a := newAuthenticator(accs, true)

	if _, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "secret"}); err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	_, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "wrong"})
	if got := refusalCode(t, err); got != RefuseWrongPassword {
		t.Fatalf("code = %d, want %d", got, RefuseWrongPassword)
	}
}

func TestAuthenticateDigestPassword(t *testing.T) {
	// The client mixes the session salt into the stored password. rAthena
	// accepts both orders (PASSWORDENC is 3).
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": account("secret")}}
	a := newAuthenticator(accs, false)
	salt := "abcdefghijklmnopqrst"

	for name, digest := range map[string]string{
		"salt first": md5Of(salt + "secret"),
		"pass first": md5Of("secret" + salt),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := a.Authenticate(context.Background(), Request{
				UserID:   "hero",
				Password: digest,
				Mode:     PasswordDigest,
				Salt:     salt,
			})
			if err != nil {
				t.Fatalf("Authenticate: %v", err)
			}
		})
	}

	// A digest computed with another salt must not pass.
	_, err := a.Authenticate(context.Background(), Request{
		UserID:   "hero",
		Password: md5Of("other salt" + "secret"),
		Mode:     PasswordDigest,
		Salt:     salt,
	})
	if got := refusalCode(t, err); got != RefuseWrongPassword {
		t.Fatalf("code = %d, want %d", got, RefuseWrongPassword)
	}
}

func TestAuthenticateDigestRefusedWithMD5Passwords(t *testing.T) {
	accs := &fakeAccounts{byUserID: map[string]persistence.Account{"hero": account(md5Of("secret"))}}
	a := newAuthenticator(accs, true)

	_, err := a.Authenticate(context.Background(), Request{
		UserID:   "hero",
		Password: md5Of("saltsalt" + md5Of("secret")),
		Mode:     PasswordDigest,
		Salt:     "saltsalt",
	})
	if got := refusalCode(t, err); got != RefuseRejected {
		t.Fatalf("code = %d, want %d", got, RefuseRejected)
	}
}

func TestAuthenticateUnknownAccount(t *testing.T) {
	a := newAuthenticator(&fakeAccounts{byUserID: map[string]persistence.Account{}}, false)
	_, err := a.Authenticate(context.Background(), Request{UserID: "ghost", Password: "x"})
	if got := refusalCode(t, err); got != RefuseUnregisteredID {
		t.Fatalf("code = %d, want %d", got, RefuseUnregisteredID)
	}
}

func TestAuthenticateServerAccountRefused(t *testing.T) {
	acc := account("secret")
	acc.Sex = "S"
	a := newAuthenticator(&fakeAccounts{byUserID: map[string]persistence.Account{"hero": acc}}, false)

	_, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "secret"})
	if got := refusalCode(t, err); got != RefuseUnregisteredID {
		t.Fatalf("code = %d, want %d", got, RefuseUnregisteredID)
	}
}

func TestAuthenticateExpiredAccount(t *testing.T) {
	acc := account("secret")
	acc.ExpirationTime = 1_699_999_999 // one second before the fixed clock
	a := newAuthenticator(&fakeAccounts{byUserID: map[string]persistence.Account{"hero": acc}}, false)

	_, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "secret"})
	if got := refusalCode(t, err); got != RefuseExpiredID {
		t.Fatalf("code = %d, want %d", got, RefuseExpiredID)
	}
}

func TestAuthenticateBannedAccount(t *testing.T) {
	acc := account("secret")
	acc.UnbanTime = 1_700_000_600 // after the fixed clock
	a := newAuthenticator(&fakeAccounts{byUserID: map[string]persistence.Account{"hero": acc}}, false)

	_, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "secret"})
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("err = %v, want a *Refusal", err)
	}
	if r.Code != RefuseBanned {
		t.Fatalf("code = %d, want %d", r.Code, RefuseBanned)
	}
	if r.UnblockTime == "" {
		t.Fatal("a ban refusal must carry the unblock time")
	}
}

func TestAuthenticateAccountState(t *testing.T) {
	acc := account("secret")
	acc.State = 5
	a := newAuthenticator(&fakeAccounts{byUserID: map[string]persistence.Account{"hero": acc}}, false)

	_, err := a.Authenticate(context.Background(), Request{UserID: "hero", Password: "secret"})
	if got := refusalCode(t, err); got != 4 {
		t.Fatalf("code = %d, want 4 (state-1)", got)
	}
}

func TestSexNumber(t *testing.T) {
	// e_sex: SEX_FEMALE is 0 and SEX_MALE is 1.
	if got := SexNumber("F"); got != 0 {
		t.Fatalf("F = %d, want 0", got)
	}
	if got := SexNumber("M"); got != 1 {
		t.Fatalf("M = %d, want 1", got)
	}
	if got := SexNumber("S"); got != 3 {
		t.Fatalf("S = %d, want 3", got)
	}
}
