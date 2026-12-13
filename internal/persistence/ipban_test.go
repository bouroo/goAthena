package persistence

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"
)

// The ban list uses 192.0.2.0/24 (RFC 5737 TEST-NET-1) so live game traffic can
// never match it, and every row is keyed by the exact PRIMARY KEY (list, btime)
// and deleted again, so the shared database keeps no trace.
const (
	banTestExact = "192.0.2.77"
	banTestSub   = "192.0.2.*"
	banTestTime  = "2030-01-01 00:00:00"
)

func seedBans(t *testing.T, db *sql.DB) {
	t.Helper()
	const ins = "INSERT INTO `ipbanlist` (`list`, `btime`, `rtime`, `reason`) VALUES (?, ?, ?, ?)"
	for _, list := range []string{banTestExact, banTestSub} {
		if _, err := db.Exec("DELETE FROM `ipbanlist` WHERE `list` = ?", list); err != nil {
			t.Fatalf("clear stale ban %q: %v", list, err)
		}
		if _, err := db.Exec(ins, list, banTestTime,
			time.Now().Add(time.Hour).Format("2006-01-02 15:04:05"), "goathena test"); err != nil {
			t.Fatalf("seed ban %q: %v", list, err)
		}
		t.Cleanup(func() {
			_, _ = db.Exec("DELETE FROM `ipbanlist` WHERE `list` = ?", list)
		})
	}
}

func TestIPBansBanned(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	seedBans(t, db)
	bans := IPBans{DB: db}

	cases := []struct {
		ip   string
		want bool
	}{
		{banTestExact, true},  // exact match
		{"192.0.2.200", true}, // covered by the /24 entry
		{"192.0.3.1", false},  // outside every seeded entry
		{"10.0.0.1", false},   // untouched address
	}
	for _, c := range cases {
		got, err := bans.Banned(ctx, c.ip)
		if err != nil {
			t.Fatalf("Banned(%q): %v", c.ip, err)
		}
		if got != c.want {
			t.Fatalf("Banned(%q) = %v, want %v", c.ip, got, c.want)
		}
	}
}

func TestIPBansRejectsNonIPv4(t *testing.T) {
	db := testDB(t)
	bans := IPBans{DB: db}
	for _, ip := range []string{"", "10.0.0", "10.0.0.1.5", "a.b.c.d", "10.0.x.1", "10.0.0.1;DROP"} {
		if _, err := bans.Banned(context.Background(), ip); err == nil {
			t.Fatalf("Banned(%q) accepted a non-ipv4 address", ip)
		} else if !strings.Contains(err.Error(), "ipv4") {
			t.Fatalf("Banned(%q) err = %v, want an ipv4 complaint", ip, err)
		}
	}
}
