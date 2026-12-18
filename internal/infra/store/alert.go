package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"usage_monitor/internal/domain/traffic"
)

const selectAlerts = `
	SELECT alert.id, alert.at, alert.silent, app.id, app.name, app.path
	FROM alert JOIN app ON app.key = alert.app`

// KnownApps returns the ID of every app that has an alert.
func (s *Store) KnownApps(ctx context.Context) ([]traffic.AppID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT app.id FROM alert JOIN app ON app.key = alert.app ORDER BY alert.id`)
	if err != nil {
		return nil, wrap("read known apps", err)
	}
	defer rows.Close()

	var ids []traffic.AppID
	for rows.Next() {
		var id traffic.AppID
		if err := rows.Scan(&id); err != nil {
			return nil, wrap("read known apps", err)
		}
		ids = append(ids, id)
	}
	return ids, wrap("read known apps", rows.Err())
}

// AddAlert saves an alert and returns it as stored: with its ID, and its time in
// UTC milliseconds. An app has one alert. If it already has one, that one is
// returned and nothing changes.
func (s *Store) AddAlert(ctx context.Context, alert traffic.Alert) (traffic.Alert, error) {
	if alert.App.ID == "" {
		return traffic.Alert{}, errors.New("add alert: app without an ID")
	}
	var saved traffic.Alert
	err := s.write(ctx, func(tx *sql.Tx) error {
		find := func() (err error) {
			saved, err = scanAlert(tx.QueryRowContext(ctx, selectAlerts+` WHERE app.id = ?`, string(alert.App.ID)))
			return err
		}
		if err := find(); !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := saveApp(ctx, tx, alert.App); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO alert (app, at, silent) SELECT key, ?, ? FROM app WHERE id = ?`,
			alert.At.UnixMilli(), alert.Silent, string(alert.App.ID)); err != nil {
			return err
		}
		return find()
	})
	if err != nil {
		return traffic.Alert{}, wrap("add alert", err)
	}
	return saved, nil
}

// Alerts returns alerts with an ID above after, newest first, and none when
// limit is below 1.
func (s *Store) Alerts(ctx context.Context, after int64, limit int) ([]traffic.Alert, error) {
	// SQLite would take a negative limit as no limit.
	rows, err := s.db.QueryContext(ctx, selectAlerts+` WHERE alert.id > ? ORDER BY alert.id DESC LIMIT ?`, after, max(limit, 0))
	if err != nil {
		return nil, wrap("read alerts", err)
	}
	defer rows.Close()

	var alerts []traffic.Alert
	for rows.Next() {
		alert, err := scanAlert(rows)
		if err != nil {
			return nil, wrap("read alerts", err)
		}
		alerts = append(alerts, alert)
	}
	return alerts, wrap("read alerts", rows.Err())
}

func scanAlert(row interface{ Scan(...any) error }) (traffic.Alert, error) {
	var alert traffic.Alert
	var at int64
	err := row.Scan(&alert.ID, &at, &alert.Silent, &alert.App.ID, &alert.App.Name, &alert.App.Path)
	alert.At = time.UnixMilli(at).UTC()
	return alert, err
}
