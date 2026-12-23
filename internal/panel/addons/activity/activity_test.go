package activity

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
)

const hour = int64(1_800_000_000)

// world is a panel's database with the installation subs and a recorder over it.
type world struct {
	t   *testing.T
	st  *store.Store
	rec *Recorder
	now time.Time
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := storetest.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, now: time.Unix(hour+59, 0)}
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ('subs', 'local/subs', '', 'local', 2, '1.0.0', '', NULL, 'local', 'running', 1, 1)`)
	w.rec = NewRecorder(st.Q, slog.New(slog.DiscardHandler), func() time.Time { return w.now })
	return w
}

func (w *world) exec(query string) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query); err != nil {
		w.t.Fatal(err)
	}
}

type counted struct {
	kind, what, detail   string
	hour, calls, objects int64
}

func (w *world) want(name string, want ...counted) {
	w.t.Helper()
	rows, err := w.st.DB.QueryContext(context.Background(), `SELECT kind, what, detail, hour, calls, objects FROM addon_activity ORDER BY hour, kind, what COLLATE "C", detail`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var got []counted
	for rows.Next() {
		var c counted
		if err := rows.Scan(&c.kind, &c.what, &c.detail, &c.hour, &c.calls, &c.objects); err != nil {
			w.t.Fatal(err)
		}
		got = append(got, c)
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		w.t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
	}
}

// Each hour has a row for a scope with its selector and for a code with its operation, whatever comes
// from outside the contract goes under one name, and what is left is written as the panel stops. A row
// of an installation that is gone holds none of the others back.
func TestRecorderWritesTheHours(t *testing.T) {
	w := newWorld(t)
	w.rec.Read("subs", "users:read", addonauth.SelectorAll, 200)
	w.rec.Read("subs", "users:read", addonauth.SelectorAll, 3)
	w.rec.Read("subs", "users:read", addonauth.SelectorAll, 0)
	w.rec.Read("gone", "users:read", addonauth.SelectorAll, 1)
	w.rec.Read("", "users:read", addonauth.SelectorAll, 1)
	w.rec.Refused("subs", "get-user", http.StatusNotFound, "object_denied")
	w.rec.Refused("subs", "get-user", http.StatusUnprocessableEntity, "words of a handler")
	w.rec.Refused("subs", "made-up-1", http.StatusForbidden, "scope_never")
	w.rec.Refused("subs", "made-up-2", http.StatusForbidden, "scope_never")
	w.rec.Refused("subs", "get-user", http.StatusInternalServerError, "internal error")
	w.rec.Flush()
	first := []counted{
		{"read", "users:read", "all", hour, 2, 203},
		{"refused", "422", "get-user", hour, 1, 0},
		{"refused", "object_denied", "get-user", hour, 1, 0},
		{"refused", "scope_never", other, hour, 2, 0},
	}
	w.want("the first hour", first...)

	w.rec.Read("subs", "users:read", addonauth.SelectorAll, 1)
	w.now = w.now.Add(time.Hour)
	w.rec.Read("subs", "users:read", addonauth.SelectorOwn, 1)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	w.rec.Run(stopped)
	first[0].calls, first[0].objects = 3, 204
	w.want("after the stop", append(first, counted{"read", "users:read", "own", hour + 3600, 1, 1})...)
}

// An hour names so many refusals of an installation, whenever they are written; the rest of a code is one
// row. Another installation and the next hour have room of their own.
func TestRecorderBoundsTheRefusals(t *testing.T) {
	w := newWorld(t)
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ('second', 'local/second', '', 'local', 2, '1.0.0', '', NULL, 'local', 'running', 1, 1)`)
	operations := []string{"get-user", "list-users", "list-nodes", "get-account", "extend-user", "list-tariffs", "create-user", "delete-user", "list-payments", "update-user"}
	all := len(operations) * len(spec.Errors)
	if all < 2*refusalsPerHour {
		t.Fatalf("%d refusals are too few to try", all)
	}
	try := func(iid string) {
		for _, operation := range operations {
			for code := range spec.Errors {
				w.rec.Refused(iid, operation, http.StatusForbidden, code)
			}
			w.rec.Flush()
		}
	}
	want := func(name, iid string, at int64) {
		t.Helper()
		var rows, calls, rest int
		if err := w.st.DB.QueryRowContext(t.Context(), `SELECT count(*), sum(calls), count(*) FILTER (WHERE detail = 'other') FROM addon_activity WHERE iid = $1 AND hour = $2`, iid, at).
			Scan(&rows, &calls, &rest); err != nil {
			t.Fatal(err)
		}
		if rows-rest != refusalsPerHour || rest == 0 || rest > len(spec.Errors) || calls != all {
			t.Errorf("%s: %d rows with %d of other and %d calls, want %d with a name and %d calls", name, rows, rest, calls, refusalsPerHour, all)
		}
	}
	try("subs")
	try("second")
	want("the first", "subs", hour)
	want("the second", "second", hour)
	w.now = w.now.Add(time.Hour)
	try("subs")
	want("the next hour", "subs", hour+3600)
}

// What the database did not take waits for the next writing, with what came meanwhile.
func TestRecorderKeepsWhatIsNotWritten(t *testing.T) {
	w := newWorld(t)
	w.exec(`ALTER TABLE addon_activity RENAME TO away`)
	w.rec.Read("subs", "users:read", addonauth.SelectorAll, 2)
	w.rec.Flush()
	w.rec.Read("subs", "users:read", addonauth.SelectorAll, 1)
	w.exec(`ALTER TABLE away RENAME TO addon_activity`)
	w.rec.Flush()
	w.want("after the failure", counted{"read", "users:read", "all", hour, 2, 3})
}

func TestSelectorOf(t *testing.T) {
	own, contacts, all := addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorAll
	object := func(s ...addonauth.Selector) *addonauth.ObjectMatch { return &addonauth.ObjectMatch{Selectors: s} }
	for _, c := range []struct {
		name    string
		granted []addonauth.Selector
		object  *addonauth.ObjectMatch
		want    addonauth.Selector
	}{
		{"a scope without selectors", nil, nil, ""},
		{"a list", []addonauth.Selector{own, contacts}, nil, contacts},
		{"an object of all", []addonauth.Selector{own, all}, object(), all},
		{"an object by what matched", []addonauth.Selector{own, contacts}, object(own), own},
	} {
		if got := SelectorOf(c.granted, c.object); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
