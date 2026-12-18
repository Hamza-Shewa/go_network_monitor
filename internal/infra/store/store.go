// Package store keeps traffic history and alerts in an SQLite file.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	apptraffic "usage_monitor/internal/app/traffic"
)

// ErrDamaged means the file is not a readable database. Open only reads the
// start of the file, so damage further in shows up as ErrDamaged from the method
// that meets it. The store never repairs or deletes the file.
var ErrDamaged = errors.New("history database is damaged")

// options are part of the connection string because most of them belong to a
// connection, not to the file, and the pool opens connections whenever it likes.
// Write transactions take the write lock at once (_txlock), so that two of them
// wait for each other instead of failing halfway.
const options = "?_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=1&_txlock=immediate&_dqs=0&_error_rc=1"

// maxConnections is one writer and a few readers.
const maxConnections = 4

// Store is safe for use by several goroutines.
type Store struct {
	db *sql.DB
}

var _ apptraffic.Store = (*Store)(nil)

// Open opens the database at path, creating or upgrading it when needed. Its
// folder must exist. now is only used to note when a new store was created.
func Open(ctx context.Context, path string, now func() time.Time) (*Store, error) {
	// The driver would cut the name at the question mark and open another file.
	if strings.Contains(path, "?") {
		return nil, fmt.Errorf("open history: path %q must not contain a question mark", path)
	}
	db, err := sql.Open("sqlite", path+options)
	if err != nil {
		return nil, fmt.Errorf("open history: %w", err)
	}
	db.SetMaxOpenConns(maxConnections)
	db.SetMaxIdleConns(maxConnections)

	s := &Store{db: db}
	if err := s.migrate(ctx, now()); err != nil {
		db.Close()
		return nil, wrap("open history", err)
	}
	return s, nil
}

func (s *Store) Close() error {
	return wrap("close history", s.db.Close())
}

// InstalledAt returns when this store was first created.
func (s *Store) InstalledAt(ctx context.Context) (time.Time, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'installed_at'`).Scan(&at)
	if err != nil {
		return time.Time{}, wrap("read install time", err)
	}
	return time.UnixMilli(at).UTC(), nil
}

// write runs fn in a transaction, which is undone when fn fails.
func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // does nothing after a commit
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// wrap says what failed and marks errors caused by a damaged file.
func wrap(action string, err error) error {
	if err == nil {
		return nil
	}
	var failure *sqlite.Error
	if errors.As(err, &failure) {
		switch failure.Code() & 0xff { // the rest of the code is detail
		case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
			return fmt.Errorf("%s: %w: %w", action, ErrDamaged, err)
		}
	}
	return fmt.Errorf("%s: %w", action, err)
}
