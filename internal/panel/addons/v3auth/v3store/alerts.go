package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Alert is what an addon told the admin (§8.8). Text is the addon's own: plain, without control and
// hidden characters, and whoever shows it says whose it is and escapes it.
type Alert struct {
	ID    int64
	Level string
	Text  string
	At    time.Time
	// SeenAt is when the admin saw it, zero for one he did not.
	SeenAt time.Time
}

// AddAlert keeps an alert of iid at at, in place of its oldest once there are 200.
// v3auth.ErrNotFound: the installation is removed.
func AddAlert(ctx context.Context, q *db.Queries, iid, level, text string, at time.Time) error {
	n, err := q.AddAddonAlert(ctx, db.AddAddonAlertParams{Iid: iid, Level: level, Text: text, At: at.Unix()})
	if err != nil {
		return fmt.Errorf("v3store: keep an alert of %q: %w", iid, err)
	}
	if n == 0 {
		return v3auth.ErrNotFound
	}
	return nil
}

// Alerts are the alerts of iid, the latest first, and whether they go to the admin's channels.
func Alerts(ctx context.Context, q *db.Queries, iid string) (alerts []Alert, out bool, err error) {
	if out, err = alertsOut(ctx, q, iid); err != nil {
		return nil, false, err
	}
	rows, err := q.ListAddonAlerts(ctx, iid)
	if err != nil {
		return nil, false, fmt.Errorf("v3store: the alerts of %q: %w", iid, err)
	}
	alerts = make([]Alert, len(rows))
	for i, row := range rows {
		alerts[i] = Alert{ID: row.ID, Level: row.Level, Text: row.Text, At: time.Unix(row.At, 0)}
		if row.SeenAt.Valid {
			alerts[i].SeenAt = time.Unix(row.SeenAt.Int64, 0)
		}
	}
	return alerts, out, nil
}

func alertsOut(ctx context.Context, q *db.Queries, iid string) (bool, error) {
	out, err := q.GetAddonAlertsOut(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, v3auth.ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("v3store: where the alerts of %q go: %w", iid, err)
	}
	return out, nil
}

// SetAlertsOut lets the alerts of iid into the admin's channels or keeps them in the panel, those that
// wait to go too, with a line of the journal for a change. q is of a transaction that reads what is
// committed (store.TxRC): an alert that comes meanwhile is held to the new choice or stops waiting.
func SetAlertsOut(ctx context.Context, q *db.Queries, iid string, out bool, by int64, now time.Time) error {
	if _, err := alertsOut(ctx, q, iid); err != nil {
		return err
	}
	changed, err := q.SetAddonAlertsOut(ctx, db.SetAddonAlertsOutParams{Iid: iid, AlertsOut: out})
	if err != nil {
		return fmt.Errorf("v3store: set where the alerts of %q go: %w", iid, err)
	}
	if changed == 0 {
		return nil
	}
	if !out {
		if err := q.DropWaitingAddonAlerts(ctx, iid); err != nil {
			return fmt.Errorf("v3store: keep the alerts of %q in the panel: %w", iid, err)
		}
	}
	return writeAudit(ctx, q, now, by, "addon.alerts_out", iid, map[string]any{"out": out})
}
