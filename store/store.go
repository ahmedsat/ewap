// Package store is ewap's persistence layer. One SQLite file holds the
// whatsmeow session tables and ewap's own chat/message history.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	_ "github.com/mattn/go-sqlite3" // SQLite driver
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"

	"github.com/ahmedsat/ewap/internal/whatslog"
)

// ErrClosed is returned by store methods after Close.
var ErrClosed = errors.New("ewap: store is closed")

// SQLStore is the single persistence object. It owns the database handle and
// the whatsmeow device container.
type SQLStore struct {
	db        *sql.DB
	container *sqlstore.Container
	path      string
	log       *slog.Logger

	closeOnce sync.Once
	closed    atomic.Bool
}

// OpenSQLite opens (creating if needed) the SQLite database at path and runs
// both whatsmeow's migrations and ewap's. The special path ":memory:" creates
// a private in-memory database.
func OpenSQLite(ctx context.Context, path string, logger *slog.Logger) (*SQLStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("ewap: empty database path")
	}
	if logger == nil {
		logger = slog.Default()
	}

	dsn, memory, err := dataSourceName(path)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, fmt.Errorf("ewap: open database: %w", err)
	}
	if memory {
		// A shared-cache in-memory database only works while one connection
		// keeps it alive; a single connection also avoids pool surprises.
		db.SetMaxOpenConns(1)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ewap: connect to database: %w", err)
	}

	var log waLog.Logger = whatslog.New(logger)
	container := sqlstore.NewWithDB(db, "sqlite3", log)
	if err := container.Upgrade(ctx); err != nil {
		_ = container.Close()
		return nil, fmt.Errorf("ewap: migrate whatsmeow schema: %w", err)
	}
	if err := migrate(ctx, db); err != nil {
		_ = container.Close()
		return nil, err
	}

	return &SQLStore{
		db:        db,
		container: container,
		path:      path,
		log:       logger,
	}, nil
}

// Close closes the database. It is safe to call more than once.
func (s *SQLStore) Close() error {
	var err error
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		err = s.container.Close()
	})
	return err
}

// Path returns the path passed to OpenSQLite.
func (s *SQLStore) Path() string { return s.path }

// DB exposes the raw database handle for advanced use. Callers must not close
// it; Close owns the lifecycle.
func (s *SQLStore) DB() *sql.DB { return s.db }

// Container exposes whatsmeow's device container for advanced use.
func (s *SQLStore) Container() *sqlstore.Container { return s.container }

// Logger returns the logger this store was opened with.
func (s *SQLStore) Logger() *slog.Logger { return s.log }

func (s *SQLStore) checkOpen() error {
	if s.closed.Load() {
		return ErrClosed
	}
	return nil
}

func dataSourceName(path string) (dsn string, memory bool, err error) {
	if path == ":memory:" {
		name := fmt.Sprintf("ewap-mem-%d-%d", os.Getpid(), memorySeq.Add(1))
		return "file:" + name + "?mode=memory&cache=shared&_foreign_keys=on&_busy_timeout=5000", true, nil
	}

	abs, err := filepath.Abs(path)
	if err != nil {
		return "", false, fmt.Errorf("ewap: resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", false, fmt.Errorf("ewap: create database directory: %w", err)
	}
	// Create the file ourselves so its permissions do not depend on umask.
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return "", false, fmt.Errorf("ewap: create database file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", false, fmt.Errorf("ewap: create database file: %w", err)
	}

	u := url.URL{Scheme: "file", Path: abs}
	q := u.Query()
	q.Set("_foreign_keys", "on")
	q.Set("_busy_timeout", "5000")
	q.Set("_journal_mode", "WAL")
	u.RawQuery = q.Encode()
	return u.String(), false, nil
}

var memorySeq atomic.Uint64

func migrate(ctx context.Context, db *sql.DB) error {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("ewap: read schema version: %w", err)
	}
	if version >= schemaVersion {
		return nil
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("ewap: begin migration: %w", err)
	}
	for _, stmt := range splitStatements(schemaSQL) {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("ewap: migrate schema: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("ewap: record schema version: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("ewap: commit migration: %w", err)
	}
	return nil
}

func splitStatements(script string) []string {
	parts := strings.Split(script, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if stmt := strings.TrimSpace(part); stmt != "" {
			out = append(out, stmt)
		}
	}
	return out
}
