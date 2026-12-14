package world

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/bouroo/goAthena/internal/persistence"
)

// TestKafraWritesTheRealStorageTable is the storage leg's database proof: the
// shard's move writes through persistence.Items, so a row appears in `storage`
// and disappears from `inventory`, and the reverse move puts it back.
//
// It needs the live MariaDB the compose stack runs:
//
//	GOATHENA_TEST_DSN='goathena:goathena@tcp(127.0.0.1:3306)/ragnarok?parseTime=true' go test ./internal/world
//
//nolint:gocyclo // one step per round trip, in order
func TestKafraWritesTheRealStorageTable(t *testing.T) {
	dsn := os.Getenv("GOATHENA_TEST_DSN")
	if dsn == "" {
		t.Skip("GOATHENA_TEST_DSN not set")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()

	const (
		accountID uint32 = 2999999
		charID    uint32 = 8999999
	)
	items := persistence.Items{DB: db}
	cleanup := func() {
		_, _ = db.Exec("DELETE FROM inventory WHERE char_id = ?", charID)
		_, _ = db.Exec("DELETE FROM storage WHERE account_id = ?", accountID)
	}
	cleanup()
	t.Cleanup(cleanup)

	// The row the move should pick up.
	id, err := items.InsertInventory(ctx, charID, persistence.Item{
		NameID: 501, Amount: 10, Identify: 1,
	})
	if err != nil {
		t.Fatalf("InsertInventory: %v", err)
	}
	inv, err := items.Inventory(ctx, charID)
	if err != nil || len(inv) != 1 || inv[0].Amount != 10 {
		t.Fatalf("Inventory = %+v, %v", inv, err)
	}

	// The store the role builds: the same repository, the same tables.
	store := storageStore{
		insert: func(it persistence.Item) (uint32, error) {
			return items.InsertStorage(ctx, accountID, it)
		},
		insertInventory: func(it persistence.Item) (uint32, error) {
			return items.InsertInventory(ctx, charID, it)
		},
		update: func(id uint32, amount uint16, storage bool) error {
			table := "inventory"
			if storage {
				table = "storage"
			}
			return items.UpdateAmount(ctx, table, id, amount)
		},
		remove: func(id uint32, storage bool) error {
			table := "inventory"
			if storage {
				table = "storage"
			}
			return items.Delete(ctx, table, id)
		},
	}

	shard := NewShard(ctx, ShardConfig{ManualTicks: true})
	t.Cleanup(func() { shard.Call(func() {}) })
	shard.Call(func() {
		p := &entity{
			id: accountID, kind: kindPlayer, charID: charID,
			m: shard.mapFor(testMap), known: map[uint32]bool{},
			dlg: &dialog{npcID: 1, kafra: true, vars: map[string]int32{}},
			inv: inv,
			hp:  40,
		}
		shard.add(p)
	})
	shard.MoveToStorage(accountID, 2, 4, store)
	waitFor(t, func() bool {
		rows, err := items.Storage(ctx, accountID)
		return err == nil && len(rows) == 1 && rows[0].NameID == 501 && rows[0].Amount == 4
	}, "the storage row after the move in")
	left, err := items.Inventory(ctx, charID)
	if err != nil || len(left) != 1 || left[0].Amount != 6 {
		t.Fatalf("inventory after the move in = %+v, %v, want 501 x6", left, err)
	}
	if left[0].ID != id {
		t.Fatalf("inventory row id = %d, want %d (the row was replaced, not updated)", left[0].ID, id)
	}

	shard.MoveFromStorage(accountID, 1, 4, store)
	waitFor(t, func() bool {
		rows, err := items.Storage(ctx, accountID)
		return err == nil && len(rows) == 0
	}, "the emptied storage table")
	back, err := items.Inventory(ctx, charID)
	if err != nil || len(back) != 1 || back[0].Amount != 10 {
		t.Fatalf("inventory after the move out = %+v, %v, want 501 x10", back, err)
	}
}

// waitFor polls a predicate for a second, which is how a test reads a write the
// shard posts to its own goroutine.
func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
