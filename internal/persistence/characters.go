package persistence

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Characters reads and writes the legacy `char` table.
type Characters struct{ DB *sql.DB }

// charColumns is the projection every read and write shares. Reserved words are
// back-quoted: `int`, `rename` and `body` are all MySQL keywords.
const charColumns = "char_id, account_id, char_num, name, `class`, base_level, job_level," +
	" base_exp, job_exp, zeny, str, agi, vit, `int`, dex, luk, max_hp, hp, max_sp, sp," +
	" status_point, skill_point, hair, hair_color, clothes_color, `body`, weapon, shield," +
	" head_top, head_mid, head_bottom, robe, last_map, last_x, last_y, save_map, save_x," +
	" save_y, delete_date, sex, body_direction"

// ListByAccount returns every live character on an account, ordered by slot.
// Characters awaiting deletion (delete_date != 0) are excluded, which is what
// rAthena's char-list query does.
func (c Characters) ListByAccount(ctx context.Context, accountID uint32) ([]Character, error) {
	q := "SELECT " + charColumns + " FROM `char` WHERE account_id = ? AND delete_date = 0" +
		" ORDER BY char_num"
	rows, err := c.DB.QueryContext(ctx, q, accountID)
	if err != nil {
		return nil, fmt.Errorf("persistence: list characters: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Character
	for rows.Next() {
		ch, err := scanCharacter(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ch)
	}
	return out, rows.Err()
}

// ByID loads one character.
func (c Characters) ByID(ctx context.Context, charID uint32) (Character, error) {
	q := "SELECT " + charColumns + " FROM `char` WHERE char_id = ?"
	ch, err := scanCharacter(c.DB.QueryRowContext(ctx, q, charID))
	if errors.Is(err, sql.ErrNoRows) {
		return Character{}, fmt.Errorf("%w: character %d", ErrNotFound, charID)
	}
	return ch, err
}

// BySlot loads the character occupying a slot on an account.
func (c Characters) BySlot(ctx context.Context, accountID uint32, slot uint8) (Character, error) {
	q := "SELECT " + charColumns + " FROM `char` WHERE account_id = ? AND char_num = ? AND delete_date = 0"
	ch, err := scanCharacter(c.DB.QueryRowContext(ctx, q, accountID, slot))
	if errors.Is(err, sql.ErrNoRows) {
		return Character{}, fmt.Errorf("%w: slot %d on account %d", ErrNotFound, slot, accountID)
	}
	return ch, err
}

// NameTaken reports whether a character name is already in use, including by a
// character pending deletion (the schema's UNIQUE index covers those too).
func (c Characters) NameTaken(ctx context.Context, name string) (bool, error) {
	var n int
	err := c.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM `char` WHERE name = ?", name).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("persistence: name check: %w", err)
	}
	return n > 0, nil
}

// Create inserts a character row and returns its generated id. The zero-value
// columns take the schema defaults; v1 only sets what the client sends.
func (c Characters) Create(ctx context.Context, ch Character) (uint32, error) {
	const q = "INSERT INTO `char` (account_id, char_num, name, `class`, base_level, job_level," +
		" hair, hair_color, clothes_color, `body`, last_map, last_x, last_y, save_map, save_x," +
		" save_y, sex, base_exp, job_exp, zeny, hp, max_hp, sp, max_sp, str, agi, vit, `int`, dex, luk," +
		" status_point)" +
		" VALUES (?, ?, ?, ?, 1, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	res, err := c.DB.ExecContext(ctx, q,
		ch.AccountID, ch.Slot, ch.Name, ch.Class,
		ch.Hair, ch.HairColor, ch.ClothesColor, ch.Body,
		ch.LastMap, ch.LastX, ch.LastY, ch.SaveMap, ch.SaveX, ch.SaveY,
		ch.Sex, ch.HP, ch.MaxHP, ch.SP, ch.MaxSP,
		ch.Str, ch.Agi, ch.Vit, ch.Int, ch.Dex, ch.Luk, ch.StatusPoint,
	)
	if err != nil {
		return 0, fmt.Errorf("persistence: create character: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return uint32(id), nil //nolint:gosec // char ids are 32-bit unsigned in the schema
}

// Save writes the mutable state of one character: position, vitals, exp, zeny
// and appearance. Creation-only fields (account, slot, name) are excluded.
func (c Characters) Save(ctx context.Context, ch Character) error {
	const q = "UPDATE `char` SET `class` = ?, base_level = ?, job_level = ?, base_exp = ?," +
		" job_exp = ?, zeny = ?, str = ?, agi = ?, vit = ?, `int` = ?, dex = ?, luk = ?," +
		" max_hp = ?, hp = ?, max_sp = ?, sp = ?, hair = ?, hair_color = ?, clothes_color = ?," +
		" `body` = ?, weapon = ?, shield = ?, head_top = ?, head_mid = ?, head_bottom = ?," +
		" robe = ?, last_map = ?, last_x = ?, last_y = ?, save_map = ?, save_x = ?, save_y = ?," +
		" body_direction = ? WHERE char_id = ?"
	_, err := c.DB.ExecContext(ctx, q,
		ch.Class, ch.BaseLevel, ch.JobLevel, ch.BaseExp, ch.JobExp, ch.Zeny,
		ch.Str, ch.Agi, ch.Vit, ch.Int, ch.Dex, ch.Luk,
		ch.MaxHP, ch.HP, ch.MaxSP, ch.SP,
		ch.Hair, ch.HairColor, ch.ClothesColor, ch.Body,
		ch.Weapon, ch.Shield, ch.HeadTop, ch.HeadMid, ch.HeadBottom, ch.Robe,
		ch.LastMap, ch.LastX, ch.LastY, ch.SaveMap, ch.SaveX, ch.SaveY,
		ch.BaseDirection, ch.CharID,
	)
	if err != nil {
		return fmt.Errorf("persistence: save character %d: %w", ch.CharID, err)
	}
	return nil
}

// MarkDeleted schedules a character for deletion, matching rAthena's
// delete_date reservation. The row survives until rAthena's cleanup pass or an
// operator removes it.
func (c Characters) MarkDeleted(ctx context.Context, charID uint32, when uint32) error {
	if _, err := c.DB.ExecContext(ctx, "UPDATE `char` SET delete_date = ? WHERE char_id = ?", when, charID); err != nil {
		return fmt.Errorf("persistence: mark character %d deleted: %w", charID, err)
	}
	return nil
}

// Rename updates a character's name.
func (c Characters) Rename(ctx context.Context, charID uint32, name string) error {
	if _, err := c.DB.ExecContext(ctx, "UPDATE `char` SET name = ? WHERE char_id = ?", name, charID); err != nil {
		return fmt.Errorf("persistence: rename character %d: %w", charID, err)
	}
	return nil
}

// MoveSlot moves charID to slot toSlot, swapping with swapCharID when non-zero
// inside a transaction (matching chclif_parse_moveCharSlot).
func (c Characters) MoveSlot(ctx context.Context, charID uint32, fromSlot, toSlot uint8, swapCharID uint32) error {
	if swapCharID == 0 {
		if _, err := c.DB.ExecContext(ctx, "UPDATE `char` SET char_num = ? WHERE char_id = ?", toSlot, charID); err != nil {
			return fmt.Errorf("persistence: move character %d to slot %d: %w", charID, toSlot, err)
		}
		return nil
	}
	tx, err := c.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("persistence: begin move slot tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "UPDATE `char` SET char_num = ? WHERE char_id = ?", toSlot, charID); err != nil {
		return fmt.Errorf("persistence: move character %d to slot %d: %w", charID, toSlot, err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE `char` SET char_num = ? WHERE char_id = ?", fromSlot, swapCharID); err != nil {
		return fmt.Errorf("persistence: swap character %d to slot %d: %w", swapCharID, fromSlot, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("persistence: commit move slot tx: %w", err)
	}
	return nil
}

// SetOnline flips the `online` flag rAthena keeps for crash recovery.
func (c Characters) SetOnline(ctx context.Context, charID uint32, online bool) error {
	var v uint8
	if online {
		v = 1
	}
	if _, err := c.DB.ExecContext(ctx, "UPDATE `char` SET online = ? WHERE char_id = ?", v, charID); err != nil {
		return fmt.Errorf("persistence: set character %d online=%v: %w", charID, online, err)
	}
	return nil
}

// rowScanner is satisfied by both *sql.Row and *sql.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanCharacter(r rowScanner) (Character, error) {
	var ch Character
	err := r.Scan(
		&ch.CharID, &ch.AccountID, &ch.Slot, &ch.Name, &ch.Class, &ch.BaseLevel, &ch.JobLevel,
		&ch.BaseExp, &ch.JobExp, &ch.Zeny, &ch.Str, &ch.Agi, &ch.Vit, &ch.Int, &ch.Dex, &ch.Luk,
		&ch.MaxHP, &ch.HP, &ch.MaxSP, &ch.SP,
		&ch.StatusPoint, &ch.SkillPoint,
		&ch.Hair, &ch.HairColor, &ch.ClothesColor, &ch.Body,
		&ch.Weapon, &ch.Shield, &ch.HeadTop, &ch.HeadMid, &ch.HeadBottom, &ch.Robe,
		&ch.LastMap, &ch.LastX, &ch.LastY, &ch.SaveMap, &ch.SaveX, &ch.SaveY,
		&ch.DeleteDate, &ch.Sex, &ch.BaseDirection,
	)
	if err != nil {
		return Character{}, err
	}
	return ch, nil
}
