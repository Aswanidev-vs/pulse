package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "github.com/mattn/go-sqlite3" // registers the "sqlite3" database/sql driver
)

// dsnParams are applied to every pooled connection. _txlock=immediate makes
// write transactions take the write lock up front so SQLite's busy timeout
// applies instead of failing later with SQLITE_BUSY on lock upgrade.
const dsnParams = "_foreign_keys=on&_journal_mode=WAL&_busy_timeout=5000&_synchronous=NORMAL&_txlock=immediate"

// Store wraps the SQLite connection pool used by Pulse.
type Store struct {
	db   *sql.DB
	path string
}

// Open creates the database directory if needed, opens the SQLite pool with
// the Pulse PRAGMAs and applies all pending migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("storage: database path is required")
	}
	dsn, err := buildDSN(path)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: open database: %w", err)
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	db.SetConnMaxIdleTime(5 * time.Minute)
	db.SetConnMaxLifetime(time.Hour)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: open database %q: %w", path, err)
	}
	if err := Migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("storage: migrate database: %w", err)
	}
	return &Store{db: db, path: path}, nil
}

// buildDSN turns a filesystem path into a SQLite file: URI carrying the Pulse
// connection parameters. Both Windows (C:\data\pulse.db) and POSIX
// (/data/pulse.db) paths are converted to an absolute forward-slash URI.
func buildDSN(path string) (string, error) {
	if path == ":memory:" {
		// Shared cache keeps every pooled connection on the same in-memory database.
		return "file::memory:?cache=shared&" + dsnParams, nil
	}
	if strings.HasPrefix(path, "file:") {
		sep := "?"
		if strings.Contains(path, "?") {
			sep = "&"
		}
		return path + sep + dsnParams, nil
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("storage: resolve database path %q: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", fmt.Errorf("storage: create database directory: %w", err)
	}

	p := filepath.ToSlash(abs)
	if runtime.GOOS == "windows" && !strings.HasPrefix(p, "/") {
		// A leading slash makes url.URL emit file:///C:/... instead of
		// treating "C:" as a URI authority.
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	return u.String() + "?" + dsnParams, nil
}

// Close closes the underlying connection pool.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// Ping verifies that the database is reachable.
func (s *Store) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

// Path returns the database path this store was opened with.
func (s *Store) Path() string {
	return s.path
}

// queryer is implemented by both *sql.DB and *sql.Tx.
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type rowScanner interface {
	Scan(dest ...any) error
}
