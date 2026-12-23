package v3store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// reportEpoch is the epoch the reports are of: no session of these tests has a later one.
const reportEpoch = 3

// at is a time of the tests, sec seconds after worldStart.
func at(sec int64) time.Time { return worldStart.Add(time.Duration(sec) * time.Second) }

// runtimeOnly is the runtime of iid, failing the test when there is none.
func runtimeOnly(t *testing.T, s *Runtimes, iid string) v3auth.Runtime {
	t.Helper()
	list, err := s.List(context.Background(), []string{iid})
	if err != nil || len(list) != 1 || list[0].IID != iid {
		t.Fatalf("runtimes of %s: %+v, %v", iid, list, err)
	}
	return list[0]
}

// dueOnly is what iid has not been told of, the zero one for nothing.
func dueOnly(t *testing.T, s *Runtimes, iid string) v3auth.ControlDue {
	t.Helper()
	list, err := s.ControlDue(context.Background(), []string{iid})
	if err != nil || len(list) > 1 {
		t.Fatalf("what %s is to be told: %+v, %v", iid, list, err)
	}
	if len(list) == 0 {
		return v3auth.ControlDue{}
	}
	return list[0]
}

func saveSession(t *testing.T, st *store.Store, iid string, rs v3auth.RuntimeSession) {
	t.Helper()
	if _, err := NewRuntimes(st.Q).SaveSession(context.Background(), st.Q, iid, rs); err != nil {
		t.Fatal(err)
	}
}

// Every handshake replaces what the one before told; the process of another epoch has reported
// nothing of itself yet, while the check and the refusal are the installation's.
func TestSessionReplacesTheOneBefore(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "subs", 3)
	s := NewRuntimes(st.Q)
	first := v3auth.RuntimeSession{At: at(0), Epoch: 3, SDK: "go/1.0.0", Features: []string{"inbox.batch"},
		Lanes: []string{"interactive", "control"}, GrantRev: 7}
	saveSession(t, st, "subs", first)
	if got := runtimeOnly(t, s, "subs"); !reflect.DeepEqual(got.Session, first) || got.State != v3auth.InstallRunning {
		t.Fatalf("after the first handshake %+v", got)
	}

	report := v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "partner_api_down",
		Message: map[string]string{"ru": "Партнёр не отвечает", "en": "The partner is down"}, At: at(5)}
	if changed, _, err := s.SaveReport(ctx, st.Q, "subs", reportEpoch, report); err != nil || !changed {
		t.Fatalf("the first report: changed %t, %v", changed, err)
	}
	check := v3auth.CheckOutcome{Status: v3auth.CheckWarn, At: at(6),
		Problems: []v3auth.AddonProblem{{Field: "bonus_days", Code: "too_big", Message: map[string]string{"en": "At most 30"}}}}
	if err := s.SaveCheck(ctx, "subs", check); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveRefusal(ctx, st.Q, "subs", "epoch_stale", at(7)); err != nil {
		t.Fatal(err)
	}

	renewed := first
	renewed.At = at(600)
	renewed.Lanes = []string{"interactive", "events", "control"}
	saveSession(t, st, "subs", renewed)
	got := runtimeOnly(t, s, "subs")
	want := v3auth.Runtime{IID: "subs", State: v3auth.InstallRunning, Session: renewed, Report: report, Check: check,
		Refusal: v3auth.HandshakeRefusal{Code: "epoch_stale", At: at(7)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after a handshake of the same epoch\n got %+v\nwant %+v", got, want)
	}

	restarted := v3auth.RuntimeSession{At: at(700), Epoch: 4, SDK: "node/1.2.0", GrantRev: 7}
	saveSession(t, st, "subs", restarted)
	got = runtimeOnly(t, s, "subs")
	restarted.Features, restarted.Lanes = []string{}, []string{}
	want.Session, want.Report = restarted, v3auth.AddonReport{Message: map[string]string{}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after a handshake of another epoch\n got %+v\nwant %+v", got, want)
	}
}

// A handshake whose installation is removed before it is noted leaves nothing: the installation
// that takes the row back counts the revs of its grant from the start.
func TestSessionOfARemovedInstallation(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 5`)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: 3, GrantRev: 9})
	if n := countRows(t, st, `SELECT count(*) FROM addon_runtime`); n != 0 {
		t.Fatalf("%d runtimes of a removed installation", n)
	}
}

// The panel knows nothing of an installation before its first handshake, and nothing it keeps
// here is of protocol 1 or 2.
func TestRuntimesOfThoseThePanelKnows(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "fresh", 3)
	addInstall(t, st, "old", 2)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: 1})
	exec(t, st, `INSERT INTO addon_runtime (iid, settings_rev_due) VALUES ('old', 3)`)
	addGrant(t, st, "old", nil)
	s := NewRuntimes(st.Q)
	asked := []string{"subs", "fresh", "old", "gone"}
	list, err := s.List(context.Background(), asked)
	if err != nil || len(list) != 1 || list[0].IID != "subs" {
		t.Fatalf("runtimes %+v, %v: want that of subs alone", list, err)
	}
	if due, err := s.ControlDue(context.Background(), asked); err != nil || len(due) != 0 {
		t.Fatalf("to be told %+v, %v: want nothing", due, err)
	}
}

// How far behind the feed an installation is shows from the oldest event past its cursor, and for
// one that was given the events lane alone: nothing moves the cursor of another.
func TestRuntimeTellsHowFarTheFeedIsRead(t *testing.T) {
	w := newFeedWorld(t)
	ctx := context.Background()
	s := NewRuntimes(w.st.Q)
	for _, iid := range []string{feedIID, "other"} {
		if err := StartEventCursor(ctx, w.st.Q, iid, w.now); err != nil {
			t.Fatal(err)
		}
	}
	saveSession(t, w.st, feedIID, v3auth.RuntimeSession{At: w.now, Epoch: 1, Lanes: []string{"events", "control"}})
	saveSession(t, w.st, "other", v3auth.RuntimeSession{At: w.now, Epoch: 1, Lanes: []string{"control"}})
	unread := func() time.Time {
		t.Helper()
		if rt := runtimeOnly(t, s, "other"); !rt.UnreadSince.IsZero() {
			t.Fatalf("an installation without the events lane is behind since %v", rt.UnreadSince)
		}
		return runtimeOnly(t, s, feedIID).UnreadSince
	}
	if since := unread(); !since.IsZero() {
		t.Fatalf("at the end of the feed it is behind since %v", since)
	}
	first := w.now
	w.emit("payment.paid", 1, 0)
	w.now = w.now.Add(time.Hour)
	second := w.now
	last := w.emit("payment.paid", 1, 0)
	if since := unread(); !since.Equal(first) {
		t.Fatalf("behind since %v, want the first event's %v", since, first)
	}
	exec(t, w.st, `UPDATE addon_event_cursors SET acked_id = $1, delivered_id = $1 WHERE iid = $2`, last-1, feedIID)
	if since := unread(); !since.Equal(second) {
		t.Fatalf("behind since %v, want the second event's %v", since, second)
	}
	exec(t, w.st, `UPDATE addon_event_cursors SET acked_id = $1, delivered_id = $1 WHERE iid = $2`, last, feedIID)
	if since := unread(); !since.IsZero() {
		t.Fatalf("with every event read it is behind since %v", since)
	}
}

// The health of a page of installations costs one query, whatever their number (§12.4).
func TestRuntimesOfManyAreOneQuery(t *testing.T) {
	st := openStore(t)
	iids := []string{"alpha", "beta", "gamma", "delta"}
	for _, iid := range iids {
		addInstall(t, st, iid, 3)
		saveSession(t, st, iid, v3auth.RuntimeSession{At: at(0), Epoch: 1})
	}
	counted := &countingDB{DBTX: st.DB}
	list, err := NewRuntimes(db.New(counted)).List(context.Background(), iids)
	if err != nil || len(list) != len(iids) {
		t.Fatalf("%d runtimes, %v", len(list), err)
	}
	if counted.queries != 1 {
		t.Fatalf("%d queries for %d installations, want 1", counted.queries, len(iids))
	}
}

// countingDB counts what goes through it.
type countingDB struct {
	db.DBTX
	queries int
}

func (c *countingDB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.queries++
	return c.DBTX.QueryContext(ctx, query, args...)
}

func (c *countingDB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	c.queries++
	return c.DBTX.QueryRowContext(ctx, query, args...)
}

func (c *countingDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	c.queries++
	return c.DBTX.ExecContext(ctx, query, args...)
}

// grant.changed is due from the change of the grant until the addon takes the item in, or another
// process of it begins with the new grant; what it knows never goes back. A handshake of the same
// process settles nothing: the addon makes one on the item itself, and may fail the item after it.
func TestGrantIsDueUntilTheAddonKnowsIt(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "subs", 3)
	addGrant(t, st, "subs", nil) // rev 7
	s := NewRuntimes(st.Q)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: 1, GrantRev: 7})
	if due := dueOnly(t, s, "subs"); due.IID != "" {
		t.Fatalf("after the handshake %+v is due", due)
	}
	exec(t, st, `UPDATE addon_grants_v3 SET rev = 9`)
	if due := dueOnly(t, s, "subs"); due.IID != "subs" || due.GrantRev != 9 || due.SettingsRev != 0 || due.MigrateFrom != "" {
		t.Fatalf("after two changes %+v is due, want the grant of rev 9 alone", due)
	}
	if err := s.GrantSeen(ctx, "subs", 8); err != nil {
		t.Fatal(err)
	}
	if due := dueOnly(t, s, "subs"); due.GrantRev != 9 {
		t.Fatalf("with rev 8 seen %+v is due", due)
	}
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(1), Epoch: 1, GrantRev: 9})
	if due := dueOnly(t, s, "subs"); due.GrantRev != 9 {
		t.Fatalf("after a handshake of the same process %+v is due, want the grant of rev 9", due)
	}
	if err := s.GrantSeen(ctx, "subs", 9); err != nil {
		t.Fatal(err)
	}
	// An answer to the grant of rev 8 that comes late, and a handshake whose answer told rev 7.
	if err := s.GrantSeen(ctx, "subs", 8); err != nil {
		t.Fatal(err)
	}
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(1), Epoch: 1, GrantRev: 7})
	if due := dueOnly(t, s, "subs"); due.IID != "" {
		t.Fatalf("with rev 9 seen %+v is due", due)
	}
	exec(t, st, `UPDATE addon_grants_v3 SET rev = 10`)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(2), Epoch: 2, GrantRev: 10})
	if due := dueOnly(t, s, "subs"); due.IID != "" {
		t.Fatalf("after the first handshake of another process %+v is due", due)
	}
}

// settings.changed is due from the save that commits until the addon has heard of that very rev.
func TestSettingsAreDueUntilTheAddonHears(t *testing.T) {
	w := newGrantWorld(t)
	s := NewRuntimes(w.st.Q)
	// save is a save of the settings as rev that ends in fails, nil for one that commits.
	save := func(rev int64, fails error) {
		t.Helper()
		err := w.tx(func(q *db.Queries) error {
			return errors.Join(s.SettingsSaved(context.Background(), q, worldIID, rev), fails)
		})
		if !errors.Is(err, fails) {
			t.Fatal(err)
		}
	}
	save(3, errors.New("the save failed"))
	if due := dueOnly(t, s, worldIID); due.IID != "" {
		t.Fatalf("a save rolled back leaves %+v due", due)
	}
	save(3, nil) // the addon has made no handshake yet: its settings may be saved before
	saveSession(t, w.st, worldIID, v3auth.RuntimeSession{At: at(0), Epoch: 1, GrantRev: 1})
	if due := dueOnly(t, s, worldIID); due.SettingsRev != 3 || due.GrantRev != 0 {
		t.Fatalf("after the save %+v is due", due)
	}
	save(4, nil)
	if err := s.SettingsSeen(context.Background(), worldIID, 3); err != nil {
		t.Fatal(err)
	}
	if due := dueOnly(t, s, worldIID); due.SettingsRev != 4 {
		t.Fatalf("the answer to rev 3 leaves %+v due, want rev 4 saved since", due)
	}
	if err := s.SettingsSeen(context.Background(), worldIID, 4); err != nil {
		t.Fatal(err)
	}
	if due := dueOnly(t, s, worldIID); due.IID != "" {
		t.Fatalf("%+v is due", due)
	}
}

// approveUpdate approves the build of version in next and plans the move of the data to it, as
// the installation of an update does in one transaction (§11.5).
func approveUpdate(t *testing.T, w *grantWorld, s *Runtimes, version string) {
	t.Helper()
	manifest := addManifest(t, w.st, worldRef, version)
	if err := w.tx(func(q *db.Queries) error {
		_, err := w.grants.Approve(context.Background(), q, v3auth.Approval{IID: worldIID, Slot: v3auth.SlotNext, Grant: v3auth.GrantRecord{
			Digest: "sha256:" + version, ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: readAll()}})
		if err != nil {
			return err
		}
		return s.PlanMigration(context.Background(), q, worldIID)
	}); err != nil {
		t.Fatalf("approve %s: %v", version, err)
	}
}

// takeOver is the host starting the build of version in epoch, and its handshake.
func takeOver(t *testing.T, w *grantWorld, version string, epoch int) {
	t.Helper()
	w.run(epoch, "sha256:"+version)
	p := w.session(epoch).Principal
	if p.Version != version {
		t.Fatalf("epoch %d runs %s, want %s", epoch, p.Version, version)
	}
	saveSession(t, w.st, worldIID, v3auth.RuntimeSession{At: w.clock(), Epoch: int64(epoch), GrantRev: p.GrantRev})
}

// wantMove fails t unless the move of the data from from to to is due, or none for an empty from.
func wantMove(t *testing.T, s *Runtimes, from, to string) {
	t.Helper()
	due := dueOnly(t, s, worldIID)
	if due.MigrateFrom != from || (from != "" && due.MigrateTo != to) {
		t.Fatalf("due %+v, want the move of the data from %q to %q", due, from, to)
	}
}

// The data of an addon move once after an update and once after a rollback, by the build that
// took over and from the version they are of (§11.5, §12.3).
func TestMigrationFollowsTheBuildThatRuns(t *testing.T) {
	w := newGrantWorld(t) // runs 1.4.0
	ctx := context.Background()
	s := NewRuntimes(w.st.Q)
	saveSession(t, w.st, worldIID, v3auth.RuntimeSession{At: at(0), Epoch: 1, GrantRev: 1})
	wantMove(t, s, "", "")

	approveUpdate(t, w, s, "1.5.0")
	wantMove(t, s, "", "") // 1.4.0 runs still: its data are its own
	if rt := runtimeOnly(t, s, worldIID); rt.Migration.From != "" {
		t.Fatalf("an update that has not taken over waits for %+v", rt.Migration)
	}
	takeOver(t, w, "1.5.0", 2)
	wantMove(t, s, "1.4.0", "1.5.0")
	if rt := runtimeOnly(t, s, worldIID); rt.Migration != (v3auth.Migration{From: "1.4.0", To: "1.5.0"}) {
		t.Fatalf("the runtime waits for %+v", rt.Migration)
	}
	if err := s.Migrated(ctx, worldIID, "1.4.0", "1.5.0"); err != nil {
		t.Fatal(err)
	}
	wantMove(t, s, "", "")

	approveUpdate(t, w, s, "1.4.0") // a rollback
	takeOver(t, w, "1.4.0", 3)
	wantMove(t, s, "1.5.0", "1.4.0")
}

// An update approved while the move of the data to the build that runs has not finished takes it
// over: the data are of the version before still, the failures are the new build's own, and the
// build about to be replaced is asked no more.
func TestUpdateTakesOverAnUnfinishedMigration(t *testing.T) {
	w := newGrantWorld(t)
	ctx := context.Background()
	s := NewRuntimes(w.st.Q)
	approveUpdate(t, w, s, "1.5.0")
	takeOver(t, w, "1.5.0", 2)
	failure := v3auth.MigrationFailure{IID: worldIID, From: "1.4.0", To: "1.5.0", Code: "db_locked"}
	final := failure
	final.Final = true
	if n, err := s.MigrationFailed(ctx, final); err != nil || n != v3auth.MigrateFailuresMax {
		t.Fatalf("a failure with no other try: %d, %v", n, err)
	}
	if rt := runtimeOnly(t, s, worldIID); !rt.Migration.Failed() || rt.Migration.Code != "db_locked" {
		t.Fatalf("the runtime has %+v", rt.Migration)
	}
	wantMove(t, s, "", "")

	approveUpdate(t, w, s, "1.6.0")
	wantMove(t, s, "", "")
	if rt := runtimeOnly(t, s, worldIID); rt.Migration != (v3auth.Migration{From: "1.4.0", To: "1.5.0"}) {
		t.Fatalf("with the update approved the runtime has %+v, want no failures", rt.Migration)
	}
	// 1.5.0 had the item in hand still: its failures are none of the update's, before the host
	// replaces it and after.
	if n, err := s.MigrationFailed(ctx, failure); err != nil || n != 0 {
		t.Fatalf("a failure of the build about to be replaced: %d, %v", n, err)
	}
	takeOver(t, w, "1.6.0", 3)
	if n, err := s.MigrationFailed(ctx, final); err != nil || n != 0 {
		t.Fatalf("a failure of the build replaced: %d, %v", n, err)
	}
	wantMove(t, s, "1.4.0", "1.6.0")
	if rt := runtimeOnly(t, s, worldIID); rt.Migration != (v3auth.Migration{From: "1.4.0", To: "1.6.0"}) {
		t.Fatalf("after the takeover the runtime has %+v", rt.Migration)
	}

	// 1.6.0 finishes once an update to 1.7.0 is approved: the data are of 1.6.0 from then on.
	approveUpdate(t, w, s, "1.7.0")
	if err := s.Migrated(ctx, worldIID, "1.4.0", "1.6.0"); err != nil {
		t.Fatal(err)
	}
	takeOver(t, w, "1.7.0", 4)
	wantMove(t, s, "1.6.0", "1.7.0")
}

// An update the trust scanner stopped before it took over replaces nothing: the build that runs
// goes on moving the data, and its failures count.
func TestSuspendedUpdateHoldsUpNoMigration(t *testing.T) {
	w := newGrantWorld(t)
	s := NewRuntimes(w.st.Q)
	approveUpdate(t, w, s, "1.5.0")
	takeOver(t, w, "1.5.0", 2)
	approveUpdate(t, w, s, "1.6.0")
	wantMove(t, s, "", "")
	w.judge(verdictOn(v3auth.SuspendRevoked, "1.6.0"))
	wantMove(t, s, "1.4.0", "1.5.0")
	failure := v3auth.MigrationFailure{IID: worldIID, From: "1.4.0", To: "1.5.0", Code: "db_locked"}
	if n, err := s.MigrationFailed(context.Background(), failure); err != nil || n != 1 {
		t.Fatalf("a failure of the build that goes on running: %d, %v", n, err)
	}
}

// A rollback to the very version the data are of has nothing to move, and so has the build that
// goes on running when the host did not start its update.
func TestNoMigrationToTheVersionOfTheData(t *testing.T) {
	w := newGrantWorld(t)
	s := NewRuntimes(w.st.Q)
	saveSession(t, w.st, worldIID, v3auth.RuntimeSession{At: at(0), Epoch: 1, GrantRev: 1})
	approveUpdate(t, w, s, "1.5.0")
	exec(t, w.st, `DELETE FROM addon_grants_v3 WHERE slot = 'next'`) // the host did not start it
	wantMove(t, s, "", "")

	approveUpdate(t, w, s, "1.5.0")
	takeOver(t, w, "1.5.0", 2)
	approveUpdate(t, w, s, "1.4.0")
	takeOver(t, w, "1.4.0", 3)
	wantMove(t, s, "", "")
}

// Failures count to the most there may be and then end the move; a move that is none any more
// has none.
func TestMigrationFailures(t *testing.T) {
	w := newGrantWorld(t)
	ctx := context.Background()
	s := NewRuntimes(w.st.Q)
	approveUpdate(t, w, s, "1.5.0")
	takeOver(t, w, "1.5.0", 2)
	failure := v3auth.MigrationFailure{IID: worldIID, From: "1.4.0", To: "1.5.0", Code: "addon_timeout"}
	for want := 1; want <= v3auth.MigrateFailuresMax; want++ {
		wantMove(t, s, "1.4.0", "1.5.0")
		if n, err := s.MigrationFailed(ctx, failure); err != nil || n != want {
			t.Fatalf("failure %d: %d, %v", want, n, err)
		}
	}
	wantMove(t, s, "", "")
	if n, err := s.MigrationFailed(ctx, failure); err != nil || n != v3auth.MigrateFailuresMax {
		t.Fatalf("one more failure: %d, %v", n, err)
	}
	other := failure
	other.From = "1.3.0"
	if n, err := s.MigrationFailed(ctx, other); err != nil || n != 0 {
		t.Fatalf("a failure of another move: %d, %v", n, err)
	}
	if err := s.Migrated(ctx, worldIID, "1.3.0", "1.5.0"); err != nil {
		t.Fatal(err)
	}
	if rt := runtimeOnly(t, s, worldIID); rt.Migration.Failures != v3auth.MigrateFailuresMax || rt.Migration.From != "1.4.0" {
		t.Fatalf("the end of another move leaves %+v", rt.Migration)
	}
}

// A report is taken at most once in ReportEvery and tells whether the admin sees something new.
func TestReportOfItself(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "subs", 3)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: 1})
	s := NewRuntimes(st.Q)
	every := int64(v3auth.ReportEvery / time.Second)
	for _, c := range []struct {
		name    string
		status  v3auth.ReportStatus
		code    string
		sec     int64
		changed bool
		err     error
	}{
		{"the first", v3auth.ReportDegraded, "partner_api_down", 100, true, nil},
		{"a second too soon", v3auth.ReportOK, "", 100 + every - 1, false, v3auth.ErrReportTooSoon},
		{"the same again", v3auth.ReportDegraded, "partner_api_down", 100 + every, false, nil},
		{"another code", v3auth.ReportDegraded, "db_locked", 100 + 2*every, true, nil},
		{"well again", v3auth.ReportOK, "", 100 + 3*every, true, nil},
		{"after the clock went back", v3auth.ReportDegraded, "db_locked", 50, true, nil},
	} {
		message := map[string]string{"en": c.name}
		changed, _, err := s.SaveReport(ctx, st.Q, "subs", reportEpoch, v3auth.AddonReport{Status: c.status, Code: c.code, Message: message, At: at(c.sec)})
		if changed != c.changed || !errors.Is(err, c.err) {
			t.Fatalf("%s: changed %t, %v", c.name, changed, err)
		}
		if c.err != nil {
			continue
		}
		if got := runtimeOnly(t, s, "subs").Report; got.Status != c.status || got.Code != c.code || got.Message["en"] != c.name || !got.At.Equal(at(c.sec)) {
			t.Fatalf("%s: the runtime has %+v", c.name, got)
		}
	}
	if _, _, err := s.SaveReport(ctx, st.Q, "subs", reportEpoch, v3auth.AddonReport{Status: v3auth.ReportOK, At: at(100 + 3*every)}); err != nil {
		t.Fatal(err)
	}
	if got := runtimeOnly(t, s, "subs").Report; len(got.Message) != 0 {
		t.Fatalf("a report with no message leaves %+v", got)
	}
}

// A process whose container has another epoch by now reports nothing on the card, which is that one's.
func TestReportOfAnEpochThatIsOver(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: reportEpoch})
	s := NewRuntimes(st.Q)
	late := v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "db_locked", At: at(100)}
	if _, _, err := s.SaveReport(context.Background(), st.Q, "subs", reportEpoch-1, late); !errors.Is(err, v3auth.ErrReportTooSoon) {
		t.Errorf("the epoch before: %v", err)
	}
	if got := runtimeOnly(t, s, "subs").Report; got.Status != "" || got.Code != "" {
		t.Errorf("the card has %+v", got)
	}
	if noted, _, err := s.SaveReport(context.Background(), st.Q, "subs", reportEpoch, late); err != nil || !noted {
		t.Errorf("the epoch of the card: noted %t, %v", noted, err)
	}
}

// Two reports at once are one report: the other is too soon.
func TestReportsAtOnce(t *testing.T) {
	st := openStore(t)
	addInstall(t, st, "subs", 3)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: 1})
	s := NewRuntimes(st.Q)
	const reports = 8
	results := make([]error, reports)
	changes := make([]bool, reports)
	var wg sync.WaitGroup
	for i := range reports {
		wg.Go(func() {
			changes[i], _, results[i] = s.SaveReport(context.Background(), st.Q, "subs", reportEpoch,
				v3auth.AddonReport{Status: v3auth.ReportDegraded, Code: "db_locked", At: at(100)})
		})
	}
	wg.Wait()
	taken := 0
	for i, err := range results {
		switch {
		case err == nil && changes[i]:
			taken++
		case !errors.Is(err, v3auth.ErrReportTooSoon):
			t.Errorf("report %d: changed %t, %v", i, changes[i], err)
		}
	}
	if taken != 1 {
		t.Fatalf("%d reports of one moment taken, want 1", taken)
	}
}

// The first handshake of an installation may be refused, so the refusal needs no session before
// it; an installation removed or unknown keeps none.
func TestRefusalIsKeptForTheCard(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "subs", 3)
	addInstall(t, st, "gone", 3)
	exec(t, st, `UPDATE addon_installs SET state = 'removed', removed_at = 5 WHERE iid = 'gone'`)
	s := NewRuntimes(st.Q)
	for i, code := range []string{"api_unsupported", "grant_digest"} {
		for _, iid := range []string{"subs", "gone", "nobody"} {
			if err := s.SaveRefusal(ctx, st.Q, iid, code, at(int64(i))); err != nil {
				t.Fatalf("%s of %s: %v", code, iid, err)
			}
		}
	}
	got := runtimeOnly(t, s, "subs")
	if got.Refusal != (v3auth.HandshakeRefusal{Code: "grant_digest", At: at(1)}) || !got.Session.At.IsZero() {
		t.Fatalf("the runtime has %+v", got)
	}
	if n := countRows(t, st, `SELECT count(*) FROM addon_runtime`); n != 1 {
		t.Fatalf("%d runtimes, want that of subs alone", n)
	}
}

// A check of no problems replaces one with them.
func TestCheckReplacesTheOneBefore(t *testing.T) {
	st := openStore(t)
	ctx := context.Background()
	addInstall(t, st, "subs", 3)
	saveSession(t, st, "subs", v3auth.RuntimeSession{At: at(0), Epoch: 1})
	s := NewRuntimes(st.Q)
	fail := v3auth.CheckOutcome{Status: v3auth.CheckFail, At: at(1), Problems: []v3auth.AddonProblem{
		{Code: "partner_api_down"}, {Field: "bonus_days", Code: "too_big", Message: map[string]string{"ru": "Не больше 30"}}}}
	for _, want := range []v3auth.CheckOutcome{fail, {Status: v3auth.CheckOK, At: at(2)}} {
		if err := s.SaveCheck(ctx, "subs", want); err != nil {
			t.Fatal(err)
		}
		got := runtimeOnly(t, s, "subs").Check
		if got.Status != want.Status || !got.At.Equal(want.At) || !slices.EqualFunc(got.Problems, want.Problems, func(a, b v3auth.AddonProblem) bool {
			return reflect.DeepEqual(a, b)
		}) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
}
