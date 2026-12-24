package app

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mikan/internal/fsutil"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// addonHostAddr is the addon listener of the tests of the host's files, for a process of the admin's.
const addonHostAddr = "127.0.0.1:9311"

// hostedAddon is own-bot, the admin's own process, installed in the panel of a test and kept by a host
// that is the test: it writes its files in dir. Its build is the manifest the admin approved, {}.
type hostedAddon struct {
	*harness
	dir     string
	build   string  // the hex sha256 of the manifest
	options Options // the panel's
}

// newHostedAddon starts a panel with addons v3 on or off, on whose server the host has written
// own-bot down in epoch 1 already, and approves its build in the database.
func newHostedAddon(t *testing.T, on bool) *hostedAddon {
	t.Helper()
	data := t.TempDir()
	a := &hostedAddon{dir: filepath.Join(data, "addons"), build: secure.SHA256Hex("{}")}
	if err := os.MkdirAll(filepath.Join(a.dir, "v3"), 0o755); err != nil {
		t.Fatal(err)
	}
	a.harness = &harness{t: t}
	a.runs(1)
	a.harness = newHarness(t, func(o *Options) {
		o.AddonsV3, o.DataDir = on, data
		a.options = *o
	})
	for _, q := range []string{
		`INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
			VALUES (encode(sha256('{}'::bytea), 'hex'), '{}', 'local/own-bot', '1.0.0', 1)`,
		`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			SELECT 'own-bot', ref, 'local', 3, version, 'sha256:' || sha256, sha256, 'local', 'running', 1, 1 FROM addon_manifests`,
		`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, approved_at)
			SELECT iid, 'current', 1, 'active', digest, manifest_sha256, repeat('c', 64), '{"users:read": {"objects": ["all"]}}', 1
			FROM addon_installs WHERE protocol = 3`,
	} {
		if _, err := a.st.DB.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	return a
}

// restart is the panel starting over on the same server.
func (a *hostedAddon) restart() {
	a.t.Helper()
	p, err := NewPanel(a.st, a.options)
	if err != nil {
		a.t.Fatal(err)
	}
	a.p = p
}

// addonHostBootstrap is the bootstrap the host issued in epoch.
func addonHostBootstrap(epoch int) string {
	return v3auth.BootstrapPrefix + strings.Repeat(string(rune('A'+epoch)), v3auth.TokenChars-1) + "A"
}

// says is the host writing data into its file name.
func (a *hostedAddon) says(name, data string) {
	a.t.Helper()
	if err := fsutil.WriteFileAtomic(filepath.Join(a.dir, filepath.FromSlash(name)), []byte(data), 0o600); err != nil {
		a.t.Fatal(err)
	}
}

// runs is the host writing down that own-bot runs in epoch.
func (a *hostedAddon) runs(epoch int) {
	a.t.Helper()
	a.says("state.json", fmt.Sprintf(`{"adapters": {}, "host_features": ["addons-v3"], "installs": {"own-bot": {"runtime": "external", "owner": "bot",
		"addr": "127.0.0.1", "epoch": %d, "digest": "sha256:%s", "manifest_sha256": "%s", "bootstrap_sha256": "%s", "status": "running"}}}`,
		epoch, a.build, a.build, secure.SHA256Hex(addonHostBootstrap(epoch))))
}

// handshake is own-bot asking for a session with the bootstrap of epoch.
func (a *hostedAddon) handshake(epoch int) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://"+addonHostAddr+"/api/v1/addon/session", strings.NewReader(`{"sdk":"go","addon_api":["3.0"]}`))
	r.RemoteAddr = "127.0.0.1:40000"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", v3auth.BootstrapScheme+addonHostBootstrap(epoch))
	w := httptest.NewRecorder()
	addonListener([]netip.AddrPort{netip.MustParseAddrPort(addonHostAddr)}, a.p.addonsAPI, slog.New(slog.DiscardHandler)).ServeHTTP(w, r)
	return w
}

func (a *hostedAddon) wantHandshake(epoch, status int, code string) {
	a.t.Helper()
	if got := a.handshake(epoch); got.Code != status || !strings.Contains(got.Body.String(), code) {
		a.t.Fatalf("the handshake of epoch %d: %d %s, want %d %s", epoch, got.Code, got.Body, status, code)
	}
}

// The panel reads the host's files before its listener opens (§5.1): an addon that ran before a
// restart of the panel gets its session at the first knock. One the host starts anew afterwards gets
// it as well, whenever the panel looked last, and the epoch before is stale.
func TestPanelReadsTheAddonHostBeforeItListens(t *testing.T) {
	a := newHostedAddon(t, true)
	if got := a.p.addonReader.HostFeatures(); len(got) != 1 || got[0] != "addons-v3" {
		t.Errorf("features %q", got)
	}
	a.wantHandshake(1, http.StatusOK, v3auth.AccessPrefix)
	a.runs(2)
	a.wantHandshake(2, http.StatusOK, v3auth.AccessPrefix)
	a.wantHandshake(1, http.StatusConflict, "epoch_stale")
	a.wantHandshake(3, http.StatusUnauthorized, "bootstrap_invalid")
}

// An addon that was stopped on the server while the panel was down is suspended before the listener
// opens (§4.9): its first knock is answered with the reason, not as that of an addon nobody knows.
func TestPanelTakesInAStopBeforeItListens(t *testing.T) {
	a := newHostedAddon(t, true)
	a.says(v3host.StopsFile, `{"format": 1, "stops": {"own-bot": {"id": "m", "by": "cli", "at": 1, "nft": false, "container": false}}}`)
	a.restart()
	a.wantHandshake(1, http.StatusForbidden, "emergency_stop")
}

// Addons v3 are off without MIKAN_ADDONS_LISTEN: the panel reads nothing of their host, which it has
// no worker for, and tells of no feature of it.
func TestPanelReadsNoAddonHostWhereAddonsV3AreOff(t *testing.T) {
	a := newHostedAddon(t, false)
	if a.p.AddonHost.Loaded() || len(a.p.addonReader.HostFeatures()) != 0 || len(a.p.addonV3Workers) != 0 {
		t.Fatalf("loaded %t, features %q, %d workers", a.p.AddonHost.Loaded(), a.p.addonReader.HostFeatures(), len(a.p.addonV3Workers))
	}
	a.wantHandshake(1, http.StatusUnauthorized, "bootstrap_invalid")
	a.says(v3host.StateFile, `{"adapters": {}, "v3_off": {"code": "no_seccomp"}}`)
	if off := a.p.addonReader.Off(); off != v3host.V3OffCodeNoSeccomp || a.p.AddonHost.Loaded() {
		t.Errorf("off %q, loaded %t", off, a.p.AddonHost.Loaded())
	}
}

// The workers of addons v3 follow the host while nobody knocks: the mark of a stop from the server's
// console suspends the installation, and a new numbering of the epochs reaches the approved update
// (v3store.Grants.FollowHostEpochs), at the start of the panel and after a change.
func TestAddonWorkersFollowTheHost(t *testing.T) {
	a := newHostedAddon(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	exec := func(q string) {
		t.Helper()
		if _, err := a.st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	// approvedIn waits for the update to become one of epoch, while done tells of the rest.
	approvedIn := func(epoch int64, done func() bool) {
		t.Helper()
		var approved int64
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if err := a.st.DB.QueryRowContext(ctx, `SELECT approved_epoch FROM addon_grants_v3 WHERE slot = 'next'`).Scan(&approved); err != nil {
				t.Fatal(err)
			}
			if approved == epoch && done() {
				return
			}
		}
		t.Fatalf("the update is approved in epoch %d, want %d; the host runs %+v", approved, epoch, a.p.AddonHost.Snapshot())
	}
	exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at, approved_epoch)
		SELECT iid, 'next', 2, state, digest, manifest_sha256, consent_sha256, 2, 9 FROM addon_grants_v3`)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	approvedIn(0, func() bool { return true })
	exec(`UPDATE addon_grants_v3 SET approved_epoch = 9 WHERE slot = 'next'`)
	a.runs(3)
	a.says("v3/stops.json", `{"format": 1, "stops": {"own-bot": {"id": "m", "by": "cli", "at": 1, "nft": false, "container": false}}}`)
	approvedIn(2, func() bool {
		var state string
		if err := a.st.DB.QueryRowContext(ctx, `SELECT state FROM addon_installs WHERE iid = 'own-bot'`).Scan(&state); err != nil {
			t.Fatal(err)
		}
		return state == "suspended"
	})
	a.wantHandshake(3, http.StatusForbidden, "emergency_stop")
}

// hears waits for the panel to write its file name so that accept takes it, and gives what it says. The
// wake of the host is outside of the directory of the addons.
func hears[T any](a *hostedAddon, name string, accept func(T) bool) T {
	a.t.Helper()
	var said T
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var form T
		data, err := os.ReadFile(filepath.Join(a.dir, filepath.FromSlash(name)))
		if err == nil && json.Unmarshal(data, &form) == nil {
			if said = form; accept(said) {
				return said
			}
		}
	}
	a.t.Fatalf("%s says %+v", name, said)
	return said
}

// The panel asks the host for what the grants say (§4.9, §11.5): own-bot is in want.json as the panel
// starts, with its manifest beside it and the host woken, and its handshake is told of. Suspended, it
// is asked to stop by a request of its own, which the suspension waits for; resumed, it is started
// again in spite of the mark that stop has left.
func TestPanelAsksTheAddonHost(t *testing.T) {
	a := newHostedAddon(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	t.Cleanup(func() {
		cancel()
		<-stopped
	})
	runs := func(run bool, lift string) func(v3host.Want) bool {
		return func(w v3host.Want) bool {
			in, there := w.Installs["own-bot"]
			return there && in.Run == run && in.Lift == lift && in.ManifestSHA256 == a.build && in.Tier == "local"
		}
	}
	hears(a, v3host.WantFile, runs(true, ""))
	if manifest, err := os.ReadFile(filepath.Join(a.dir, filepath.FromSlash(v3host.ManifestDir), a.build)); err != nil || string(manifest) != "{}" {
		t.Errorf("its manifest is %q, %v", manifest, err)
	}
	hears(a, "../update/request", func(request map[string]string) bool { return request["do"] == "addons" })
	a.wantHandshake(1, http.StatusOK, v3auth.AccessPrefix)
	hears(a, v3host.HandshakeDir+"/own-bot.json", func(h v3host.Handshake) bool { return h.Epoch == 1 && h.ManifestSHA256 == a.build })

	change := func(fn func(q *db.Queries) error) {
		t.Helper()
		if err := a.st.Tx(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	var done v3auth.Suspension
	change(func(q *db.Queries) (err error) {
		done, err = a.p.AddonGrants.Suspend(ctx, q, "own-bot", v3auth.SuspendEmergencyStop, 0)
		return err
	})
	answer := make(chan error, 1)
	go func() { answer <- a.p.AddonGrants.AfterSuspend(ctx, "own-bot", done) }()
	request := hears(a, v3host.StopDir+"/own-bot", func(r v3host.StopRequest) bool { return r.ID != "" })
	hears(a, v3host.WantFile, runs(false, ""))
	a.says(v3host.StopsFile, fmt.Sprintf(`{"format": 1, "stops": {"own-bot": {"id": %q, "by": "panel", "at": %d, "nft": false, "container": false, "req": %q, "req_at": %d}}}`,
		request.ID, request.At, request.ID, request.At))
	if err := <-answer; err != nil {
		t.Fatalf("the host has stopped it: %v", err)
	}

	var apply *v3auth.HostApply
	change(func(q *db.Queries) (err error) {
		apply, err = a.p.AddonGrants.Resume(ctx, q, "own-bot", 0)
		return err
	})
	if err := a.p.addonV3Host.Apply(ctx, *apply); err != nil {
		t.Fatal(err)
	}
	if want := hears(a, v3host.WantFile, runs(true, request.ID)); want.Gen <= request.At {
		t.Errorf("the start is of %d, the stop of %d", want.Gen, request.At)
	}
}
