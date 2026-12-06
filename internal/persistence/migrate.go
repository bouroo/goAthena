// Package persistence owns the MariaDB schema and the repositories over
// rAthena's legacy tables. Legacy tables are read and written exactly as the
// fork defines them; anything this server needs beyond that is additive and
// prefixed goathena_.
package persistence

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	_ "github.com/go-sql-driver/mysql" // registers the "mysql" driver
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrDirtyMigration means a migration ran on a previous attempt but this
// server never recorded it as applied, so the schema state is unknown.
var ErrDirtyMigration = errors.New("persistence: migration recorded as started but not finished")

// Open opens the MariaDB connection pool.
func Open(ctx context.Context, dsn string) (*sql.DB, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, fmt.Errorf("persistence: open: %w", err)
	}
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(25)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("persistence: ping: %w", err)
	}
	return db, nil
}

// Migration is one versioned schema step.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// LoadMigrations returns every embedded migration in version order.
func LoadMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	out := make([]Migration, 0, len(names))
	for _, name := range names {
		version, rest, ok := strings.Cut(strings.TrimSuffix(name, ".sql"), "_")
		if !ok {
			return nil, fmt.Errorf("persistence: migration %q lacks a NNNN_name prefix", name)
		}
		v := 0
		for _, c := range version {
			if c < '0' || c > '9' {
				return nil, fmt.Errorf("persistence: migration %q has a non-numeric version", name)
			}
			v = v*10 + int(c-'0')
		}
		body, err := migrations.ReadFile("migrations/" + name)
		if err != nil {
			return nil, err
		}
		out = append(out, Migration{Version: v, Name: rest, SQL: string(body)})
	}
	return out, nil
}

// Migrator applies embedded migrations to one database, forward only. It is
// the only writer of schema; every role assumes the schema exists.
type Migrator struct {
	DB  *sql.DB
	Log interface {
		Info(string, ...any)
	}
}

const migrationsTable = `CREATE TABLE IF NOT EXISTS goathena_schema_migrations (
  version     INT          NOT NULL,
  name        VARCHAR(190) NOT NULL,
  started_at  DATETIME     NOT NULL,
  finished_at DATETIME     NULL,
  PRIMARY KEY (version)
) ENGINE=InnoDB`

// Up applies every migration whose version is not yet recorded as finished.
func (m *Migrator) Up(ctx context.Context) error {
	if _, err := m.DB.ExecContext(ctx, migrationsTable); err != nil {
		return fmt.Errorf("persistence: create migration table: %w", err)
	}
	applied, err := m.appliedVersions(ctx)
	if err != nil {
		return err
	}
	migrationsList, err := LoadMigrations()
	if err != nil {
		return err
	}

	for _, mig := range migrationsList {
		if applied[mig.Version] {
			continue
		}
		if err := m.apply(ctx, mig); err != nil {
			return err
		}
		if m.Log != nil {
			m.Log.Info("migration applied", "version", mig.Version, "name", mig.Name)
		}
	}
	return nil
}

// Version reports the highest finished migration version, or 0 for an empty
// database.
func (m *Migrator) Version(ctx context.Context) (int, error) {
	if _, err := m.DB.ExecContext(ctx, migrationsTable); err != nil {
		return 0, fmt.Errorf("persistence: create migration table: %w", err)
	}
	var v sql.NullInt64
	err := m.DB.QueryRowContext(ctx,
		`SELECT MAX(version) FROM goathena_schema_migrations WHERE finished_at IS NOT NULL`).Scan(&v)
	if err != nil {
		return 0, err
	}
	return int(v.Int64), nil
}

// appliedVersions is the set of versions with a recorded finish. A version
// recorded as started but never finished is a hard error: the previous attempt
// may have left a half-applied schema, and guessing is worse than stopping.
func (m *Migrator) appliedVersions(ctx context.Context) (map[int]bool, error) {
	rows, err := m.DB.QueryContext(ctx,
		`SELECT version, finished_at FROM goathena_schema_migrations`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	applied := make(map[int]bool)
	for rows.Next() {
		var v int
		var finished sql.NullTime
		if err := rows.Scan(&v, &finished); err != nil {
			return nil, err
		}
		if !finished.Valid {
			return nil, fmt.Errorf("%w: version %d", ErrDirtyMigration, v)
		}
		applied[v] = true
	}
	return applied, rows.Err()
}

// apply runs one migration as a single transaction where the engine allows it.
// MySQL DDL is not transactional, so the progress row is the record: it is
// written before the DDL and marked finished after, and an unfinished row is
// what makes a partial apply visible instead of silent.
func (m *Migrator) apply(ctx context.Context, mig Migration) error {
	if _, err := m.DB.ExecContext(ctx,
		`INSERT INTO goathena_schema_migrations (version, name, started_at) VALUES (?, ?, NOW())`,
		mig.Version, mig.Name); err != nil {
		return fmt.Errorf("persistence: record migration %d: %w", mig.Version, err)
	}

	for _, stmt := range splitStatements(mig.SQL) {
		if _, err := m.DB.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("persistence: migration %d (%s): %w", mig.Version, mig.Name, err)
		}
	}

	if _, err := m.DB.ExecContext(ctx,
		`UPDATE goathena_schema_migrations SET finished_at = NOW() WHERE version = ?`,
		mig.Version); err != nil {
		return fmt.Errorf("persistence: finish migration %d: %w", mig.Version, err)
	}
	return nil
}

// splitStatements cuts a migration's SQL into executable statements, dropping
// comments and blank lines. Every embedded table definition is a single
// statement with no inner semicolons, so splitting on ";" is exact.
func splitStatements(sqlText string) []string {
	var out []string
	var b strings.Builder
	for _, line := range strings.Split(sqlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			stmt := strings.TrimSpace(b.String())
			out = append(out, strings.TrimSuffix(stmt, ";"))
			b.Reset()
		}
	}
	if rest := strings.TrimSpace(b.String()); rest != "" {
		out = append(out, rest)
	}
	return out
}
