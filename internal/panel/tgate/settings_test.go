package tgate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"mikan/internal/logbuf"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// switchReads passes the reads to the database until it is told to fail: then the reads of
// the bot's switch and token are errors, as of a database that went away.
type switchReads struct {
	db.DBTX
	down *sql.DB
	fail atomic.Bool
}

func (r *switchReads) of(args []any) bool {
	return r.fail.Load() && slices.ContainsFunc(args, func(a any) bool { return a == KeyEnabled || a == KeyToken })
}

func (r *switchReads) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	if r.of(args) {
		return r.down.QueryRowContext(ctx, q, args...)
	}
	return r.DBTX.QueryRowContext(ctx, q, args...)
}

func (r *switchReads) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	if r.of(args) {
		return r.down.QueryContext(ctx, q, args...)
	}
	return r.DBTX.QueryContext(ctx, q, args...)
}

// downDB is a database no connection reaches.
type downDB struct{}

func (downDB) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("the database is down")
}
func (downDB) Driver() driver.Driver { return nil }

// A read of the bot's switch that fails says nothing of the admin's choice: the running bot
// keeps running, and the log says why nothing changed.
func TestBotStaysAsItIsWhenItsSettingsAreNotRead(t *testing.T) {
	logs := logbuf.New(100)
	var reads *switchReads
	e := setup(t, func(e *env, d *Deps) {
		reads = &switchReads{DBTX: e.st.DB, down: sql.OpenDB(downDB{})}
		d.Settings = settings.New(db.New(reads))
		d.Log = slog.New(logs.Handler(nil))
	})
	reads.fail.Store(true)
	e.gate.Reload()
	until(t, "the log says the settings were not read", func() bool {
		return slices.ContainsFunc(logs.Tail(0), func(l logbuf.Entry) bool { return strings.Contains(l.Text, "telegram: the bot's settings not read") })
	})
	if s := e.gate.Status(); !s.Running || s.Error != "" {
		t.Fatalf("a failed read changed the bot: %+v", s)
	}
}
