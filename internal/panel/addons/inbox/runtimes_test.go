package inbox_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// panel is the control lane and the health over the panel's own database, for the installation
// subs of 1.4.0 with the grant of rev 7.
type panel struct {
	t        *testing.T
	st       *store.Store
	runtimes *v3store.Runtimes
	d        *inbox.Dispatcher
	c        *inbox.Control
	stop     func()
}

const iid = "subs"

var poller = inbox.Grantee{Principal: v3auth.Principal{IID: iid}, Lanes: []string{"control"}}

// pollers reads every credential as the test's addon.
type pollers struct{}

func (pollers) Grantee(context.Context, inbox.Credential) (inbox.Grantee, error) { return poller, nil }

func newPanel(t *testing.T) *panel {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	p := &panel{t: t, st: st, runtimes: v3store.NewRuntimes(st.Q)}
	body := []byte(`{"manifest": 3, "ref": "local/subs"}`)
	sum := sha256.Sum256(body)
	manifest := hex.EncodeToString(sum[:])
	p.exec(`INSERT INTO addon_manifests (sha256, body, ref, version, created_at) VALUES ($1, $2, 'local/subs', '1.4.0', 1)`, manifest, body)
	p.exec(`INSERT INTO addon_installs (iid, ref, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		VALUES ($1, 'local/subs', 'local', 3, '1.4.0', 'sha256:build', $2, 'local', 'running', 1, 1)`, iid, manifest)
	p.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
		VALUES ($1, 'current', 7, 'active', 'sha256:build', $2, repeat('c', 64), 1)`, iid, manifest)
	p.start()
	return p
}

func (p *panel) exec(query string, args ...any) {
	p.t.Helper()
	if _, err := p.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		p.t.Fatalf("%s: %v", query, err)
	}
}

// tx is one transaction of the panel's.
func (p *panel) tx(fn func(ctx context.Context, q *db.Queries) error) {
	p.t.Helper()
	ctx := context.Background()
	if err := p.st.Tx(ctx, func(q *db.Queries) error { return fn(ctx, q) }); err != nil {
		p.t.Fatal(err)
	}
}

// start runs the control lane of a panel that has just started.
func (p *panel) start() {
	p.d = inbox.New(inbox.SystemClock{}, pollers{}, nil)
	p.c = inbox.NewControl(p.d, p.runtimes, inbox.SystemClock{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	over := make(chan struct{})
	go func() {
		p.c.Run(ctx)
		close(over)
	}()
	p.stop = func() {
		p.d.Close()
		cancel()
		<-over
	}
	p.t.Cleanup(p.stop)
}

// poll is a poll of the control lane that waits up to wait.
func (p *panel) poll(wait time.Duration) []inbox.Item {
	p.t.Helper()
	items, err := p.d.Poll(context.Background(), inbox.PollRequest{Grantee: poller, ReadAt: time.Now(),
		Credential: inbox.Credential{Token: "mat_test", Peer: netip.IPv6Loopback()}, Lanes: []string{"control"}, Max: 8, Wait: wait})
	if err != nil {
		p.t.Fatal(err)
	}
	return items
}

// told is what the addon is told once change happened: the kind and the body, which it takes in,
// and the panel has nothing more for it then.
func (p *panel) told(change func()) (kind, body string) {
	p.t.Helper()
	if early := p.poll(0); len(early) != 0 {
		p.t.Fatalf("told before the change: %+v", early)
	}
	change()
	p.c.Wake()
	items := p.poll(20 * time.Second)
	if len(items) != 1 {
		p.t.Fatalf("told %+v, want one item", items)
	}
	if err := p.d.Answer(iid, items[0].Lease, inbox.Answer{OK: true, Result: json.RawMessage(`{}`)}); err != nil {
		p.t.Fatal(err)
	}
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		due, err := p.runtimes.ControlDue(context.Background(), []string{iid})
		if err != nil {
			p.t.Fatal(err)
		}
		if len(due) == 0 {
			return items[0].Kind, string(items[0].Body)
		}
		if time.Since(start) > 10*time.Second {
			p.t.Fatalf("after the answer %+v is due", due)
		}
	}
}

// What the database has for an addon reaches it once, over the store the panel runs with: a
// changed grant, saved settings, the move of its data after an update, and what it was not told
// before the panel started anew. The same rows make its health.
func TestControlLaneOverTheDatabase(t *testing.T) {
	p := newPanel(t)
	want := func(kind, body, wantKind, wantBody string) {
		t.Helper()
		if kind != wantKind || body != wantBody {
			t.Fatalf("told %s %s, want %s %s", kind, body, wantKind, wantBody)
		}
	}
	session := v3auth.RuntimeSession{At: time.Now(), Epoch: 1, SDK: "go/1.0.0", Lanes: poller.Lanes, GrantRev: 7}
	if _, err := p.runtimes.SaveSession(context.Background(), p.st.Q, iid, session); err != nil {
		t.Fatal(err)
	}
	kind, body := p.told(func() { p.exec(`UPDATE addon_grants_v3 SET rev = 8`) })
	want(kind, body, "grant.changed", `{"rev":8}`)
	kind, body = p.told(func() {
		p.tx(func(ctx context.Context, q *db.Queries) error { return p.runtimes.SettingsSaved(ctx, q, iid, 4) })
	})
	want(kind, body, "settings.changed", `{"rev":4}`)
	kind, body = p.told(func() {
		p.tx(func(ctx context.Context, q *db.Queries) error { return p.runtimes.PlanMigration(ctx, q, iid) })
		p.exec(`UPDATE addon_installs SET version = '1.5.0'`) // the update took over
	})
	want(kind, body, "lifecycle.migrate", `{"from":"1.4.0","to":"1.5.0"}`)

	p.poll(0) // its lane is live
	list, err := inbox.NewHealths(p.d, p.runtimes, nil, inbox.SystemClock{}).HealthList(context.Background(), []string{iid, "fresh"})
	if got, ok := list[iid]; err != nil || len(list) != 1 || !ok || got.Shown(got.State) != v3auth.InstallRunning || got.Session.SDK != "go/1.0.0" {
		t.Fatalf("health %+v, %v", list, err)
	}

	p.stop()
	p.exec(`UPDATE addon_grants_v3 SET rev = 9`)
	p.start()
	kind, body = p.told(func() {})
	want(kind, body, "grant.changed", `{"rev":9}`)
}
