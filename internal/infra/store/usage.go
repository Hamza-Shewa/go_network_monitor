package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"usage_monitor/internal/domain/traffic"
)

const (
	// keepMinutes is at least how long traffic per minute is kept.
	keepMinutes = 7 * 24 * time.Hour
	// keepHours is how long traffic per hour is kept: two years.
	keepHours = 2 * 365 * 24 * time.Hour

	minStep   = time.Minute
	maxPoints = 5000
)

// usageRows selects the traffic in [?1, ?2) (Unix seconds), each byte once.
//
// Every byte is in both tables, so one point in time, minutes_from, decides
// which table answers: hours before it, minutes from it on. It is always a whole
// hour, so no hour is split between the two. Prune moves it in the same
// transaction that deletes the minutes before it, and each query reads it in the
// same statement as the data, so a query can never look for minutes that are
// gone.
//
// A row belongs to the range that contains its start. For hours this means that
// when ?1 or ?2 falls inside an hour, that whole hour counts if it starts in the
// range and not at all if it starts before it. Ranges that touch therefore never
// count an hour twice or lose one.
const usageRows = `
	SELECT hour AS start, app, received, sent FROM usage_hour
	WHERE hour >= ?1 AND hour < min(?2, (SELECT value FROM meta WHERE key = 'minutes_from'))
	UNION ALL
	SELECT minute, app, received, sent FROM usage_minute
	WHERE minute >= max(?1, (SELECT value FROM meta WHERE key = 'minutes_from')) AND minute < ?2`

// Record adds usage to the minute that starts at minute. Recording the same
// minute again adds to it. It is all or nothing.
func (s *Store) Record(ctx context.Context, minute time.Time, usage []traffic.Usage) error {
	var rows []traffic.Usage
	for _, u := range usage {
		if u.Received == 0 && u.Sent == 0 {
			continue
		}
		if u.App.ID == "" {
			return errors.New("record usage: app without an ID")
		}
		if u.Received > math.MaxInt64 || u.Sent > math.MaxInt64 {
			return fmt.Errorf("record usage: %s: amount is too large to store", u.App.ID)
		}
		rows = append(rows, u)
	}
	if len(rows) == 0 {
		return nil
	}

	err := s.write(ctx, func(tx *sql.Tx) error {
		for _, u := range rows {
			if err := saveApp(ctx, tx, u.App); err != nil {
				return err
			}
		}
		// Truncate counts from a whole UTC hour, so these are UTC minutes and
		// hours.
		if err := addUsage(ctx, tx, `
			INSERT INTO usage_minute (minute, app, received, sent)
			SELECT ?1, key, ?3, ?4 FROM app WHERE id = ?2
			ON CONFLICT DO UPDATE SET received = received + excluded.received, sent = sent + excluded.sent`,
			minute.Truncate(time.Minute), rows); err != nil {
			return err
		}
		return addUsage(ctx, tx, `
			INSERT INTO usage_hour (hour, app, received, sent)
			SELECT ?1, key, ?3, ?4 FROM app WHERE id = ?2
			ON CONFLICT DO UPDATE SET received = received + excluded.received, sent = sent + excluded.sent`,
			minute.Truncate(time.Hour), rows)
	})
	return wrap("record usage", err)
}

func addUsage(ctx context.Context, tx *sql.Tx, query string, start time.Time, rows []traffic.Usage) error {
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, u := range rows {
		if _, err := stmt.ExecContext(ctx, start.Unix(), string(u.App.ID), int64(u.Received), int64(u.Sent)); err != nil {
			return err
		}
	}
	return nil
}

// saveApp adds the app, or updates its name and path when they changed.
func saveApp(ctx context.Context, tx *sql.Tx, app traffic.App) error {
	_, err := tx.ExecContext(ctx, `
		INSERT INTO app (id, name, path) VALUES (?, ?, ?)
		ON CONFLICT DO UPDATE SET name = excluded.name, path = excluded.path
		WHERE name <> excluded.name OR path <> excluded.path`,
		string(app.ID), app.Name, app.Path)
	return err
}

// UsageByApp returns the totals per app in [from, to), largest first. For time
// so old that only hours are left, see usageRows.
func (s *Store) UsageByApp(ctx context.Context, from, to time.Time) ([]traffic.Usage, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT app.id, app.name, app.path, total.received, total.sent
		FROM (
			SELECT app, sum(received) AS received, sum(sent) AS sent
			FROM (`+usageRows+`) GROUP BY app
		) AS total
		JOIN app ON app.key = total.app
		ORDER BY total.received + total.sent DESC, app.id`,
		ceilSecond(from), ceilSecond(to))
	if err != nil {
		return nil, wrap("read usage by app", err)
	}
	defer rows.Close()

	var usage []traffic.Usage
	for rows.Next() {
		var u traffic.Usage
		if err := rows.Scan(&u.App.ID, &u.App.Name, &u.App.Path, &u.Received, &u.Sent); err != nil {
			return nil, wrap("read usage by app", err)
		}
		usage = append(usage, u)
	}
	return usage, wrap("read usage by app", rows.Err())
}

// Series returns one point for each step in [from, to), including empty ones.
// The first starts exactly at from; the last may be cut short by to. An empty
// app means all apps together.
//
// The points add up to what UsageByApp returns for the same range. Where only
// hours are left, the traffic of a whole hour is in the step that contains the
// start of that hour, so with steps shorter than an hour the others are empty.
func (s *Store) Series(ctx context.Context, from, to time.Time, step time.Duration, app traffic.AppID) ([]traffic.Point, error) {
	count, err := countPoints(from, to, step)
	if err != nil {
		return nil, fmt.Errorf("read series: %w", err)
	}

	// Row starts and steps are whole seconds, so counting from the first whole
	// second in the range gives the right step even when from has a fraction.
	rows, err := s.db.QueryContext(ctx, `
		SELECT (start - ?1) / ?3 AS step, sum(received), sum(sent)
		FROM (`+usageRows+`)
		WHERE ?4 = '' OR app = (SELECT key FROM app WHERE id = ?4)
		GROUP BY step`,
		ceilSecond(from), ceilSecond(to), int64(step/time.Second), string(app))
	if err != nil {
		return nil, wrap("read series", err)
	}
	defer rows.Close()

	points := make([]traffic.Point, count)
	for i := range points {
		points[i].Start = from.Add(time.Duration(i) * step)
	}
	for rows.Next() {
		var i int
		var b traffic.Bytes
		if err := rows.Scan(&i, &b.Received, &b.Sent); err != nil {
			return nil, wrap("read series", err)
		}
		points[i].Bytes = b
	}
	if err := rows.Err(); err != nil {
		return nil, wrap("read series", err)
	}
	return points, nil
}

func countPoints(from, to time.Time, step time.Duration) (int, error) {
	if step < minStep {
		return 0, fmt.Errorf("step %v is shorter than %v", step, minStep)
	}
	if step%time.Second != 0 {
		return 0, fmt.Errorf("step %v is not a whole number of seconds", step)
	}
	if !to.After(from) {
		return 0, fmt.Errorf("end %v is not after start %v", to, from)
	}
	length := to.Sub(from)
	count := int64(length / step)
	if length%step != 0 {
		count++
	}
	// Sub stops at MaxInt64 for ranges of centuries.
	if count > maxPoints || length == math.MaxInt64 {
		return 0, fmt.Errorf("range from %v to %v in steps of %v has more than %d points", from, to, step, maxPoints)
	}
	return int(count), nil
}

// ceilSecond returns the first whole Unix second that is not before t.
func ceilSecond(t time.Time) int64 {
	if t.Nanosecond() > 0 {
		return t.Unix() + 1
	}
	return t.Unix()
}

// Prune deletes minutes and hours that are older than the store keeps, and apps
// that have neither traffic nor an alert left.
func (s *Store) Prune(ctx context.Context, now time.Time) error {
	minutesFrom := now.Add(-keepMinutes).Truncate(time.Hour).Unix()
	hoursFrom := now.Add(-keepHours).Truncate(time.Hour).Unix()

	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := moveMinutesFrom(ctx, tx, minutesFrom); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM usage_minute WHERE minute < ?`, minutesFrom); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM usage_hour WHERE hour < ?`, hoursFrom)
		if err != nil {
			return err
		}
		// An app can only lose its last traffic when hours were deleted, so most
		// runs skip this search.
		if deleted, err := result.RowsAffected(); err != nil || deleted == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `
			DELETE FROM app
			WHERE NOT EXISTS (SELECT 1 FROM alert WHERE alert.app = app.key)
			  AND NOT EXISTS (SELECT 1 FROM usage_hour WHERE usage_hour.app = app.key)`)
		return err
	})
	return wrap("prune history", err)
}

// moveMinutesFrom sets where minute data starts to want, or to a later time if
// minutes after want were already deleted. That happens when the clock was ahead
// during an earlier Prune. The time just after the last traffic before the old
// value is then safe: there is nothing in between to miss. Without this, minutes
// would stay unused until the clock catches up with the old value.
func moveMinutesFrom(ctx context.Context, tx *sql.Tx, want int64) error {
	_, err := tx.ExecContext(ctx, `
		UPDATE meta SET value = max(?1, iif(value <= ?1, ?1,
			(SELECT ifnull(max(hour) + 3600, ?1) FROM usage_hour WHERE hour < meta.value)))
		WHERE key = 'minutes_from' AND value <> ?1`, want)
	return err
}
