package persistence

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// IPBans reads the legacy `ipbanlist` table, the same table rAthena's
// ipban_check reads.
type IPBans struct{ DB *sql.DB }

// Banned reports whether the address is covered by an active ban.
//
// A ban entry is written as a dotted quad with trailing wildcards, so
// "10.0.*.*" covers a whole /16 and "10.0.0.*" a /24. rAthena matches the
// four possible prefixes of the address; the same four are checked here.
func (b IPBans) Banned(ctx context.Context, ip string) (bool, error) {
	parts := strings.Split(ip, ".")
	if len(parts) != 4 {
		return false, fmt.Errorf("persistence: ip ban: %q is not an ipv4 address", ip)
	}
	for _, p := range parts {
		if _, err := strconv.Atoi(p); err != nil {
			return false, fmt.Errorf("persistence: ip ban: %q is not an ipv4 address", ip)
		}
	}

	const q = `SELECT COUNT(*) FROM ` + "`ipbanlist`" +
		` WHERE ` + "`rtime`" + ` > NOW() AND ` + "`list`" + ` IN (?, ?, ?, ?)`

	var count int
	err := b.DB.QueryRowContext(ctx, q,
		parts[0]+".*.*.*",
		parts[0]+"."+parts[1]+".*.*",
		parts[0]+"."+parts[1]+"."+parts[2]+".*",
		ip,
	).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("persistence: ip ban check: %w", err)
	}
	return count > 0, nil
}
