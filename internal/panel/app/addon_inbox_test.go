package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
)

// inboxAddon is own-bot at work: the panel serves its listener and runs the workers of addons v3,
// and the addon comes over TCP, as its SDK does. It gets the event of every new subscription.
type inboxAddon struct {
	*hostedAddon
	url   string
	token string
	// stop stops the listener as the panel's stop does and gives what serving it ended in.
	stop func() error
}

func newInboxAddon(t *testing.T) *inboxAddon {
	t.Helper()
	a := &inboxAddon{hostedAddon: newHostedAddon(t, true)}
	ctx := context.Background()
	if err := domain.Seed(ctx, a.st, a.clock()); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`UPDATE addon_installs SET state = 'installing'`,
		`UPDATE addon_grants_v3 SET permissions = '{"events.users:read": {"objects": ["all"]}, "users:read": {"objects": ["all"]}}', events = '{user.created}'`} {
		if _, err := a.st.DB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := v3store.StartEventCursor(ctx, a.st.Q, "own-bot", a.clock()); err != nil {
		t.Fatal(err)
	}
	a.serve()
	return a
}

// serve runs the listener and the workers until the test ends.
func (a *inboxAddon) serve() {
	a.t.Helper()
	// A port that was free a moment ago: the listener takes an address, as MIKAN_ADDONS_LISTEN has it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		a.t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		a.t.Fatal(err)
	}
	a.url = "http://" + addr
	ctx, cancel := context.WithCancel(context.Background())
	served, worked := make(chan error, 1), make(chan struct{})
	go func() { served <- a.p.addonServer([]netip.AddrPort{netip.MustParseAddrPort(addr)}).run(ctx) }()
	go func() {
		defer close(worked)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	a.stop = func() error {
		cancel()
		err := <-served
		served <- err // for the cleanup after a stop of the test's own
		return err
	}
	a.t.Cleanup(func() {
		if err := a.stop(); err != nil {
			a.t.Errorf("the listener: %v", err)
		}
		<-worked
	})
	for range 1000 {
		if c, err := net.Dial("tcp", addr); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.t.Fatal("nobody listens")
}

// tcpAnswer is an answer of the addon listener.
type tcpAnswer struct {
	status int
	body   string
	err    error
}

// post sends the addon's request; the session token goes with it once there is one.
func (a *inboxAddon) post(path, body string) tcpAnswer {
	req, err := http.NewRequest(http.MethodPost, a.url+"/api/v1/addon"+path, strings.NewReader(body))
	if err != nil {
		return tcpAnswer{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	if a.token == "" {
		req.Header.Set("Authorization", v3auth.BootstrapScheme+addonHostBootstrap(1))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return tcpAnswer{err: err}
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return tcpAnswer{status: resp.StatusCode, body: string(raw), err: err}
}

func (a *inboxAddon) want(got tcpAnswer, status int) {
	a.t.Helper()
	if got.err != nil || got.status != status {
		a.t.Fatalf("%d %s %v, want %d", got.status, got.body, got.err, status)
	}
}

// signIn is the handshake, whose lanes it gives.
func (a *inboxAddon) signIn() []string {
	a.t.Helper()
	got := a.post("/session", `{"sdk": "go/1.0.0", "addon_api": ["3.0"]}`)
	a.want(got, http.StatusOK)
	var session struct {
		Token string
		Inbox struct{ Lanes []string }
	}
	if err := json.Unmarshal([]byte(got.body), &session); err != nil {
		a.t.Fatal(err)
	}
	a.token = session.Token
	return session.Inbox.Lanes
}

// inboxItem is an item as the addon reads it.
type inboxItem struct {
	ID    json.RawMessage
	Lease string
	Kind  string
	Body  json.RawMessage
}

// poll is a poll of lane that waits as long as a poll may, in a goroutine of its own. The panel has
// it once poll returns: what an earlier poll left of the life of its lane is over before.
func (a *inboxAddon) poll(lane string) <-chan tcpAnswer {
	a.t.Helper()
	for a.p.AddonInbox.Live("own-bot", lane) {
		time.Sleep(50 * time.Millisecond)
	}
	answered := make(chan tcpAnswer, 1)
	go func() { answered <- a.post("/inbox/poll", `{"lanes": ["`+lane+`"], "max": 10, "wait_ms": 25000}`) }()
	for range 2000 {
		if a.p.AddonInbox.Live("own-bot", lane) {
			return answered
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.t.Fatalf("no poll serves %s", lane)
	return nil
}

// item is the one item the poll p got, before its wait is over.
func (a *inboxAddon) item(p <-chan tcpAnswer) inboxItem {
	a.t.Helper()
	select {
	case got := <-p:
		a.want(got, http.StatusOK)
		var out struct{ Items []inboxItem }
		if err := json.Unmarshal([]byte(got.body), &out); err != nil || len(out.Items) != 1 {
			a.t.Fatalf("the poll got %s", got.body)
		}
		return out.Items[0]
	case <-time.After(20 * time.Second):
		a.t.Fatal("the poll still waits")
		return inboxItem{}
	}
}

// subscribe makes a subscription, which the feed of events hears of.
func (a *inboxAddon) subscribe(name string) {
	a.t.Helper()
	tariffs, err := a.st.Q.ListTariffs(context.Background())
	if err != nil {
		a.t.Fatal(err)
	}
	if _, err := a.p.users.Create(context.Background(), domain.CreateInput{Name: name, TariffID: tariffs[0].ID}); err != nil {
		a.t.Fatal(err)
	}
}

// change is a change of the grant in one transaction.
func (a *inboxAddon) change(fn func(ctx context.Context, q *db.Queries) error) {
	a.t.Helper()
	ctx := context.Background()
	if err := a.st.Tx(ctx, func(q *db.Queries) error { return fn(ctx, q) }); err != nil {
		a.t.Fatal(err)
	}
}

// An addon works through its inbox as the panel wires it: the handshake runs the installation and
// tells its lanes, the panel's own events wake the poll that waits for them, a change of the grant
// reaches it by the control lane, and by all of that it does well until the host tells that its
// container keeps starting over. A suspension ends the poll that waits and the lanes with it.
func TestAddonWorksThroughItsInbox(t *testing.T) {
	a := newInboxAddon(t)
	ctx := context.Background()
	if lanes := a.signIn(); !slices.Equal(lanes, []string{"control", "events"}) {
		t.Fatalf("the lanes are %v", lanes)
	}
	health := func() string {
		t.Helper()
		h, err := a.p.AddonHealths.Health(ctx, "own-bot")
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%s %v %s", h.Shown(h.State), h.Degraded, h.Session.SDK)
	}
	if got := health(); got != "degraded [lane_silent] go/1.0.0" {
		t.Errorf("before the first poll it is %s", got)
	}

	p := a.poll("events")
	a.subscribe("Ann")
	event := a.item(p)
	if event.Kind != "event" || !strings.Contains(string(event.Body), `"type":"user.created"`) || strings.Contains(string(event.Body), "Ann") {
		t.Errorf("the event is %s %s", event.Kind, event.Body)
	}
	a.want(a.post("/inbox/ack", fmt.Sprintf(`{"lane": "events", "upto": %s}`, event.ID)), http.StatusOK)

	p = a.poll("control")
	a.change(func(ctx context.Context, q *db.Queries) error {
		inst, err := v3store.NewInstalls(q, a.p.AddonHost).InstallByIID(ctx, "own-bot")
		if err != nil {
			return err
		}
		narrower := inst.Grant.Permissions
		delete(narrower, "users:read")
		_, err = a.p.AddonGrants.Narrow(ctx, q, "own-bot", v3auth.Change{BaseRev: inst.Grant.Rev, Permissions: narrower})
		return err
	})
	a.p.AddonControl.Wake()
	news := a.item(p)
	if news.Kind != "grant.changed" || string(news.Body) != `{"rev":2}` {
		t.Errorf("the addon is told %s %s", news.Kind, news.Body)
	}
	a.want(a.post("/inbox/"+news.Lease, `{"ok": true, "result": {}}`), http.StatusNoContent)

	p = a.poll("control")
	if got := health(); got != "running [] go/1.0.0" {
		t.Errorf("at work it is %s", got)
	}
	a.says(v3host.HealthFile, fmt.Sprintf(`{"format": 1, "at": %d, "net": {"ok": true}, "installs": {"own-bot": {"status": "running", "restarts_10m": 2, "oom_10m": 0}}}`,
		time.Now().UnixMilli()))
	a.p.addonReader.Refresh()
	if got := health(); got != "degraded [restarts] go/1.0.0" {
		t.Errorf("with its container started over it is %s", got)
	}
	var done v3auth.Suspension
	a.change(func(ctx context.Context, q *db.Queries) (err error) {
		done, err = a.p.AddonGrants.Suspend(ctx, q, "own-bot", v3auth.SuspendAdmin, 0)
		return err
	})
	stopped := make(chan error, 1)
	go func() { stopped <- a.p.AddonGrants.AfterSuspend(ctx, "own-bot", done) }()
	select {
	case got := <-p:
		a.want(got, http.StatusUnauthorized)
	case err := <-stopped:
		t.Fatalf("the host answered before the poll ended: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("the poll outlives the suspension")
	}
	if a.p.AddonInbox.Live("own-bot", "control") {
		t.Error("a suspended installation takes work")
	}
	request := hears(a.hostedAddon, v3host.StopDir+"/own-bot", func(r v3host.StopRequest) bool { return r.ID != "" })
	a.says(v3host.StopsFile, fmt.Sprintf(`{"format": 1, "stops": {"own-bot": {"id": %q, "by": "panel", "at": %d, "nft": false, "container": false, "req": %q, "req_at": %d}}}`,
		request.ID, request.At, request.ID, request.At))
	if err := <-stopped; err != nil {
		t.Errorf("the host has stopped it: %v", err)
	}
}

// The panel stops without waiting out the polls: each ends at once with no items, which is no
// failure to the SDK, and the listener with them.
func TestAddonListenerStopEndsThePolls(t *testing.T) {
	a := newInboxAddon(t)
	a.signIn()
	polls := []<-chan tcpAnswer{a.poll("events"), a.poll("control")}
	start := time.Now()
	if err := a.stop(); err != nil {
		t.Fatalf("the listener stopped with %v", err)
	}
	if took := time.Since(start); took >= addonListenerShutdown {
		t.Errorf("the listener took %v to stop", took)
	}
	for _, p := range polls {
		if got := <-p; got.err != nil || got.status != http.StatusOK || strings.TrimSpace(got.body) != `{"items":[]}` {
			t.Errorf("a poll ended in %d %s, %v", got.status, got.body, got.err)
		}
	}
}

// Without MIKAN_ADDONS_LISTEN nothing of the inbox runs in the background.
func TestNoAddonWorkersWhereAddonsV3AreOff(t *testing.T) {
	if h := newHarness(t); len(h.p.addonV3Workers) != 0 {
		t.Errorf("%d workers of addons v3", len(h.p.addonV3Workers))
	}
}
