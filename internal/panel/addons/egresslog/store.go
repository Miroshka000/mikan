package egresslog

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Store is the journal of what addons send out and their egress budgets, in the panel's database.
type Store struct {
	st        *store.Store
	now       func() time.Time
	exhausted func(ctx context.Context, x Exhaustion)
	closed    func(ctx context.Context, names []egress.ClosedName)
}

func NewStore(st *store.Store, now func() time.Time) *Store { return &Store{st: st, now: now} }

// Exhaustion is a day's budget some installations have used up, by whichever of the two ways out.
type Exhaustion struct {
	IIDs []string
	Day  time.Time // when the day began, in UTC
}

// The names an Exhaustion's budget goes by in addon_budget_use: of its two counters one has the mark
// that the admin was told.
var (
	ExhaustionScope  = scopeProxy
	ExhaustionScopes = []string{scopeProxy, scopeFetch}
)

// OnExhausted sets what is told that a connection of the proxy or a request of net/fetch did not fit in
// the day's budget, each time one did not: whoever tells the admin does so once a day (§4.6). Set it
// before the Store is used.
func (s *Store) OnExhausted(f func(ctx context.Context, x Exhaustion)) { s.exhausted = f }

// tellExhausted tells whoever OnExhausted set of iids and the day that begins at day.
func (s *Store) tellExhausted(ctx context.Context, day int64, iids ...string) {
	if s.exhausted != nil && len(iids) > 0 {
		s.exhausted(ctx, Exhaustion{IIDs: iids, Day: time.Unix(day, 0).UTC()})
	}
}

// OnNamesClosed sets what is told of the names of installations that led to an address no addon may know,
// as the proxy writes them down: once for each file of the spool that has any. Set it before the Store
// is used.
func (s *Store) OnNamesClosed(f func(ctx context.Context, names []egress.ClosedName)) { s.closed = f }

func (s *Store) tellClosed(ctx context.Context, names []egress.ClosedName) {
	if s.closed != nil && len(names) > 0 {
		s.closed(ctx, names)
	}
}

// Fetch is a request of net/fetch as the journal has it.
type Fetch struct {
	// Host is the host as egress.Verdict has it, "" when the request named none by a DNS name, and
	// Mask the mask that let it through, "" for none.
	Host, Mask string
	Port       int
	// Result is why the host's answer did not come; "" is egress.CodeOK: it came, or the addon gave up a
	// request that was on its way.
	Result egress.Code
	// WithSecret says that a secret went with it.
	WithSecret bool
	// Up and Down are what its connection carried, TLS and all.
	Up, Down int64
}

// entry is the row f counts in, in the hour of now.
func (f Fetch) entry(iid string, now time.Time) entry {
	e := entry{Row: egress.Row{IID: iid, Hour: now.Truncate(time.Hour).Unix(), Host: f.Host, Mask: f.Mask, Port: f.Port,
		Result: cmp.Or(f.Result, egress.CodeOK), Conns: 1, Up: f.Up, Down: f.Down}}
	if f.Host == "" {
		e.Row = e.Folded()
	}
	if f.WithSecret {
		e.withSecret = 1
	}
	return e
}

// RecordFetch writes a request of the installation iid that reserved nothing into the journal: one
// that was refused before it went out. One that went out is Settle's.
func (s *Store) RecordFetch(ctx context.Context, iid string, f Fetch) error {
	e := f.entry(iid, s.now())
	if err := s.st.TxRC(ctx, func(q *db.Queries) error { return addFetch(ctx, q, e) }); err != nil {
		return fmt.Errorf("egresslog: a request of %q: %w", iid, err)
	}
	return nil
}

// addFetch adds one row of net/fetch in q's transaction, which holds the installation from here on. One
// that is gone has no journal.
func addFetch(ctx context.Context, q *db.Queries, e entry) error {
	known, err := q.LockAddonEgressInstalls(ctx, []string{e.IID})
	if err != nil || len(known) == 0 {
		return err
	}
	return add(ctx, q, egress.JournalFetch, []entry{e})
}

// add writes rows of kind into the journal in q's transaction, which holds their installations.
func add(ctx context.Context, q *db.Queries, kind string, rows []entry) error {
	if len(rows) == 0 {
		return nil // the usual file between two notes of a long tunnel: it has its bytes alone
	}
	look := db.LookUpAddonEgressHoursParams{Kind: kind, Ok: string(egress.CodeOK)}
	for _, e := range rows {
		look.Iids, look.Hours = append(look.Iids, e.IID), append(look.Hours, e.Hour)
		look.Hosts, look.Ports = append(look.Hosts, e.Host), append(look.Ports, int32(e.Port))
		look.Results = append(look.Results, string(e.Result))
	}
	seen, err := q.LookUpAddonEgressHours(ctx, look)
	if err != nil {
		return err
	}
	log := db.AddAddonEgressLogParams{Kind: kind, Most: countMax}
	for _, e := range fold(rows, seen) {
		log.Iids, log.Hours = append(log.Iids, e.IID), append(log.Hours, e.Hour)
		log.Hosts, log.Ports = append(log.Hosts, e.Host), append(log.Ports, int32(e.Port))
		log.Results, log.Conns = append(log.Results, string(e.Result)), append(log.Conns, e.Conns)
		log.Ups, log.Downs = append(log.Ups, e.Up), append(log.Downs, e.Down)
		log.WithSecrets = append(log.WithSecrets, e.withSecret)
	}
	return q.AddAddonEgressLog(ctx, log)
}

// added is what a file of the spool brought.
type added struct {
	fresh bool // it had not been taken in before
	// unknown is how many rows, readings and closed names were of no installation.
	unknown int
	closed  []egress.ClosedName // those of installations
}

// addFile takes in what the file name of the spool holds, once: a file taken in before adds nothing.
func (s *Store) addFile(ctx context.Context, name string, b egress.Batch) (added, error) {
	at := s.now().Unix()
	var a added
	err := s.st.TxRC(ctx, func(q *db.Queries) error {
		a = added{} // the transaction may run again
		marked, err := q.MarkAddonEgressFile(ctx, db.MarkAddonEgressFileParams{Name: name, At: at})
		if err != nil {
			return err
		}
		if marked == 0 {
			return q.KeepAddonEgressFile(ctx, db.KeepAddonEgressFileParams{Name: name, At: at})
		}
		a.fresh = true
		known, err := q.LockAddonEgressInstalls(ctx, iidsOf(b))
		if err != nil {
			return err
		}
		rows, readings := ofInstalls(b, known)
		for _, c := range b.Closed {
			if slices.Contains(known, c.IID) {
				a.closed = append(a.closed, c)
			}
		}
		a.unknown = len(b.Rows) + len(b.Readings) + len(b.Closed) - len(rows) - len(readings.Iids) - len(a.closed)
		if err := add(ctx, q, egress.JournalProxy, rows); err != nil {
			return err
		}
		if len(readings.Iids) == 0 {
			return nil
		}
		return q.RaiseAddonEgressMeters(ctx, readings)
	})
	return a, err
}

// iidsOf are the installations a file names, each as often as it does.
func iidsOf(b egress.Batch) []string {
	iids := make([]string, 0, len(b.Rows)+len(b.Readings)+len(b.Closed))
	for _, r := range b.Rows {
		iids = append(iids, r.IID)
	}
	for _, r := range b.Readings {
		iids = append(iids, r.IID)
	}
	for _, c := range b.Closed {
		iids = append(iids, c.IID)
	}
	return iids
}

// ofInstalls gives the rows and the readings of a file that are of the installations iids.
func ofInstalls(b egress.Batch, iids []string) ([]entry, db.RaiseAddonEgressMetersParams) {
	known := make(map[string]bool, len(iids))
	for _, iid := range iids {
		known[iid] = true
	}
	var rows []entry
	for _, r := range b.Rows {
		if known[r.IID] {
			rows = append(rows, entry{Row: r})
		}
	}
	readings := db.RaiseAddonEgressMetersParams{Scope: scopeProxy, Budget: spec.BudgetEgress}
	for _, r := range b.Readings {
		if known[r.IID] {
			readings.Iids, readings.Days = append(readings.Iids, r.IID), append(readings.Days, r.Day)
			readings.Bytes = append(readings.Bytes, r.Bytes)
		}
	}
	return rows, readings
}
