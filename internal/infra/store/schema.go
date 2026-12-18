package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// migrations[i] upgrades a database from version i to i+1. Never change an entry
// that has been released, only add new ones.
//
// The tables are STRICT because SQLite otherwise turns a sum that is too large
// into a rounded floating-point number without an error.
var migrations = []string{
	`
	CREATE TABLE meta (
		key   TEXT PRIMARY KEY,
		value INTEGER NOT NULL
	) STRICT, WITHOUT ROWID;

	-- Minutes before this time may have been deleted. See usageRows.
	INSERT INTO meta (key, value) VALUES ('minutes_from', 0);

	CREATE TABLE app (
		key  INTEGER PRIMARY KEY,
		id   TEXT NOT NULL UNIQUE,
		name TEXT NOT NULL,
		path TEXT NOT NULL
	) STRICT;

	-- Start times are Unix seconds. Every byte is in both tables.
	CREATE TABLE usage_minute (
		minute   INTEGER NOT NULL,
		app      INTEGER NOT NULL REFERENCES app (key),
		received INTEGER NOT NULL,
		sent     INTEGER NOT NULL,
		PRIMARY KEY (minute, app)
	) STRICT, WITHOUT ROWID;

	CREATE TABLE usage_hour (
		hour     INTEGER NOT NULL,
		app      INTEGER NOT NULL REFERENCES app (key),
		received INTEGER NOT NULL,
		sent     INTEGER NOT NULL,
		PRIMARY KEY (hour, app)
	) STRICT, WITHOUT ROWID;

	-- AUTOINCREMENT: an ID is never used again. Times are Unix milliseconds.
	CREATE TABLE alert (
		id     INTEGER PRIMARY KEY AUTOINCREMENT,
		app    INTEGER NOT NULL UNIQUE REFERENCES app (key),
		at     INTEGER NOT NULL,
		silent INTEGER NOT NULL
	) STRICT;
	`,
}

func (s *Store) migrate(ctx context.Context, now time.Time) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return err
		}
		if version > len(migrations) {
			return fmt.Errorf("the database was made by a newer version of this program (schema %d, this program knows %d)", version, len(migrations))
		}
		for ; version < len(migrations); version++ {
			if _, err := tx.ExecContext(ctx, migrations[version]); err != nil {
				return fmt.Errorf("upgrade from schema %d: %w", version, err)
			}
			// PRAGMA does not take parameters.
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, version+1)); err != nil {
				return fmt.Errorf("upgrade from schema %d: %w", version, err)
			}
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO meta (key, value) VALUES ('installed_at', ?) ON CONFLICT DO NOTHING`, now.UnixMilli())
		return err
	})
}
