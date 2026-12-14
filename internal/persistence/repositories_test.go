package persistence

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
)

// testDSN is a live MariaDB the repository tests may write to. Set
// GOATHENA_TEST_DSN to run them; without it they skip, because a repository
// test that talks to no database proves nothing.
//
//	GOATHENA_TEST_DSN='root:root@tcp(127.0.0.1:3306)/ragnarok?parseTime=true' go test ./internal/persistence
const testDSNEnv = "GOATHENA_TEST_DSN"

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv(testDSNEnv)
	if dsn == "" {
		t.Skipf("%s not set", testDSNEnv)
	}
	db, err := Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// seedAccount inserts an account and removes it plus its characters and items
// afterwards, so the test leaves no trace in a shared database.
func seedAccount(t *testing.T, db *sql.DB, userID string) Account {
	t.Helper()
	ctx := context.Background()
	acc := Account{UserID: userID, UserPass: "5f4dcc3b5aa765d61d8327deb882cf99", Sex: "M"} //nolint:gosec // the MD5 of "password"
	id, err := Accounts{DB: db}.Create(ctx, acc)
	if err != nil {
		t.Fatalf("Create account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec("DELETE FROM inventory WHERE char_id IN (SELECT char_id FROM `char` WHERE account_id = ?)", id)
		_, _ = db.Exec("DELETE FROM `char` WHERE account_id = ?", id)
		_, _ = db.Exec("DELETE FROM login WHERE account_id = ?", id)
	})
	acc.AccountID = id
	return acc
}

func TestAccountsRoundTrip(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	acc := seedAccount(t, db, "goathena_test_account")

	got, err := Accounts{DB: db}.ByUserID(ctx, "goathena_test_account")
	if err != nil {
		t.Fatalf("ByUserID: %v", err)
	}
	if got.AccountID != acc.AccountID || got.UserPass != acc.UserPass || got.Sex != "M" {
		t.Fatalf("ByUserID = %+v, want account %d", got, acc.AccountID)
	}

	if err := (Accounts{DB: db}).TouchLogin(ctx, acc.AccountID, "10.1.2.3"); err != nil {
		t.Fatalf("TouchLogin: %v", err)
	}
	got, err = Accounts{DB: db}.ByUserID(ctx, "goathena_test_account")
	if err != nil {
		t.Fatal(err)
	}
	if got.LoginCount != 1 || got.LastIP != "10.1.2.3" {
		t.Fatalf("after TouchLogin: count=%d ip=%q", got.LoginCount, got.LastIP)
	}

	// The token column is UNIQUE, so clearing must write NULL, not "".
	if err := (Accounts{DB: db}).SetWebAuthToken(ctx, acc.AccountID, "tok123"); err != nil {
		t.Fatalf("SetWebAuthToken: %v", err)
	}
	if err := (Accounts{DB: db}).SetWebAuthToken(ctx, acc.AccountID, ""); err != nil {
		t.Fatalf("clear token: %v", err)
	}
	var token sql.NullString
	if err := db.QueryRow("SELECT web_auth_token FROM login WHERE account_id = ?", acc.AccountID).Scan(&token); err != nil {
		t.Fatal(err)
	}
	if token.Valid {
		t.Fatalf("token = %q after clear, want NULL", token.String)
	}
}

func TestAccountsNotFound(t *testing.T) {
	db := testDB(t)
	_, err := Accounts{DB: db}.ByUserID(context.Background(), "no_such_account_goathena")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

//nolint:gocyclo // one assertion per field; splitting hides the layout
func TestCharactersRoundTrip(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	acc := seedAccount(t, db, "goathena_test_chars")
	chars := Characters{DB: db}

	ch := Character{
		AccountID: acc.AccountID, Slot: 0, Name: "GoathenaTest", Class: 0,
		Hair: 1, HairColor: 0, ClothesColor: 0, Body: 0,
		HP: 40, MaxHP: 40, SP: 11, MaxSP: 11,
		LastMap: "prontera", LastX: 53, LastY: 111,
		SaveMap: "prontera", SaveX: 53, SaveY: 111, Sex: "M",
	}
	id, err := chars.Create(ctx, ch)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := chars.ByID(ctx, id)
	if err != nil {
		t.Fatalf("ByID: %v", err)
	}
	if got.Name != "GoathenaTest" || got.BaseLevel != 1 || got.HP != 40 || got.LastMap != "prontera" {
		t.Fatalf("ByID = %+v", got)
	}
	if taken, err := chars.NameTaken(ctx, "GoathenaTest"); err != nil || !taken {
		t.Fatalf("NameTaken = %v, %v; want true", taken, err)
	}

	list, err := chars.ListByAccount(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("ListByAccount: %v", err)
	}
	if len(list) != 1 || list[0].CharID != id {
		t.Fatalf("list = %+v", list)
	}
	if _, err := chars.BySlot(ctx, acc.AccountID, 0); err != nil {
		t.Fatalf("BySlot: %v", err)
	}

	// Save must round-trip every mutable field, including the reserved-word
	// columns (`int`, `body`).
	got.HP = 17
	got.Int = 9
	got.Body = 2
	got.BaseExp = 1234
	got.Zeny = 5000
	got.LastX = 60
	if err := chars.Save(ctx, got); err != nil {
		t.Fatalf("Save: %v", err)
	}
	after, err := chars.ByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.HP != 17 || after.Int != 9 || after.Body != 2 || after.BaseExp != 1234 ||
		after.Zeny != 5000 || after.LastX != 60 {
		t.Fatalf("after Save = %+v", after)
	}

	// A pending deletion hides the character from the list, which is what the
	// char server's 0x006B response must reflect.
	if err := chars.MarkDeleted(ctx, id, 1700000000); err != nil {
		t.Fatalf("MarkDeleted: %v", err)
	}
	list, err = chars.ListByAccount(ctx, acc.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 0 {
		t.Fatalf("list after delete = %d characters, want 0", len(list))
	}
	// The name stays taken while the row exists.
	if taken, err := chars.NameTaken(ctx, "GoathenaTest"); err != nil || !taken {
		t.Fatalf("NameTaken after delete = %v, %v; want true", taken, err)
	}
}

//nolint:gocyclo // one assertion per field; splitting hides the layout
func TestItemsRoundTrip(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	acc := seedAccount(t, db, "goathena_test_items")
	chars := Characters{DB: db}

	charID, err := chars.Create(ctx, Character{
		AccountID: acc.AccountID, Name: "GoathenaItems", Hair: 1,
		LastMap: "prontera", SaveMap: "prontera", Sex: "F",
	})
	if err != nil {
		t.Fatalf("Create character: %v", err)
	}
	items := Items{DB: db}

	itemID, err := items.InsertInventory(ctx, charID, Item{
		NameID: 501, Amount: 7, Identify: 1, Cards: [4]uint32{4001, 4002, 0, 0},
	})
	if err != nil {
		t.Fatalf("InsertInventory: %v", err)
	}

	inv, err := items.Inventory(ctx, charID)
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	if len(inv) != 1 {
		t.Fatalf("inventory = %d rows, want 1", len(inv))
	}
	if inv[0].NameID != 501 || inv[0].Amount != 7 || inv[0].Cards[0] != 4001 || inv[0].Cards[1] != 4002 {
		t.Fatalf("inventory row = %+v", inv[0])
	}

	if err := items.UpdateAmount(ctx, "inventory", itemID, 3); err != nil {
		t.Fatalf("UpdateAmount: %v", err)
	}
	inv, err = items.Inventory(ctx, charID)
	if err != nil {
		t.Fatal(err)
	}
	if inv[0].Amount != 3 {
		t.Fatalf("amount = %d after update, want 3", inv[0].Amount)
	}

	// Storage keys on account_id, not char_id: the same layout, other owner.
	if _, err := items.InsertStorage(ctx, acc.AccountID, Item{NameID: 909, Amount: 100}); err != nil {
		t.Fatalf("InsertStorage: %v", err)
	}
	storage, err := items.Storage(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("Storage: %v", err)
	}
	if len(storage) != 1 || storage[0].NameID != 909 || storage[0].Amount != 100 {
		t.Fatalf("storage = %+v", storage)
	}
	t.Cleanup(func() { _, _ = db.Exec("DELETE FROM storage WHERE account_id = ?", acc.AccountID) })

	if err := items.Delete(ctx, "inventory", itemID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	inv, err = items.Inventory(ctx, charID)
	if err != nil {
		t.Fatal(err)
	}
	if len(inv) != 0 {
		t.Fatalf("inventory after delete = %d rows", len(inv))
	}

	// The table name is a closed set; anything else is a programming error.
	if err := items.Delete(ctx, "login", 1); err == nil {
		t.Fatal("Delete accepted a non-item table")
	}
}

func TestAccountsByID(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	acc := seedAccount(t, db, "goathena_test_byid")

	got, err := Accounts{DB: db}.ByID(ctx, acc.AccountID)
	if err != nil {
		t.Fatalf("ByID: %v", err)
	}
	if got.AccountID != acc.AccountID || got.UserID != "goathena_test_byid" {
		t.Fatalf("ByID = %+v, want account %d", got, acc.AccountID)
	}

	_, err = Accounts{DB: db}.ByID(ctx, acc.AccountID+999999)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("ByID missing err = %v, want ErrNotFound", err)
	}
}

func TestCharactersSetOnline(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	acc := seedAccount(t, db, "goathena_test_online")
	chars := Characters{DB: db}

	id, err := chars.Create(ctx, Character{
		AccountID: acc.AccountID, Slot: 0, Name: "GoathenaOnline", Hair: 1,
		LastMap: "prontera", SaveMap: "prontera", Sex: "M",
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// The flag is read back with the same column the character server flips on
	// logon and off on logoff.
	for _, want := range []bool{true, false} {
		if err := chars.SetOnline(ctx, id, want); err != nil {
			t.Fatalf("SetOnline(%v): %v", want, err)
		}
		var got uint8
		if err := db.QueryRow("SELECT online FROM `char` WHERE char_id = ?", id).Scan(&got); err != nil {
			t.Fatalf("read online: %v", err)
		}
		if (got == 1) != want {
			t.Fatalf("online = %d after SetOnline(%v), want %v", got, want, want)
		}
	}
}

func TestItemsInventoryWriteHelpers(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	acc := seedAccount(t, db, "goathena_test_invhelp")
	charID, err := Characters{DB: db}.Create(ctx, Character{
		AccountID: acc.AccountID, Name: "GoathenaInvHelpers", Hair: 1,
		LastMap: "prontera", SaveMap: "prontera", Sex: "M",
	})
	if err != nil {
		t.Fatalf("Create character: %v", err)
	}
	items := Items{DB: db}

	id, err := items.InsertInventory(ctx, charID, Item{NameID: 512, Amount: 1})
	if err != nil {
		t.Fatalf("InsertInventory: %v", err)
	}

	if err := items.UpdateInventoryEquip(ctx, id, 393216); err != nil {
		t.Fatalf("UpdateInventoryEquip: %v", err)
	}
	if err := items.UpdateInventoryAmount(ctx, id, 25); err != nil {
		t.Fatalf("UpdateInventoryAmount: %v", err)
	}
	inv, err := items.Inventory(ctx, charID)
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	if len(inv) != 1 {
		t.Fatalf("inventory = %d rows, want 1", len(inv))
	}
	if inv[0].Equip != 393216 || inv[0].Amount != 25 {
		t.Fatalf("row = %+v, want equip 393216 amount 25", inv[0])
	}

	if err := items.DeleteInventory(ctx, id); err != nil {
		t.Fatalf("DeleteInventory: %v", err)
	}
	inv, err = items.Inventory(ctx, charID)
	if err != nil {
		t.Fatalf("Inventory after delete: %v", err)
	}
	if len(inv) != 0 {
		t.Fatalf("inventory after DeleteInventory = %d rows, want 0", len(inv))
	}
}
