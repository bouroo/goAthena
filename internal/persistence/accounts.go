package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// ErrNotFound is returned when a lookup finds no row.
var ErrNotFound = errors.New("persistence: not found")

// Accounts reads and writes the legacy `login` table.
type Accounts struct{ DB *sql.DB }

// ByUserID looks an account up by its login name. rAthena does not enforce a
// unique `userid` (the index is a plain KEY), so the lowest account_id wins and
// a duplicate is a data problem for the operator, not an error here.
func (a Accounts) ByUserID(ctx context.Context, userID string) (Account, error) {
	const q = "SELECT account_id, userid, user_pass, sex, email, group_id, state, unban_time," +
		" expiration_time, logincount, lastlogin, last_ip, birthdate, character_slots," +
		" COALESCE(web_auth_token, ''), web_auth_token_enabled" +
		" FROM login WHERE userid = ? ORDER BY account_id LIMIT 1"

	var acc Account
	err := a.DB.QueryRowContext(ctx, q, userID).Scan(
		&acc.AccountID, &acc.UserID, &acc.UserPass, &acc.Sex, &acc.Email, &acc.GroupID,
		&acc.State, &acc.UnbanTime, &acc.ExpirationTime, &acc.LoginCount, &acc.LastLogin,
		&acc.LastIP, &acc.Birthdate, &acc.CharacterSlots, &acc.WebAuthToken, &acc.WebAuthEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, fmt.Errorf("%w: account %q", ErrNotFound, userID)
	}
	if err != nil {
		return Account{}, fmt.Errorf("persistence: account by userid: %w", err)
	}
	return acc, nil
}

// ByID looks an account up by its account id.
func (a Accounts) ByID(ctx context.Context, accountID uint32) (Account, error) {
	const q = "SELECT account_id, userid, user_pass, sex, email, group_id, state, unban_time," +
		" expiration_time, logincount, lastlogin, last_ip, birthdate, character_slots," +
		" COALESCE(web_auth_token, ''), web_auth_token_enabled" +
		" FROM login WHERE account_id = ?"

	var acc Account
	err := a.DB.QueryRowContext(ctx, q, accountID).Scan(
		&acc.AccountID, &acc.UserID, &acc.UserPass, &acc.Sex, &acc.Email, &acc.GroupID,
		&acc.State, &acc.UnbanTime, &acc.ExpirationTime, &acc.LoginCount, &acc.LastLogin,
		&acc.LastIP, &acc.Birthdate, &acc.CharacterSlots, &acc.WebAuthToken, &acc.WebAuthEnabled,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, fmt.Errorf("%w: account %d", ErrNotFound, accountID)
	}
	if err != nil {
		return Account{}, fmt.Errorf("persistence: account by id: %w", err)
	}
	return acc, nil
}

// Create inserts an account and returns its generated id.
func (a Accounts) Create(ctx context.Context, acc Account) (uint32, error) {
	const q = "INSERT INTO login (userid, user_pass, sex, email, character_slots)" +
		" VALUES (?, ?, ?, ?, ?)"
	res, err := a.DB.ExecContext(ctx, q, acc.UserID, acc.UserPass, acc.Sex, acc.Email, acc.CharacterSlots)
	if err != nil {
		return 0, fmt.Errorf("persistence: create account: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return uint32(id), nil //nolint:gosec // account ids are 32-bit unsigned in the schema
}

// TouchLogin records a successful login the way rAthena does: bump the counter,
// stamp the time and the source address.
func (a Accounts) TouchLogin(ctx context.Context, accountID uint32, ip string) error {
	const q = "UPDATE login SET logincount = logincount + 1, lastlogin = NOW(), last_ip = ?" +
		" WHERE account_id = ?"
	if _, err := a.DB.ExecContext(ctx, q, ip, accountID); err != nil {
		return fmt.Errorf("persistence: touch login: %w", err)
	}
	return nil
}

// SetWebAuthToken stores or clears the web auth token carried by
// AC_ACCEPT_LOGIN. An empty token writes NULL, because the column carries a
// UNIQUE index and many empty strings would collide.
func (a Accounts) SetWebAuthToken(ctx context.Context, accountID uint32, token string) error {
	const q = "UPDATE login SET web_auth_token = ? WHERE account_id = ?"
	var val any
	if token != "" {
		val = token
	}
	if _, err := a.DB.ExecContext(ctx, q, val, accountID); err != nil {
		return fmt.Errorf("persistence: set web auth token: %w", err)
	}
	return nil
}
