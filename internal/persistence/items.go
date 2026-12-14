package persistence

import (
	"context"
	"database/sql"
	"fmt"
)

// Items reads and writes the legacy `inventory` and `storage` tables, which
// share a column layout: one row per item stack.
type Items struct{ DB *sql.DB }

// itemColumns is the shared projection of `inventory` and `storage`.
const itemColumns = "id, %s, nameid, amount, equip, identify, refine, attribute, card0, card1," +
	" card2, card3, expire_time, bound, unique_id, enchantgrade"

// Inventory returns a character's inventory rows.
func (i Items) Inventory(ctx context.Context, charID uint32) ([]Item, error) {
	return i.list(ctx, "inventory", "char_id", charID)
}

// Storage returns an account's kafra storage rows.
func (i Items) Storage(ctx context.Context, accountID uint32) ([]Item, error) {
	return i.list(ctx, "storage", "account_id", accountID)
}

func (i Items) list(ctx context.Context, table, ownerCol string, ownerID uint32) ([]Item, error) {
	q := "SELECT " + fmt.Sprintf(itemColumns, ownerCol) + " FROM " + table + //nolint:gosec // table and column come from this file's call sites only
		" WHERE " + ownerCol + " = ? ORDER BY id"
	rows, err := i.DB.QueryContext(ctx, q, ownerID)
	if err != nil {
		return nil, fmt.Errorf("persistence: list %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	var out []Item
	for rows.Next() {
		var it Item
		if err := rows.Scan(
			&it.ID, &it.OwnerID, &it.NameID, &it.Amount, &it.Equip, &it.Identify, &it.Refine,
			&it.Attribute, &it.Cards[0], &it.Cards[1], &it.Cards[2], &it.Cards[3],
			&it.ExpireTime, &it.Bound, &it.UniqueID, &it.EnchantGrade,
		); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// InsertInventory appends an item stack to a character's inventory.
func (i Items) InsertInventory(ctx context.Context, charID uint32, it Item) (uint32, error) {
	return i.insert(ctx, "inventory", "char_id", charID, it)
}

// InsertStorage appends an item stack to an account's storage.
func (i Items) InsertStorage(ctx context.Context, accountID uint32, it Item) (uint32, error) {
	return i.insert(ctx, "storage", "account_id", accountID, it)
}

func (i Items) insert(ctx context.Context, table, ownerCol string, ownerID uint32, it Item) (uint32, error) {
	// table and ownerCol come from this file's call sites, never from input.
	q := "INSERT INTO " + table + " (" + ownerCol + ", nameid, amount, equip, identify, refine," + //nolint:gosec // see above
		" attribute, card0, card1, card2, card3, expire_time, bound, unique_id, enchantgrade)" +
		" VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"
	res, err := i.DB.ExecContext(ctx, q,
		ownerID, it.NameID, it.Amount, it.Equip, it.Identify, it.Refine, it.Attribute,
		it.Cards[0], it.Cards[1], it.Cards[2], it.Cards[3],
		it.ExpireTime, it.Bound, it.UniqueID, it.EnchantGrade,
	)
	if err != nil {
		return 0, fmt.Errorf("persistence: insert %s: %w", table, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	return uint32(id), nil //nolint:gosec // item ids are 32-bit unsigned in the schema
}

// Delete removes one item row by id.
func (i Items) Delete(ctx context.Context, table string, id uint32) error {
	if table != "inventory" && table != "storage" {
		return fmt.Errorf("persistence: delete from unknown item table %q", table)
	}
	if _, err := i.DB.ExecContext(ctx, "DELETE FROM "+table+" WHERE id = ?", id); err != nil {
		return fmt.Errorf("persistence: delete %s item %d: %w", table, id, err)
	}
	return nil
}

// UpdateAmount rewrites one stack's quantity.
func (i Items) UpdateAmount(ctx context.Context, table string, id uint32, amount uint16) error {
	if table != "inventory" && table != "storage" {
		return fmt.Errorf("persistence: update unknown item table %q", table)
	}
	if _, err := i.DB.ExecContext(ctx, "UPDATE "+table+" SET amount = ? WHERE id = ?", amount, id); err != nil {
		return fmt.Errorf("persistence: update %s item %d: %w", table, id, err)
	}
	return nil
}

// UpdateInventoryEquip rewrites one inventory row's equip mask, the EQP_* bits
// an equipped item occupies.
func (i Items) UpdateInventoryEquip(ctx context.Context, id uint32, equip uint32) error {
	if _, err := i.DB.ExecContext(ctx, "UPDATE inventory SET equip = ? WHERE id = ?", equip, id); err != nil {
		return fmt.Errorf("persistence: set inventory item %d equip: %w", id, err)
	}
	return nil
}

// UpdateInventoryAmount rewrites one inventory stack's quantity.
func (i Items) UpdateInventoryAmount(ctx context.Context, id uint32, amount uint16) error {
	return i.UpdateAmount(ctx, "inventory", id, amount)
}

// DeleteInventory removes one inventory row, which is what pc_delitem does
// when a stack reaches zero.
func (i Items) DeleteInventory(ctx context.Context, id uint32) error {
	return i.Delete(ctx, "inventory", id)
}
