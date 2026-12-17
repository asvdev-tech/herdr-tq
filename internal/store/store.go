package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"go.asvdev.tech/herdr-tq/internal/i18n"
)

// Schema and migrations in order: schema.sql, migration2.sql, migration3.sql…; never edit existing ones.
//
//go:embed *.sql
var sqlFS embed.FS

var migrations = func() []string {
	out := []string{mustRead("schema.sql")}
	for i := 2; ; i++ {
		b, err := sqlFS.ReadFile(fmt.Sprintf("migration%d.sql", i))
		if err != nil {
			return out
		}
		out = append(out, string(b))
	}
}()

func mustRead(name string) string {
	b, err := sqlFS.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// ErrNotFound translates at Error() time: the language is set after package init.
var ErrNotFound error = notFound{}

type notFound struct{}

func (notFound) Error() string { return i18n.T("not found") }

type Store struct {
	db      *sql.DB
	changed string
	Now     func() time.Time
}

func Open(dbPath, changedPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	dsn := "file:" + dbPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, changed: changedPath, Now: func() time.Time { return time.Now().UTC() }}
	if err := retryBusy(s.migrate); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// retryBusy retries while the db is busy: switching a new db to WAL takes an exclusive lock that
// busy_timeout does not cover.
func retryBusy(fn func() error) error {
	var err error
	for range 100 {
		if err = fn(); err == nil || !isBusy(err) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}

func isBusy(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked")
}

func (s *Store) Close() error { return s.db.Close() }

// migrate runs in one write-locked transaction: the board and the CLI may open a new db at once,
// so the schema version is re-read under the lock.
func (s *Store) migrate() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= len(migrations) {
		return nil
	}
	for i := version; i < len(migrations); i++ {
		if _, err := tx.Exec(migrations[i]); err != nil {
			return i18n.Errorf("migration %d: %w", i+1, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(migrations))); err != nil {
		return err
	}
	return tx.Commit()
}

// Write runs fn in a transaction and then touches the marker file the board refreshes on.
func (s *Store) Write(ctx context.Context, fn func(*Tx) error) error {
	if err := s.run(ctx, fn); err != nil {
		return err
	}
	return touch(s.changed, s.Now())
}

func (s *Store) Read(ctx context.Context, fn func(*Tx) error) error { return s.run(ctx, fn) }

func (s *Store) run(ctx context.Context, fn func(*Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(&Tx{tx: tx, ctx: ctx, now: s.Now()}); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func touch(path string, now time.Time) error {
	if path == "" {
		return nil
	}
	if err := os.WriteFile(path, []byte(now.Format(time.RFC3339Nano)+"\n"), 0o644); err != nil {
		return i18n.Errorf("change marker file: %w", err)
	}
	return nil
}

type Tx struct {
	tx  *sql.Tx
	ctx context.Context
	now time.Time
}

func (t *Tx) exec(q string, args ...any) (sql.Result, error) {
	return t.tx.ExecContext(t.ctx, q, args...)
}

func (t *Tx) query(q string, args ...any) (*sql.Rows, error) {
	return t.tx.QueryContext(t.ctx, q, args...)
}

func (t *Tx) queryRow(q string, args ...any) *sql.Row { return t.tx.QueryRowContext(t.ctx, q, args...) }

func fmtTime(v time.Time) string { return v.UTC().Format(time.RFC3339Nano) }

func parseTime(s string) time.Time {
	v, _ := time.Parse(time.RFC3339Nano, s)
	return v
}

func nullTime(v *time.Time) any {
	if v == nil {
		return nil
	}
	return fmtTime(*v)
}

func scanNullTime(ns sql.NullString) *time.Time {
	if !ns.Valid {
		return nil
	}
	v := parseTime(ns.String)
	return &v
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
