package v3host_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

const (
	worldRef = "acme/subs"
	worldKey = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"
)

// world is a panel over its database with subs installed, on a server whose host is the test: apply
// does what want.json asks, as the host's own does, and starts nothing by itself.
type world struct {
	*hostFiles
	ctx    context.Context
	st     *store.Store
	grants *v3store.Grants
	tokens *v3auth.Tokens
	host   *v3host.Host
	// stop ends the panel's work on want.json.
	stop func()
	// runs is the build the host runs subs by, of epoch; nil while it runs none.
	runs  *v3host.WantInstall
	epoch int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{hostFiles: newHostFiles(t), ctx: context.Background(), st: st}
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, state, source_kind, created_at, updated_at)
		VALUES ('subs', $1, $2, 'community', 3, '1.4.0', $3, $4, 'installing', 'registry', 1, 1)`, worldRef, worldKey, buildOf("1.4.0", 1).Digest, w.manifest("1.4.0"))
	w.start()
	t.Cleanup(func() { w.stop() })
	return w
}

// start is the panel starting over its database and the files that are there.
func (w *world) start() {
	w.table = v3store.NewHostTable()
	w.reader = v3host.NewReader(w.dir, w.table, slog.New(slog.NewTextHandler(w.log, nil)))
	w.reader.Refresh()
	w.table.OnMiss(w.reader.Refresh)
	installs := v3store.NewInstalls(w.st.Q, w.table)
	w.host = v3host.NewHost(v3host.HostOptions{Dir: w.dir, Grants: installs, Reader: w.reader, Wake: func() error { return nil },
		Log: slog.New(slog.DiscardHandler), Now: time.Now})
	w.grants = v3store.NewGrants(v3auth.Hooks{Host: w.host}, w.table, time.Now)
	w.tokens = v3auth.NewTokens(installs, w.grants, v3store.NewTokens(w.st), v3store.NewInteractions(w.st.Q), &v3authtest.Limiter{}, time.Now)
	w.tokens.ObserveHandshakes(w.host)
	ctx, cancel := context.WithCancel(w.ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		w.host.Run(ctx)
	}()
	w.stop = func() {
		cancel()
		<-stopped
	}
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatal(err)
	}
}

// manifest stores the signed manifest of version, once, and gives its hex sha256.
func (w *world) manifest(version string) string {
	w.t.Helper()
	sum := buildOf(version, 1).ManifestSHA256
	w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, $4, $5, $6, 1)
		ON CONFLICT DO NOTHING`, sum, manifestOf(version), make([]byte, 64), worldRef, version, worldKey)
	return sum
}

// approve approves the build of version in slot and asks the host for it.
func (w *world) approve(slot v3auth.GrantSlot, version string) {
	w.t.Helper()
	var approved v3auth.Approved
	manifest := w.manifest(version)
	w.change(func(q *db.Queries) (err error) {
		approved, err = w.grants.Approve(w.ctx, q, v3auth.Approval{IID: "subs", Slot: slot, Grant: v3auth.GrantRecord{Digest: buildOf(version, 1).Digest,
			ManifestSHA256: manifest, ConsentSHA256: strings.Repeat("c", 64), Permissions: addonauth.Grant{"users:read": {Objects: []addonauth.Selector{"all"}}}}})
		return err
	})
	w.ask(*approved.Apply)
}

// ask asks the host for a build. A busy machine may take longer over want.json than the panel waits,
// which then writes it by itself.
func (w *world) ask(apply v3auth.HostApply) {
	w.t.Helper()
	err := w.host.Apply(w.ctx, apply)
	if errors.Is(err, context.DeadlineExceeded) {
		_, err = w.host.WriteWant(w.ctx)
	}
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) change(fn func(q *db.Queries) error) {
	w.t.Helper()
	if err := w.st.Tx(w.ctx, fn); err != nil {
		w.t.Fatal(err)
	}
}

// apply is the host doing what want.json asks of subs: another build or another start is a new epoch.
func (w *world) apply() {
	w.t.Helper()
	want := (&asking{hostFiles: w.hostFiles}).want()
	in, there := want.Installs["subs"]
	switch {
	case !there || !in.Run:
		w.runs = nil
	case w.runs == nil || w.runs.ManifestSHA256 != in.ManifestSHA256:
		w.runs, w.epoch = &in, w.epoch+1
	}
	installs := map[string]any{}
	if w.runs != nil {
		installs["subs"] = map[string]any{"runtime": "container", "addr": "172.30.0.7", "epoch": w.epoch, "digest": w.runs.Digest, "manifest_sha256": w.runs.ManifestSHA256,
			"bootstrap_sha256": secure.SHA256Hex(bootstrapOf(w.epoch)), "status": "running"}
	}
	w.writeJSON(v3host.StateFile, map[string]any{"host_features": []string{"addons-v3"}, "want_gen": want.Gen, "installs": installs,
		"bridge": map[string]any{"subnet": "172.30.0.0/24", "gateway": "172.30.0.1", "stub": "172.30.0.254", "listen_port": 1, "egress_port": 2}})
	w.reader.Refresh()
}

func bootstrapOf(epoch int64) string {
	return v3auth.BootstrapPrefix + strings.Repeat(string(rune('A'+epoch)), v3auth.TokenChars-1) + "A"
}

// handshake is subs asking for a session with the bootstrap of epoch.
func (w *world) handshake(epoch int64) error {
	_, err := w.tokens.Exchange(w.ctx, bootstrapOf(epoch), netip.MustParseAddr("172.30.0.7"))
	return err
}

// wants is what want.json asks of subs, in a word.
func (w *world) wants() string {
	w.t.Helper()
	in := (&asking{hostFiles: w.hostFiles}).want().Installs["subs"]
	back := "nothing"
	if in.Fallback != nil && in.Fallback.ManifestSHA256 == buildOf("1.4.0", 1).ManifestSHA256 {
		back = "1.4.0"
	}
	return fmt.Sprintf("run %t %s rev %d, back to %s", in.Run, in.Version, in.Rev, back)
}

func (w *world) wantWants(when, want string) {
	w.t.Helper()
	if got := w.wants(); got != want {
		w.t.Errorf("%s want.json asks to %s, want %s", when, got, want)
	}
}

// The trust scanner revokes an update while the host starts it (§2.7, §11.5). The build in force is no
// party to it: nobody asks the host for a stop, want.json names the build in force alone again, and it
// is let in once the host is back at it. The update is refused with the reason, and the host hears of
// no handshake of its.
func TestVerdictOnAnUpdateWhileItStarts(t *testing.T) {
	w := newWorld(t)
	w.writeJSON(v3host.StateFile, map[string]any{"host_features": []string{"addons-v3"}})
	w.reader.Refresh()
	w.approve(v3auth.SlotCurrent, "1.4.0")
	w.apply()
	if err := w.handshake(1); err != nil {
		t.Fatalf("the handshake of the installation: %v", err)
	}
	w.approve(v3auth.SlotNext, "1.5.0")
	w.wantWants("with the update approved", "run true 1.5.0 rev 2, back to 1.4.0")
	w.apply()

	var done v3auth.Suspension
	w.change(func(q *db.Queries) (err error) {
		done, err = w.grants.SuspendBuilds(w.ctx, q, "subs", v3auth.Verdict{Reason: v3auth.SuspendRevoked, Manifests: []string{buildOf("1.5.0", 1).ManifestSHA256}})
		return err
	})
	if err := w.grants.AfterSuspend(w.ctx, "subs", done); err != nil {
		t.Fatal(err)
	}
	asked := &asking{hostFiles: w.hostFiles}
	if got := asked.names(v3host.StopDir); len(got) != 0 {
		t.Errorf("the host is asked to stop %q", got)
	}
	w.wantWants("with the update revoked", "run true 1.4.0 rev 1, back to nothing")
	v3authtest.WantSuspended(t, w.handshake(2), v3auth.SuspendRevoked)
	if got := asked.signal(); got.Epoch != 1 {
		t.Errorf("the host hears of a handshake of epoch %d", got.Epoch)
	}

	w.apply()
	if err := w.handshake(3); err != nil {
		t.Fatalf("the handshake of the build in force: %v", err)
	}
	if got := asked.signal(); got.Epoch != 3 || got.ManifestSHA256 != buildOf("1.4.0", 1).ManifestSHA256 {
		t.Errorf("the host hears of %+v", got)
	}
	inst, err := v3store.NewInstalls(w.st.Q, w.table).InstallByIID(w.ctx, "subs")
	if err != nil || inst.State != v3auth.InstallRunning || inst.Grant.Rev != 1 || !inst.Live(time.Now()) {
		t.Errorf("subs is %+v with %+v, %v", inst, inst.Grant, err)
	}
	v3authtest.WantRefusal(t, w.handshake(2), http.StatusConflict, addonauth.CodeEpochStale)
}

// An update the host started takes over at its handshake (§11.5), and the next want.json goes back to
// nothing: the build before is not in force any more. The panel asks the database once for it, whatever
// was approved, and no more for the manifests that lie there.
func TestWantAfterAnUpdateTookOver(t *testing.T) {
	w := newWorld(t)
	w.writeJSON(v3host.StateFile, map[string]any{"host_features": []string{"addons-v3"}})
	w.reader.Refresh()
	w.approve(v3auth.SlotCurrent, "1.4.0")
	w.apply()
	if err := w.handshake(1); err != nil {
		t.Fatal(err)
	}
	w.approve(v3auth.SlotNext, "1.5.0")
	w.apply()
	if err := w.handshake(2); err != nil {
		t.Fatal(err)
	}
	var statements []string
	counted, err := storetest.WithFault(w.ctx, w.st, func(query string) error {
		statements = append(statements, strings.Fields(query)[2])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer counted.Close()
	again := v3host.NewHost(v3host.HostOptions{Dir: w.dir, Grants: v3store.NewInstalls(counted.Q, w.table), Reader: w.reader,
		Wake: func() error { return nil }, Log: slog.New(slog.DiscardHandler), Now: time.Now})
	ctx, cancel := context.WithCancel(w.ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		again.Run(ctx)
	}()
	if _, err := again.WriteWant(ctx); err != nil {
		t.Error(err)
	}
	cancel()
	<-stopped
	w.wantWants("after the handshake", "run true 1.5.0 rev 3, back to nothing")
	if len(statements) == 0 || slices.ContainsFunc(statements, func(s string) bool { return s != "ListAddonsWanted" }) {
		t.Errorf("the database was asked for %q, want what is wanted alone", statements)
	}
}
