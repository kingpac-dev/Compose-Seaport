package db

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// DB provides a unified Dual-Mode database handle supporting SQLite WAL and PostgreSQL 16+.
type DB struct {
	Driver string // "sqlite" or "postgres"
	SQL    *sql.DB
	Pool   *pgxpool.Pool // non-nil only in postgres mode (used by river)
}

// Open initializes SQLite WAL or PostgreSQL and applies embedded migrations.
func Open(ctx context.Context, driver, dsn string) (*DB, error) {
	driver = strings.ToLower(strings.TrimSpace(driver))
	switch driver {
	case "", "sqlite":
		if dsn != ":memory:" && !strings.HasPrefix(dsn, "file:") {
			if err := os.MkdirAll(filepath.Dir(dsn), 0o750); err != nil {
				return nil, fmt.Errorf("create sqlite data dir: %w", err)
			}
		}
		sqlDB, err := sql.Open("sqlite", dsn)
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		// SQLite WAL best practices: single writer connection prevents SQLITE_BUSY under contention.
		sqlDB.SetMaxOpenConns(1)
		pragmas := []string{
			"PRAGMA journal_mode=WAL;",
			"PRAGMA synchronous=NORMAL;",
			"PRAGMA busy_timeout=5000;",
			"PRAGMA foreign_keys=ON;",
			"PRAGMA temp_store=MEMORY;",
			"PRAGMA cache_size=-16000;",
		}
		for _, p := range pragmas {
			if _, err := sqlDB.ExecContext(ctx, p); err != nil {
				_ = sqlDB.Close()
				return nil, fmt.Errorf("apply sqlite pragma %q: %w", p, err)
			}
		}
		d := &DB{Driver: "sqlite", SQL: sqlDB}
		if err := d.Migrate(ctx); err != nil {
			_ = sqlDB.Close()
			return nil, err
		}
		return d, nil

	case "postgres", "postgresql":
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			return nil, fmt.Errorf("open pgx pool: %w", err)
		}
		if err := pool.Ping(ctx); err != nil {
			pool.Close()
			return nil, fmt.Errorf("ping postgres: %w", err)
		}
		sqlDB, err := sql.Open("pgx", dsn)
		if err != nil {
			pool.Close()
			return nil, fmt.Errorf("open pgx stdlib sql: %w", err)
		}
		d := &DB{Driver: "postgres", SQL: sqlDB, Pool: pool}
		if err := d.Migrate(ctx); err != nil {
			_ = sqlDB.Close()
			pool.Close()
			return nil, err
		}
		return d, nil

	default:
		return nil, fmt.Errorf("unsupported DB driver %q (want sqlite or postgres)", driver)
	}
}

// Close releases database connections.
func (d *DB) Close() error {
	var err error
	if d.SQL != nil {
		err = d.SQL.Close()
	}
	if d.Pool != nil {
		d.Pool.Close()
	}
	return err
}

// Migrate executes all embedded SQL migration statements idempotently.
func (d *DB) Migrate(ctx context.Context) error {
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		raw, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		sqlText := string(raw)
		if d.Driver == "postgres" {
			sqlText = strings.ReplaceAll(sqlText, "BLOB", "BYTEA")
		}
		stmts := splitSQLStatements(sqlText)
		for _, stmt := range stmts {
			if _, err := d.SQL.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("exec migration %s statement: %w\nSQL: %s", name, err, stmt)
			}
		}
	}
	return nil
}

// Rebind converts '?' positional placeholders into '$1, $2, ...' for PostgreSQL.
func (d *DB) Rebind(query string) string {
	if d.Driver != "postgres" {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	inSingleQuote := false
	for i := 0; i < len(query); i++ {
		ch := query[i]
		if ch == '\'' {
			inSingleQuote = !inSingleQuote
			b.WriteByte(ch)
			continue
		}
		if ch == '?' && !inSingleQuote {
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(idx))
			idx++
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

// Exec executes a query with automatic placeholder rebinding.
func (d *DB) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.SQL.ExecContext(ctx, d.Rebind(query), args...)
}

// Query executes a multi-row query with automatic placeholder rebinding.
func (d *DB) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.SQL.QueryContext(ctx, d.Rebind(query), args...)
}

// QueryRow executes a single-row query with automatic placeholder rebinding.
func (d *DB) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return d.SQL.QueryRowContext(ctx, d.Rebind(query), args...)
}

func splitSQLStatements(sqlText string) []string {
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(sqlText, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		if strings.HasSuffix(trimmed, ";") {
			stmt := strings.TrimSpace(cur.String())
			if stmt != "" {
				out = append(out, stmt)
			}
			cur.Reset()
		}
	}
	if rem := strings.TrimSpace(cur.String()); rem != "" {
		out = append(out, rem)
	}
	return out
}
