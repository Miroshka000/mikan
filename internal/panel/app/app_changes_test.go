package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/serve"
	"mikan/internal/subrelay"
)

// changesReply is the answer of GET app/changes.
type changesReply struct {
	Changed bool   `json:"changed"`
	Version string `json:"version"`
	Next    int    `json:"next"`
}

// changesApp is a panel with the default servers and a subscription the Mikan app fetches,
// for the tests of GET app/changes.
type changesApp struct {
	*keyHarness
	u  db.User
	hd map[string]string // what the app sends with every request
}

func newChangesApp(t *testing.T) *changesApp {
	t.Helper()
	k := newKeyHarness(t)
	ctx := context.Background()
	tariffs, err := k.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return k.now }
	u, err := domain.NewUsers(k.st, domain.NewPool(k.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	return &changesApp{keyHarness: k, u: u,
		hd: map[string]string{"User-Agent": "mihomo/1.19.32 Mikan/1.5.0", apps.OwnHeader: "mikan/1.5.0", "X-Hwid": "pixel-8-a1b2", "X-Device-Os": "Android"}}
}

// fetch is the app's fetch of the subscription, asking for the servers' version: X-Mikan-Conn.
func (c *changesApp) fetch() string {
	c.t.Helper()
	hd := maps.Clone(c.hd)
	hd[apps.FeaturesHeader] = "groups, conn"
	resp, body := c.do(http.MethodGet, "/"+subPath+"/"+c.u.SubToken, nil, hd)
	v := resp.Header.Get(serve.ConnHeader)
	if _, _, ok := serve.ParseConnVersion(v); resp.StatusCode != http.StatusOK || !ok {
		c.t.Fatalf("fetch: %d %q\n%.300s", resp.StatusCode, v, body)
	}
	return v
}

// changes asks GET app/changes with query ("?since=…").
func (c *changesApp) changes(query string) changesReply {
	c.t.Helper()
	resp, body := c.do(http.MethodGet, "/"+subPath+"/"+c.u.SubToken+"/app/changes"+query, nil, c.hd)
	var out changesReply
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "no-store" || json.Unmarshal(body, &out) != nil {
		c.t.Fatalf("changes%s: %d %v %s", query, resp.StatusCode, resp.Header, body)
	}
	return out
}

// The app learns at its next question that its servers changed: a port, a REALITY site, the
// address it connects to, with the version its next fetch carries. A name, or a move of the
// counter that changed nothing of its servers, is no change; a version the app does not hold
// is one.
func TestAppChangesFollowTheServers(t *testing.T) {
	c := newChangesApp(t)
	ctx := context.Background()
	since := func(v string) string { return "?since=" + url.QueryEscape(v) }
	v := c.fetch()
	if a := c.changes(since(v)); a.Changed || a.Version != v || a.Next != 30 {
		t.Fatalf("unchanged: %+v, holding %s", a, v)
	}
	for _, q := range []string{"", "?since=", "?since=garbage", "?since=" + strings.Repeat("9", 70) + ".0123456789abcdef"} {
		if a := c.changes(q); !a.Changed || a.Version != v || a.Next != 0 {
			t.Errorf("%q holds no version: %+v, want changed to %s", q, a, v)
		}
	}
	// While the counter stays the app's, nothing is made: the version is taken at its word.
	n, _, _ := serve.ParseConnVersion(v)
	taken := strconv.FormatInt(n, 10) + ".0000000000000000"
	if a := c.changes(since(taken)); a.Changed || a.Version != taken {
		t.Fatalf("the counter alone answers: %+v", a)
	}

	ins, err := c.st.Q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	patch := func(name string, body map[string]any) {
		t.Helper()
		for _, in := range ins {
			if in.Name == name {
				if resp, out := c.do(http.MethodPatch, c.api+"/inbounds/"+idOf(in.ID), body, c.csrf); resp.StatusCode != http.StatusOK {
					t.Fatalf("%s %v: %d %s", name, body, resp.StatusCode, out)
				}
				return
			}
		}
		t.Fatalf("no inbound %s", name)
	}
	for _, step := range []struct {
		what string
		do   func()
	}{
		{"a port", func() { patch("vless-xhttp", map[string]any{"port": "9443"}) }},
		{"a REALITY site", func() { patch("vless-vision", map[string]any{"dest": "www.example.org:443"}) }},
		{"the address", func() {
			if err := settings.Set(ctx, settings.New(c.st.Q), settings.KeyPublicHost, "203.0.113.11"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		step.do()
		a := c.changes(since(v))
		if !a.Changed || a.Next != 0 || a.Version == v {
			t.Fatalf("%s: %+v, holding %s", step.what, a, v)
		}
		if got := c.fetch(); got != a.Version {
			t.Fatalf("%s: told %s, the fetch carries %s", step.what, a.Version, got)
		}
		v = a.Version
		if a := c.changes(since(v)); a.Changed || a.Next != 30 {
			t.Fatalf("%s, once fetched: %+v", step.what, a)
		}
	}

	// A name, and a node with no inbounds, change nothing of the app's servers. Each moves the
	// counter (a save of an inbound writes its default address again): the app is told the new
	// version, which its next fetch carries too.
	for what, do := range map[string]func(){
		"a name": func() { patch("vless-xhttp", map[string]any{"display_name": "Fast"}) },
		"a node with no inbounds": func() {
			if _, err := c.st.DB.ExecContext(ctx, "INSERT INTO nodes(name,address,created_at,updated_at) VALUES('spare','198.51.100.77:40000',1,1)"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		do()
		a := c.changes(since(v))
		moved, still, _ := serve.ParseConnVersion(a.Version)
		was, held, _ := serve.ParseConnVersion(v)
		if a.Changed || a.Next != 30 || moved <= was || still != held {
			t.Fatalf("%s: %+v, holding %s", what, a, v)
		}
		if got := c.fetch(); got != a.Version {
			t.Fatalf("%s: told %s, the fetch carries %s", what, a.Version, got)
		}
		v = a.Version
	}
}

// What the client may connect to is its servers too: its tariff's, its group's, the protocols its
// card lists, a server group closed for it, its switch and its term. A change of any of them
// reaches the app at its next question, whoever wrote it, with the version its next fetch
// carries. A change of a tariff the client is not on moves the version of every client and
// changes nothing of this one's servers; one of another client, or of its own term that keeps
// running (a waiting term slides so), leaves its version as it is.
func TestAppChangesFollowTheAccess(t *testing.T) {
	c := newChangesApp(t)
	ctx := context.Background()
	q := c.st.Q
	clock := func() time.Time { return c.now }
	other, err := domain.NewUsers(c.st, domain.NewPool(c.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "b", TariffID: c.u.TariffID.Int64})
	if err != nil {
		t.Fatal(err)
	}
	ins, err := q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	id := map[string]int64{}
	for _, in := range ins {
		id[in.Name] = in.ID
	}
	xhttp, vision, hy2, tuic := id["vless-xhttp"], id["vless-vision"], id["hysteria2"], id["tuic"]
	tariffs, err := q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	standard, unlimited := tariffs[1].ID, tariffs[2].ID // the client is on the standard one
	// TUIC is in a server group, and a client group chose VLESS Vision, before the app fetches.
	pool, err := q.CreateTrafficPool(ctx, db.CreateTrafficPoolParams{Name: "video", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := q.SetInboundPool(ctx, db.SetInboundPoolParams{PoolID: sql.NullInt64{Int64: pool.ID, Valid: true}, ID: tuic}); err != nil {
		t.Fatal(err)
	}
	group, err := q.CreateGroup(ctx, db.CreateGroupParams{Name: "friends", Color: "gray", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.SetGroupServers(ctx, q, group.ID, domain.ServersInput{Inbounds: []int64{vision}}); err != nil {
		t.Fatal(err)
	}
	tariffServers := func(tariff int64, in domain.ServersInput) func() error {
		return func() error { return domain.SetTariffServers(ctx, q, tariff, in) }
	}
	groupServers := func(in domain.ServersInput) func() error {
		return func() error { return domain.SetGroupServers(ctx, q, group.ID, in) }
	}
	poolMode := func(mode string) func() error {
		return func() error {
			return q.SetUserPool(ctx, db.SetUserPoolParams{UserID: c.u.ID, PoolID: pool.ID, Mode: mode})
		}
	}
	exec := func(query string, args ...any) func() error {
		return func() error {
			_, err := c.st.DB.ExecContext(ctx, query, args...)
			return err
		}
	}

	renewed := c.now.Add(60 * 24 * time.Hour).Unix()
	// A subscription that cannot connect gets a notice in place of its servers: without it the
	// servers of one switched off are the same, and only the node turns the client away.
	if err := settings.Set(ctx, settings.New(q), settings.KeyInactiveServer, true); err != nil {
		t.Fatal(err)
	}

	v := c.fetch()
	for _, step := range []struct {
		what string
		do   func() error
		// changed: the app's servers changed; kept: its version stays too.
		changed, kept bool
	}{
		{"the tariff's servers", tariffServers(standard, domain.ServersInput{Inbounds: []int64{xhttp, tuic}}), true, false},
		{"a server group closed for the client", poolMode(domain.PoolClosed), true, false},
		{"the protocols of its card", exec("UPDATE users SET inbounds = $1 WHERE id = $2", fmt.Sprintf("[%d]", hy2), c.u.ID), true, false},
		{"no protocols of its card", exec("UPDATE users SET inbounds = NULL WHERE id = $1", c.u.ID), true, false},
		{"a group of its own", func() error { return q.SetUserGroup(ctx, db.SetUserGroupParams{UserID: c.u.ID, GroupID: group.ID}) }, true, false},
		{"its group's servers", groupServers(domain.ServersInput{Inbounds: []int64{hy2}}), true, false},
		{"out of its group", func() error { return q.ClearUserGroup(ctx, c.u.ID) }, true, false},
		{"its tariff's group", func() error {
			return q.SetTariffGroup(ctx, db.SetTariffGroupParams{TariffID: standard, GroupID: group.ID})
		}, true, false},
		{"the group leaves the servers to the tariff", groupServers(domain.ServersInput{All: true}), true, false},
		{"another tariff", exec("UPDATE users SET tariff_id = $1 WHERE id = $2", unlimited, c.u.ID), true, false},
		{"the server group open again", poolMode(domain.PoolMain), true, false},
		{"the servers of a tariff it left", tariffServers(standard, domain.ServersInput{All: true}), false, false},
		{"switched off", exec("UPDATE users SET status = 'disabled' WHERE id = $1", c.u.ID), true, false},
		{"switched on", exec("UPDATE users SET status = 'active' WHERE id = $1", c.u.ID), true, false},
		{"its term over", exec("UPDATE users SET expires_at = 1 WHERE id = $1", c.u.ID), true, false},
		{"renewed", exec("UPDATE users SET expires_at = $1 WHERE id = $2", renewed, c.u.ID), true, false},
		{"its term slid on", exec("UPDATE users SET expires_at = expires_at + 600 WHERE id = $1", c.u.ID), false, true},
		{"another client's protocols", exec("UPDATE users SET inbounds = $1 WHERE id = $2", fmt.Sprintf("[%d]", hy2), other.ID), false, true},
	} {
		if err := step.do(); err != nil {
			t.Fatalf("%s: %v", step.what, err)
		}
		a := c.changes("?since=" + url.QueryEscape(v))
		fetched := c.fetch()
		if a.Changed != step.changed || a.Version != fetched || (a.Next == 0) != a.Changed || (fetched == v) != step.kept {
			t.Errorf("%s: %+v, holding %s; the fetch carries %s", step.what, a, v, fetched)
		}
		v = fetched
	}
}

// A held request waits for the version of every client's connections: a change of its client
// alone is told by the next question at the latest, which the app asks at once after a hold.
func TestAppChangesHoldTellsTheClientNext(t *testing.T) {
	c := newChangesApp(t)
	if err := settings.Set(context.Background(), settings.New(c.st.Q), settings.KeyInactiveServer, true); err != nil {
		t.Fatal(err)
	}
	v := c.fetch()
	time.AfterFunc(300*time.Millisecond, func() {
		if _, err := c.st.DB.ExecContext(context.Background(), "UPDATE users SET status = 'disabled' WHERE id = $1", c.u.ID); err != nil {
			t.Error(err)
		}
	})
	a := c.changes("?wait=2&since=" + url.QueryEscape(v))
	if !a.Changed {
		if a.Next != 0 {
			t.Fatalf("held: %+v", a)
		}
		a = c.changes("?since=" + url.QueryEscape(a.Version))
	}
	if !a.Changed || a.Version != c.fetch() {
		t.Fatalf("the client switched off while held: %+v", a)
	}
}

// A client imported from another panel keeps its old link in the app: the endpoints the app puts
// after it answer as after the client's own link, past the old link's client type too. Asking
// records no fetch, and the version is the one the fetch by the old link carries.
func TestAppChangesThroughAnOldLink(t *testing.T) {
	c := newChangesApp(t)
	ctx := context.Background()
	if _, err := c.st.Q.AddLegacySubToken(ctx, db.AddLegacySubTokenParams{Token: "Abc123Def456Ghi7", UserID: c.u.ID, Source: "remnawave"}); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, settings.New(c.st.Q), settings.KeyLegacySubPath, "api/sub"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.p.Apply(ctx); err != nil {
		t.Fatal(err)
	}
	fetches := func() int {
		t.Helper()
		var n int
		if err := c.st.DB.QueryRowContext(ctx, "SELECT count(*) FROM sub_fetches WHERE user_id = $1", c.u.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, link := range []string{"/api/sub/Abc123Def456Ghi7", "/api/sub/Abc123Def456Ghi7/mihomo"} {
		hd := maps.Clone(c.hd)
		hd[apps.FeaturesHeader] = "groups, conn"
		resp, body := c.do(http.MethodGet, link, nil, hd)
		v := resp.Header.Get(serve.ConnHeader)
		if _, _, ok := serve.ParseConnVersion(v); resp.StatusCode != http.StatusOK || !ok {
			t.Fatalf("%s: %d %q\n%.200s", link, resp.StatusCode, v, body)
		}
		fetched := fetches()
		// The counter alone, then the profile made as the fetch by this link makes it.
		n, fingerprint, _ := serve.ParseConnVersion(v)
		for _, since := range []string{v, strconv.FormatInt(n-1, 10) + "." + fingerprint} {
			resp, body = c.do(http.MethodGet, link+"/app/changes?since="+url.QueryEscape(since), nil, c.hd)
			var a changesReply
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" || json.Unmarshal(body, &a) != nil || a.Changed || a.Version != v {
				t.Fatalf("%s/app/changes: %d %v %.200s, holding %s", link, resp.StatusCode, resp.Header, body, since)
			}
		}
		resp, body = c.do(http.MethodGet, link+"/app/state", nil, c.hd)
		var state struct {
			Name string `json:"name"`
		}
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &state) != nil || state.Name != c.u.Name {
			t.Fatalf("%s/app/state: %d %.200s", link, resp.StatusCode, body)
		}
		if n := fetches(); n != fetched {
			t.Errorf("%s: asking the app's endpoints recorded %d fetches", link, n-fetched)
		}
	}
}

// A request that reached the panel itself may be held for a change: the watcher ends it once the
// version moved, its end otherwise, and the server's shutdown or the app's hanging up at once.
// Through mikan-sub it is answered at once.
func TestAppChangesHold(t *testing.T) {
	c := newChangesApp(t)
	ctx := context.Background()
	v := c.fetch()
	query := "/" + c.u.SubToken + "/app/changes?wait=20&since=" + url.QueryEscape(v)
	direct := func(ctx context.Context) (*httptest.ResponseRecorder, time.Duration) {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, query, nil)
		for k, val := range c.hd {
			r.Header.Set(k, val)
		}
		w, start := httptest.NewRecorder(), time.Now()
		c.p.subs.ServeHTTP(w, r)
		return w, time.Since(start)
	}

	w, took := direct(subrelay.WithRelay(ctx))
	var relayed changesReply
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &relayed) != nil || relayed.Changed || relayed.Next != 30 || took > 3*time.Second {
		t.Fatalf("through mikan-sub: %d %s in %v", w.Code, w.Body, took)
	}
	gone, hangUp := context.WithCancel(ctx)
	time.AfterFunc(300*time.Millisecond, hangUp)
	if w, took := direct(gone); w.Body.Len() != 0 || took > 5*time.Second {
		t.Fatalf("the app hung up: %d %q after %v", w.Code, w.Body, took)
	}

	// Without the watcher a held request looks again at its end: it lasts its wait, and the app
	// asks again at once.
	start := time.Now()
	if a, took := c.changes("?wait=2&since="+url.QueryEscape(v)), time.Since(start); a.Changed || a.Version != v || a.Next != 0 || took < 2*time.Second || took > 6*time.Second {
		t.Fatalf("held to its end: %+v in %v", a, took)
	}

	type outcome struct {
		reply  changesReply
		status int
		took   time.Duration
		err    error
	}
	hold := func(wait int) <-chan outcome {
		req, err := http.NewRequest(http.MethodGet, c.ts.URL+"/"+subPath+"/"+c.u.SubToken+"/app/changes?wait="+strconv.Itoa(wait)+"&since="+url.QueryEscape(v), nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, val := range c.hd {
			req.Header.Set(k, val)
		}
		out := make(chan outcome, 1)
		go func() {
			start := time.Now()
			resp, err := c.client.Do(req)
			if err != nil {
				out <- outcome{err: err}
				return
			}
			defer resp.Body.Close()
			o := outcome{status: resp.StatusCode}
			o.err = json.NewDecoder(resp.Body).Decode(&o.reply)
			o.took = time.Since(start)
			out <- o
		}()
		return out
	}
	wait := func(ch <-chan outcome) outcome {
		t.Helper()
		select {
		case o := <-ch:
			if o.err != nil || o.status != http.StatusOK {
				t.Fatalf("held: %d %v", o.status, o.err)
			}
			return o
		case <-time.After(30 * time.Second):
			t.Fatal("the held request did not end")
		}
		return outcome{}
	}

	watch, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c.p.subs.RunAppWatch(watch)
	}()
	defer func() {
		stop()
		<-stopped
	}()
	held := hold(15)
	time.Sleep(500 * time.Millisecond) // held by now
	ins, err := c.st.Q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if resp, body := c.do(http.MethodPatch, c.api+"/inbounds/"+idOf(ins[0].ID), map[string]any{"port": "9443"}, c.csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("port: %d %s", resp.StatusCode, body)
	}
	o := wait(held)
	if !o.reply.Changed || o.reply.Next != 0 || o.took > 9*time.Second {
		t.Fatalf("a move while held: %+v in %v", o.reply, o.took)
	}
	if got := c.fetch(); got != o.reply.Version {
		t.Fatalf("told %s, the fetch carries %s", o.reply.Version, got)
	}

	// The server that shuts down does not wait out the holds.
	v = o.reply.Version
	held = hold(15)
	time.Sleep(time.Second) // held by now: a request that comes after the shutdown began is refused
	shut, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start = time.Now()
	if err := c.ts.Config.Shutdown(shut); err != nil || time.Since(start) > 5*time.Second {
		t.Fatalf("shutdown: %v after %v", err, time.Since(start))
	}
	if o := wait(held); o.reply.Changed || o.reply.Version != v || o.reply.Next != 0 {
		t.Fatalf("held at the shutdown: %+v", o.reply)
	}
}

// Only the app with a subscription's link and X-Mikan-App is answered; asking takes no place of
// a device, logs no request and records no fetch; past 30 questions a minute the app is told to
// wait.
func TestAppChangesGate(t *testing.T) {
	c := newChangesApp(t)
	ctx := context.Background()
	_, ordinary := c.do(http.MethodGet, "/"+subPath+"/nothing/here", nil, nil)
	own := c.hd
	for name, req := range map[string]struct {
		token string
		hd    map[string]string
	}{
		"no X-Mikan-App":   {c.u.SubToken, map[string]string{"User-Agent": own["User-Agent"]}},
		"another app":      {c.u.SubToken, map[string]string{"User-Agent": own["User-Agent"], apps.OwnHeader: "happ/1.0.0"}},
		"an unknown token": {strings.Repeat("x", 24), own},
	} {
		resp, body := c.do(http.MethodGet, "/"+subPath+"/"+req.token+"/app/changes", nil, req.hd)
		if resp.StatusCode != http.StatusNotFound || string(body) != string(ordinary) {
			t.Errorf("%s: %d %q, want the ordinary 404 %q", name, resp.StatusCode, body, ordinary)
		}
	}

	count := func(table string) int {
		t.Helper()
		var n int
		if err := c.st.DB.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE user_id = $1", c.u.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	tables := []string{"bound_devices", "sub_log", "sub_fetches"}
	for range 3 {
		if a := c.changes(""); !a.Changed {
			t.Fatalf("no version held: %+v", a)
		}
	}
	for _, table := range tables {
		if n := count(table); n != 0 {
			t.Errorf("GET changes wrote %d rows of %s", n, table)
		}
	}
	v := c.fetch()
	for _, table := range tables {
		if n := count(table); n == 0 {
			t.Errorf("a fetch writes %s: the check above sees nothing", table)
		}
	}

	for range 30 - 3 {
		c.changes("?since=" + url.QueryEscape(v))
	}
	resp, body := c.do(http.MethodGet, "/"+subPath+"/"+c.u.SubToken+"/app/changes", nil, own)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" || !strings.Contains(string(body), `"too_many_requests"`) {
		t.Fatalf("the 31st in a minute: %d %v %s", resp.StatusCode, resp.Header, body)
	}
}
