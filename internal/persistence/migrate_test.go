package persistence

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestLoadMigrationsOrdersByVersion(t *testing.T) {
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations: %v", err)
	}
	if len(migs) == 0 {
		t.Fatal("no embedded migrations")
	}
	for i := 1; i < len(migs); i++ {
		if migs[i-1].Version >= migs[i].Version {
			t.Fatalf("migrations out of order: %d then %d", migs[i-1].Version, migs[i].Version)
		}
	}
	if migs[0].Version != 1 {
		t.Fatalf("first version = %d, want 1", migs[0].Version)
	}
}

func TestLegacySchemaHasNoSeedRows(t *testing.T) {
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migs {
		for _, stmt := range splitStatements(m.SQL) {
			upper := strings.ToUpper(stmt)
			if strings.HasPrefix(upper, "INSERT") || strings.HasPrefix(upper, "DELETE") ||
				strings.HasPrefix(upper, "DROP") || strings.HasPrefix(upper, "ALTER") {
				t.Fatalf("migration %d contains a non-schema statement: %.60s", m.Version, stmt)
			}
		}
	}
}

func TestLegacySchemaCreatesEveryTable(t *testing.T) {
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatal(err)
	}
	stmts := splitStatements(migs[0].SQL)
	if len(stmts) != 57 {
		t.Fatalf("0001 has %d statements, want 57 (one per main.sql table)", len(stmts))
	}
	for _, stmt := range stmts {
		if !strings.HasPrefix(stmt, "CREATE TABLE IF NOT EXISTS `") {
			t.Fatalf("unexpected statement: %.60s", stmt)
		}
	}
	// The tables v1 writes must be present with their real names.
	joined := strings.Join(stmts, "\n")
	for _, want := range []string{"`login`", "`char`", "`inventory`", "`storage`", "`skill`", "`memo`"} {
		if !strings.Contains(joined, "CREATE TABLE IF NOT EXISTS "+want+" (") {
			t.Fatalf("schema is missing table %s", want)
		}
	}
}

func TestSplitStatementsKeepsSemanticSemicolons(t *testing.T) {
	sql := "-- comment\nCREATE TABLE a (\n  x int\n);\n\nCREATE TABLE b (\n  y int\n);\n"
	got := splitStatements(sql)
	if len(got) != 2 {
		t.Fatalf("got %d statements, want 2: %q", len(got), got)
	}
	if strings.Contains(got[0], "--") {
		t.Fatal("comments must be stripped")
	}
	if !strings.HasPrefix(got[1], "CREATE TABLE b") {
		t.Fatalf("second statement = %q", got[1])
	}
}

// TestMigratorUpIdempotent is the shared-database contract for Up: every
// embedded version is already finished, so a second Up must find nothing to
// do. Only the already-migrated path is exercised here; the mutating write
// path in apply is deliberately left to a fresh database, never this shared one.
func TestMigratorUpIdempotent(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	m := Migrator{DB: db}

	if err := m.Up(ctx); err != nil {
		t.Fatalf("Up (first run): %v", err)
	}
	if err := m.Up(ctx); err != nil {
		t.Fatalf("Up (second run): %v", err)
	}

	applied, err := m.appliedVersions(ctx)
	if err != nil {
		t.Fatalf("appliedVersions: %v", err)
	}
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations: %v", err)
	}
	if len(applied) != len(migs) {
		t.Fatalf("appliedVersions = %d versions, want %d", len(applied), len(migs))
	}
	for _, mig := range migs {
		if !applied[mig.Version] {
			t.Fatalf("version %d (%s) is not recorded as applied", mig.Version, mig.Name)
		}
	}
}

// TestMigratorVersionReportsLatest is Version on the live schema: it must be
// the highest embedded version and stable across calls.
func TestMigratorVersionReportsLatest(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	m := Migrator{DB: db}
	migs, err := LoadMigrations()
	if err != nil {
		t.Fatalf("LoadMigrations: %v", err)
	}
	want := migs[len(migs)-1].Version

	v, err := m.Version(ctx)
	if err != nil {
		t.Fatalf("Version: %v", err)
	}
	if v != want {
		t.Fatalf("Version = %d, want %d", v, want)
	}
	v2, err := m.Version(ctx)
	if err != nil {
		t.Fatalf("Version (second): %v", err)
	}
	if v2 != v {
		t.Fatalf("Version changed between calls: %d then %d", v, v2)
	}
}

// TestMigratorAppliedVersionsRejectsDirtyRow covers the dirty-migration guard
// with a row this test inserts and removes itself: a version recorded as
// started but never finished must fail Up loudly rather than guess the schema.
// The version number is chosen beyond every embedded version, so no real
// migration can collide with it, and cleanup always runs.
func TestMigratorAppliedVersionsRejectsDirtyRow(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	const dirtyVersion = 9999
	if _, err := db.ExecContext(ctx,
		"INSERT INTO goathena_schema_migrations (version, name, started_at) VALUES (?, ?, NOW())",
		dirtyVersion, "goathena_dirty_test"); err != nil {
		t.Fatalf("seed dirty row: %v", err)
	}
	t.Cleanup(func() {
		_, err := db.Exec("DELETE FROM goathena_schema_migrations WHERE version = ?", dirtyVersion)
		if err != nil {
			t.Errorf("cleanup dirty row: %v", err)
		}
	})

	m := Migrator{DB: db}
	if _, err := m.appliedVersions(ctx); !errors.Is(err, ErrDirtyMigration) {
		t.Fatalf("appliedVersions err = %v, want ErrDirtyMigration", err)
	}
	if err := m.Up(ctx); !errors.Is(err, ErrDirtyMigration) {
		t.Fatalf("Up err = %v, want ErrDirtyMigration", err)
	}
}
