package persistence

import (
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
