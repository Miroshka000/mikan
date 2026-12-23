package egresslog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/spec"
)

const mib = 1 << 20

// ok is a request of net/fetch that carried up and down.
func ok(up, down int64) Fetch {
	return Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeOK, Up: up, Down: down}
}

func (w *world) reserve(iid string, limit, bytes int64) (Reservation, bool) {
	w.t.Helper()
	r, ok, err := w.log.Reserve(context.Background(), Claim{IID: iid, Limit: limit, Bytes: bytes})
	if err != nil {
		w.t.Fatal(err)
	}
	return r, ok
}

func (w *world) settle(r Reservation, f Fetch) {
	w.t.Helper()
	if err := w.log.Settle(context.Background(), r, f); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) budgets(limits map[string]int64) map[string]egress.Budget {
	w.t.Helper()
	got, err := w.log.Budgets(context.Background(), limits)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

// The proxy and net/fetch spend one budget: what the odometer has counts against a request of
// net/fetch, and a request that does not fit takes nothing.
func TestReserveStopsAtTheLimitOfBoth(t *testing.T) {
	w := newWorld(t, "crm", "shop")
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 60})
	w.ingest()
	if _, fits := w.reserve("crm", 100, 41); fits {
		t.Error("the first request went over the limit")
	}
	w.wantUsed("crm 0 egress 60")
	for _, c := range []struct {
		bytes int64
		fits  bool
	}{{30, true}, {11, false}, {10, true}, {1, false}} {
		if _, fits := w.reserve("crm", 100, c.bytes); fits != c.fits {
			t.Errorf("%d bytes: %v", c.bytes, fits)
		}
	}
	w.wantUsed("crm 0 egress 60", "crm 0 net/fetch 40")
	if _, fits := w.reserve("shop", 100, 100); !fits {
		t.Error("another installation's budget is its own")
	}
	if _, fits := w.reserve("shop", 0, 1); fits {
		t.Error("an installation without a budget has nothing to spend")
	}
	if _, fits := w.reserve("none", 100, 1); fits {
		t.Error("there is no such installation")
	}
	for _, bytes := range []int64{0, -1} {
		if _, fits, err := w.log.Reserve(context.Background(), Claim{IID: "crm", Limit: 100, Bytes: bytes}); err == nil || fits {
			t.Errorf("%d bytes: %v %v", bytes, fits, err)
		}
	}
}

// Whoever tells the admin hears of a request that did not fit in the day's budget and of a connection
// the proxy refused for it today: not of one that went through, was refused for another reason or
// belongs to a day that is over.
func TestOnExhausted(t *testing.T) {
	w := newWorld(t, "crm", "shop")
	var told []string
	w.log.OnExhausted(func(_ context.Context, x Exhaustion) {
		told = append(told, fmt.Sprint(x.IIDs, " ", x.Day.Format(time.DateOnly)))
	})
	w.reserve("crm", 100, 60)
	w.reserve("crm", 100, 60)
	for _, r := range []egress.Row{
		{IID: "shop", Host: "a.acme.dev", Port: 443, Result: egress.CodeBudget, Conns: 1}, {IID: "shop", Host: "b.acme.dev", Port: 443, Result: egress.CodeBudget, Conns: 1},
		{IID: "crm", Host: "a.acme.dev", Port: 443, Result: egress.CodeHost, Conns: 1},
	} {
		w.proxy.Add(r, w.now)
	}
	w.flush()
	w.ingest()
	w.proxy.Add(egress.Row{IID: "crm", Host: "a.acme.dev", Port: 443, Result: egress.CodeBudget, Conns: 1}, w.now)
	w.flush()
	w.now = w.now.Add(24 * time.Hour)
	w.ingest()
	if want := []string{"[crm] 2026-12-22", "[shop] 2026-12-22"}; !slices.Equal(told, want) {
		t.Errorf("told of %q, want %q", told, want)
	}
}

// Whoever tells the admin hears of the names of installations that led to a hidden address, once for a
// file, whatever else it holds: a file that stays in the spool tells nothing twice.
func TestOnNamesClosed(t *testing.T) {
	w := newWorld(t, "crm", "shop")
	var told []string
	w.log.OnNamesClosed(func(_ context.Context, names []egress.ClosedName) { told = append(told, fmt.Sprint(names)) })
	w.in.remove = func(string) error { return errors.New("read-only") }
	for _, c := range []egress.ClosedName{{IID: "shop", Host: "*.example.com"}, {IID: "crm", Host: "api.acme.dev"}, {IID: "gone", Host: "api.acme.dev"}} {
		w.proxy.Close(c)
	}
	w.flush()
	unknown := 0
	for range 2 {
		got, err := w.in.round(t.Context())
		if err == nil {
			t.Fatal("the file went")
		}
		unknown += got.unknown
	}
	if want := []string{"[{crm api.acme.dev} {shop *.example.com}]"}; !slices.Equal(told, want) || unknown != 1 {
		t.Errorf("told of %q, want %q; %d of no installation", told, want, unknown)
	}
}

// A day begins at midnight UTC with the whole budget, and a request on its way across it is settled
// in the day it was reserved in.
func TestReserveOfADay(t *testing.T) {
	w := newWorld(t, "crm")
	w.now = time.Date(2026, 12, 22, 23, 59, 59, 0, time.UTC)
	before, fits := w.reserve("crm", 100, 100)
	if _, again := w.reserve("crm", 100, 1); !fits || again {
		t.Fatalf("the day's: %v %v", fits, again)
	}
	w.now = w.now.Add(time.Second)
	if _, fits := w.reserve("crm", 100, 70); !fits {
		t.Error("the new day has the budget of the old one")
	}
	w.settle(before, ok(10, 20))
	w.wantUsed("crm 0 net/fetch 30", "crm 1 net/fetch 70")
}

// Once over, a request has spent what it carried: less than it took gives the rest back, more counts
// whatever the limit, and one that sent nothing gives all of it back.
func TestSettle(t *testing.T) {
	w := newWorld(t, "crm")
	for _, c := range []struct {
		name  string
		fetch Fetch
		used  string
	}{
		{"less", ok(10, 20), "crm 0 net/fetch 30"},
		{"more", ok(60, 80), "crm 0 net/fetch 170"},
		{"nothing", Fetch{Host: "api.acme.dev", Port: 443, Result: egress.CodeDNS}, "crm 0 net/fetch 170"},
	} {
		r, fits := w.reserve("crm", 1000, 100)
		if !fits {
			t.Fatal(c.name)
		}
		w.settle(r, c.fetch)
		if got := w.used(); len(got) != 1 || got[0] != c.used {
			t.Errorf("%s: %q, want %q", c.name, got, c.used)
		}
	}
	w.wantJournal("crm 0 api.acme.dev:443 fetch dns 1 0 0 0", "crm 0 api.acme.dev:443 fetch ok 2 70 100 0")
}

// Requests at once never take more than the limit together, the first of a day among them.
func TestReserveAtOnce(t *testing.T) {
	w := newWorld(t, "crm")
	w.flush(egress.Reading{IID: "crm", Day: egress.Day(w.now), Bytes: 2})
	w.ingest()
	var passed atomic.Int64
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			_, fits, err := w.log.Reserve(context.Background(), Claim{IID: "crm", Limit: 7, Bytes: 1})
			if err != nil {
				t.Error(err)
			}
			if fits {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := passed.Load(); n != 5 {
		t.Errorf("%d requests passed, want 5", n)
	}
	w.wantUsed("crm 0 egress 2", "crm 0 net/fetch 5")
}

// An installation removed while its request is on its way has no budget any more: the request, once
// over, brings none back, and the next one is refused.
func TestSettleAfterARemoval(t *testing.T) {
	w := newWorld(t, "crm")
	r, _ := w.reserve("crm", 100, 50)
	w.exec(`DELETE FROM addon_budget_use`)
	w.exec(`UPDATE addon_installs SET state = 'removed', removed_at = $1`, w.now.Unix())
	w.settle(r, ok(1, 2))
	w.wantUsed()
	w.wantJournal("crm 0 api.acme.dev:443 fetch ok 1 1 2 0")
	if _, fits := w.reserve("crm", 100, 1); fits {
		t.Error("a removed installation reserves")
	}
	// Taken back the same day it begins anew, and a request of before the removal cannot take more from
	// it than it has.
	w.exec(`UPDATE addon_installs SET state = 'running', removed_at = NULL`)
	w.reserve("crm", 100, 10)
	w.settle(r, ok(1, 2))
	w.wantUsed("crm 0 net/fetch 0")
}

// A removal holds the installation and then deletes its budgets. The request that ends meanwhile
// waits for the installation before it touches a budget, so the removal does not wait for it in turn.
func TestSettleWaitsForARemovalFirst(t *testing.T) {
	w := newWorld(t, "crm")
	r, _ := w.reserve("crm", 100, 50)
	ctx := context.Background()
	tx, err := w.st.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // committed by the test, or rolled back here
	q := w.st.Q.WithTx(tx)
	if _, err := q.LockAddonInstallV3(ctx, "crm"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- w.log.Settle(ctx, r, ok(1, 2)) }()
	w.waitBlocked(tx, done)
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteAddonInstallData(ctx, "crm"); err != nil {
		t.Fatalf("the removal waits for the request: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := w.st.Conflicts(); n != 0 {
		t.Errorf("%d transactions ran again", n)
	}
	w.wantUsed()
}

// waitBlocked waits until a session queues behind a lock of tx; one that is done instead is an error.
func (w *world) waitBlocked(tx *sql.Tx, done <-chan error) {
	w.t.Helper()
	ctx := context.Background()
	var pid int
	if err := tx.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		w.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		select {
		case err := <-done:
			w.t.Fatalf("it did not wait for the lock: %v", err)
		default:
		}
		var waiting int
		if err := w.st.DB.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, pid).Scan(&waiting); err != nil {
			w.t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
	}
	w.t.Fatal("nothing waited for the lock")
}

// The policy has today's budget of every installation it is asked for, one that spent nothing among
// them, and nobody else's: what net/fetch and the proxy spent apart, as the proxy adds its own count.
func TestBudgets(t *testing.T) {
	w := newWorld(t, "crm", "idle", "shop", "other")
	today := egress.Day(w.now)
	w.flush(egress.Reading{IID: "crm", Day: today, Bytes: 60}, egress.Reading{IID: "crm", Day: today - 86400, Bytes: 9},
		egress.Reading{IID: "other", Day: today, Bytes: 1})
	w.ingest()
	w.reserve("crm", 100, 15)
	w.reserve("shop", 100, 5)
	w.exec(`INSERT INTO addon_budget_use (iid, scope, budget, window_start, used) VALUES ('idle', 'egress', 'messages_per_day', $1, 3)`, today)
	got := w.budgets(map[string]int64{"crm": 100, "idle": 200, "shop": 300})
	want := map[string]egress.Budget{
		"crm":  {Day: today, Limit: 100, Metered: 60, Fetched: 15},
		"idle": {Day: today, Limit: 200},
		"shop": {Day: today, Limit: 300, Fetched: 5},
	}
	if !maps.Equal(got, want) {
		t.Errorf("%+v\nwant %+v", got, want)
	}
	if left := got["crm"].Left(got["crm"].Metered, w.now); left != 25 {
		t.Errorf("%d bytes are left, want 25", left)
	}
	w.now = w.now.Add(12 * time.Hour)
	if got := w.budgets(map[string]int64{"crm": 100}); !maps.Equal(got, map[string]egress.Budget{"crm": {Day: egress.Day(w.now), Limit: 100}}) {
		t.Errorf("the next day: %+v", got)
	}
	if got := w.budgets(nil); len(got) != 0 {
		t.Errorf("of nobody: %+v", got)
	}
}

// The limit is the tier's, in bytes, for an installation with a host to go to by any of the ways a
// manifest opens one; without one it has none. A payment adapter has the most there is.
func TestLimit(t *testing.T) {
	host := []spec.EgressRule{{Host: "api.acme.dev", Ports: []int{443}}}
	for _, c := range []struct {
		name  string
		grant spec.Grant
		tier  spec.Tier
		left  sql.NullInt32
		want  int64
	}{
		{"community", spec.Grant{Egress: host}, spec.TierCommunity, sql.NullInt32{}, 256 * mib},
		{"local", spec.Grant{Egress: host}, spec.TierLocal, sql.NullInt32{}, 256 * mib},
		{"official", spec.Grant{Egress: host}, spec.TierOfficial, sql.NullInt32{}, 1024 * mib},
		{"verified", spec.Grant{SettingsExtensions: []string{spec.ExtensionEgress}}, spec.TierVerified, sql.NullInt32{}, 1024 * mib},
		{"a payment adapter", spec.Grant{Payment: spec.PaymentAdapter{API: []string{"api.acme.dev"}}}, spec.TierCommunity, sql.NullInt32{}, 10240 * mib},
		{"no host", spec.Grant{}, spec.TierOfficial, sql.NullInt32{}, 0},
		{"lowered by the admin", spec.Grant{Egress: host}, spec.TierCommunity, sql.NullInt32{Int32: 10, Valid: true}, 10 * mib},
		{"closed by the admin", spec.Grant{Egress: host}, spec.TierCommunity, sql.NullInt32{Valid: true}, 0},
		{"left more than the tier gives", spec.Grant{Egress: host}, spec.TierCommunity, sql.NullInt32{Int32: 512, Valid: true}, 256 * mib},
	} {
		if got := Limit(c.grant, c.tier, c.left); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}
