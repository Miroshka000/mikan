package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/store/db"
)

// What changes between the window an admin saw and the end of his approval.

// inTx runs change in a transaction, as a handler of another request does.
func (w *v3World) inTx(change func(ctx context.Context, q *db.Queries) error) {
	w.t.Helper()
	ctx := context.Background()
	if err := w.st.Tx(ctx, func(q *db.Queries) error { return change(ctx, q) }); err != nil {
		w.t.Error(err)
	}
}

// order approves version of ref by the window of now, with what the admin confirms in confirm.
func (w *v3World) order(ref, version string, confirm func()) v3install.Order {
	w.t.Helper()
	found, err := w.shelf.index(w.st.Q).Lookup(context.Background(), ref, version)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.orderOf(v3install.Request{Version: found.Verified, Indexes: found.Indexes, By: 1}, confirm)
}

func (w *v3World) orderOf(r v3install.Request, confirm func()) v3install.Order {
	w.t.Helper()
	win, err := w.installer().Window(context.Background(), r, spec.LangEn)
	if err != nil {
		w.t.Fatal(err)
	}
	return v3install.Order{Request: r, ConsentSHA256: win.ConsentSHA256, Ack: true, Confirm: func(context.Context, spec.Danger) error {
		confirm()
		return nil
	}}
}

func hostApplies(calls []string) bool {
	return slices.ContainsFunc(calls, func(s string) bool { return strings.HasPrefix(s, "host.Apply") })
}

// A window seen before the admin stopped the addon does not start it again: neither the build in force
// approved again nor an update. The window of now says that it is suspended, and its approval lifts that.
func TestApprovalOfAWindowBeforeAStop(t *testing.T) {
	w := newMarketWorld(t)
	w.installed(tools, "0.2.0")
	w.runs("tools", "current", 1)
	again, update := w.window(tools, "0.2.0"), w.window(tools, "0.1.0")
	if again.Suspended != nil {
		t.Errorf("a running addon is told suspended: %+v", again.Suspended)
	}
	expect(t, "the stop", w.admin(http.MethodPost, addonInstallsPath+"/tools/suspend", `{"reason": "emergency_stop"}`), http.StatusOK, "")
	w.outside.asked()
	expect(t, "the build in force again", w.approveHash(tools, "0.2.0", again.ConsentSHA256, `, "ack": true`), http.StatusConflict, "permissions_changed")
	expect(t, "an update", w.approveHash(tools, "0.1.0", update.ConsentSHA256, `, "ack": true`), http.StatusConflict, "permissions_changed")
	if calls := w.outside.asked(); hostApplies(calls) {
		t.Errorf("the host was asked %q", calls)
	}
	if n := w.count(`SELECT count(*) FROM addon_installs WHERE iid = 'tools' AND state = 'suspended'`); n != 1 {
		t.Error("it is suspended no more")
	}
	now := w.window(tools, "0.2.0")
	if now.Suspended == nil || now.Suspended.Reason != "emergency_stop" {
		t.Fatalf("the window of now says %+v", now.Suspended)
	}
	expect(t, "by the window of now", w.approveHash(tools, "0.2.0", now.ConsentSHA256, `, "ack": true`), http.StatusOK, "")
}

// The undoing of an approval gives the build in force its grant back, and a suspended installation its
// state; one that somebody else changed while the host was asked stays.
func TestUndoneApprovalLeavesTheStateOfOthers(t *testing.T) {
	starts := func(w *v3World) { w.runs("tools", "current", 1) }
	for state, c := range map[string]struct {
		before, meanwhile func(w *v3World)
	}{
		"suspended": {func(w *v3World) {
			w.inTx(func(ctx context.Context, q *db.Queries) error {
				_, err := w.grants.Suspend(ctx, q, "tools", v3auth.SuspendAdmin, 1)
				return err
			})
		}, func(*v3World) {}},
		"stopped": {starts, func(w *v3World) {
			w.inTx(func(ctx context.Context, q *db.Queries) error {
				_, err := w.grants.Stop(ctx, q, "tools", 1)
				return err
			})
		}},
		"crashloop": {starts, func(w *v3World) {
			w.inTx(func(ctx context.Context, q *db.Queries) error {
				_, err := w.grants.HostHalted(ctx, q, "tools", v3auth.HostHalt{State: v3auth.InstallCrashloop})
				return err
			})
		}},
		"running": {func(*v3World) {}, starts},
	} {
		t.Run(state, func(t *testing.T) {
			w := newMarketWorld(t)
			w.installed(tools, "0.2.0")
			c.before(w)
			before, _ := w.grantSlot("tools", "current")
			w.outside.applyErr = errors.New("the disk is full")
			w.outside.onApply = func() { c.meanwhile(w) }
			expect(t, "the approval", w.approve(tools, "0.2.0", `, "ack": true`), http.StatusInternalServerError, "host_failed")
			if n := w.count(`SELECT count(*) FROM addon_installs WHERE iid = 'tools' AND state = $1`, state); n != 1 {
				t.Error("the state is another one")
			}
			after, _ := w.grantSlot("tools", "current")
			if after.State != before.State || after.ConsentSha256 != before.ConsentSha256 || after.Rev <= before.Rev {
				t.Errorf("the grant is %+v, was %+v", after, before)
			}
		})
	}
}

// The transaction of an approval judges all of it anew: what changed while the admin typed his password
// is refused, nothing is written and the host is not asked.
func TestApprovalIsJudgedAnewInItsTransaction(t *testing.T) {
	for name, c := range map[string]struct {
		version string // of tools, where 0.2.0 runs
		change  func(w *v3World)
		status  int
		code    string
	}{
		"another grant": {"0.1.0", func(w *v3World) { w.exec(`UPDATE addon_grants_v3 SET rev = rev + 1 WHERE iid = 'tools'`) },
			http.StatusConflict, "permissions_changed"},
		"a stop": {"0.2.0", func(w *v3World) {
			w.inTx(func(ctx context.Context, q *db.Queries) error {
				_, err := w.grants.Suspend(ctx, q, "tools", v3auth.SuspendEmergencyStop, 1)
				return err
			})
		}, http.StatusConflict, "permissions_changed"},
		"an index out of date": {"0.1.0", func(w *v3World) { w.clock.Add(int64((30 * 24 * time.Hour).Seconds())) },
			http.StatusServiceUnavailable, "catalog_stale"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newMarketWorld(t)
			w.installed(tools, "0.2.0")
			w.runs("tools", "current", 1)
			before, _ := w.grantSlot("tools", "current")
			lines := w.lines("addon.approved")
			w.outside.asked()
			_, err := w.installer().Install(context.Background(), w.order(tools, c.version, func() { c.change(w) }))
			if status, code := giveRefusal(err); status != c.status || code != c.code {
				t.Errorf("%v", err)
			}
			after, _ := w.grantSlot("tools", "current")
			if _, waits := w.grantSlot("tools", "next"); waits || after.ConsentSha256 != before.ConsentSha256 || w.lines("addon.approved") != lines {
				t.Error("a refused approval is written")
			}
			if calls := w.outside.asked(); hostApplies(calls) {
				t.Errorf("the host was asked %q", calls)
			}
		})
	}
}

// Another key signs the same ref with no rotation between the two: it is another addon (Т9, §2.6),
// installed beside the first, and never an update of it.
func TestAnotherPublishersVersionIsAnotherInstallation(t *testing.T) {
	w := newMarketWorld(t)
	signed := func(by string) v3install.Request {
		key := v3trusttest.Key(by)
		body := v3trusttest.Write(v3trusttest.Manifest("me/mine", "1.0.0", key))
		v, err := v3trust.LinkLocal(body, []byte(v3trusttest.SigText(addontrust.ContextManifest, key, body)))
		if err != nil {
			t.Fatal(err)
		}
		return v3install.Request{Version: v, By: 1}
	}
	install := func(r v3install.Request) v3install.Done {
		t.Helper()
		done, err := w.installer().Install(context.Background(), w.orderOf(r, func() {}))
		if err != nil {
			t.Fatal(err)
		}
		return done
	}
	first := install(signed("me"))
	before, _ := w.grantSlot(first.IID, "current")

	named := signed("other")
	named.IID = first.IID
	_, err := w.installer().Window(context.Background(), named, spec.LangEn)
	if status, code := giveRefusal(err); status != http.StatusConflict || code != "publisher_mismatch" {
		t.Errorf("as an update of the first: %v", err)
	}
	if second := install(signed("other")); second.IID == first.IID || second.Slot != v3auth.SlotCurrent {
		t.Errorf("the second is %+v, the first %+v", second, first)
	}
	after, _ := w.grantSlot(first.IID, "current")
	if _, waits := w.grantSlot(first.IID, "next"); waits || after.Rev != before.Rev || after.ManifestSha256 != before.ManifestSha256 {
		t.Error("the first installation is touched")
	}
}

// Two addons that ask to hold the bot are approved at once: one gets it (Р37).
func TestTwoHoldersApprovedAtOnce(t *testing.T) {
	w := newMarketWorld(t)
	w.shelf.put(shelfRegistry, asks(v3trusttest.Registry(w.now()), notes, asksHolder))
	w.shelf.put(shelfSource, asks(v3trusttest.Source(w.now()), tools, asksHolder))
	var confirmed, done sync.WaitGroup
	confirmed.Add(2)
	together := func() {
		confirmed.Done()
		confirmed.Wait()
	}
	orders := []v3install.Order{w.order(notes, notesNew, together), w.order(tools, "0.2.0", together)}
	errs := make([]error, len(orders))
	installer := w.installer() // one for both, as the panel has it
	for i, o := range orders {
		done.Go(func() { _, errs[i] = installer.Install(context.Background(), o) })
	}
	done.Wait()
	refused := errs[0]
	if refused == nil {
		refused = errs[1]
	}
	if _, code := giveRefusal(refused); code != "holder_taken" || errs[0] != nil && errs[1] != nil {
		t.Errorf("approved with %v and %v", errs[0], errs[1])
	}
	if n := w.left(); n != 2 { // the installation of one and its grant
		t.Errorf("%d rows are left of the two", n)
	}
}
