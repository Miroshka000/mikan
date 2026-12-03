package subsrc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	submodel "mikan/internal/sub/model"
)

// reachUA is the mikan app as it fetches its subscription.
const reachUA = "mikan/1.4.0 clash.meta/1.19.32"

// reachNetwork is where the reporting device is, as the app tells it.
var reachNetwork = devreport.RawNetwork{MCC: "250", MNC: "01", ASN: 8359, Operator: "MTS RUS", Country: "RU", Region: "RU-MOW"}

// reachFakeBook is a devreport.Book that remembers what it was asked and answers as set.
type reachFakeBook struct {
	on      bool
	onErr   error
	check   devreport.Ticket
	record  devreport.Ticket
	recErr  error
	checks  []reachCheck
	reports []devreport.Report
}

// reachCheck is one question to the book's Check.
type reachCheck struct {
	user int64
	hwid string
	n    devreport.Network
}

func (b *reachFakeBook) On(context.Context) (bool, error) { return b.on, b.onErr }

func (b *reachFakeBook) Check(user int64, hwid string, n devreport.Network) devreport.Ticket {
	b.checks = append(b.checks, reachCheck{user: user, hwid: hwid, n: n})
	return b.check
}

func (b *reachFakeBook) Record(_ context.Context, r devreport.Report) (devreport.Ticket, error) {
	b.reports = append(b.reports, r)
	return b.record, b.recErr
}

type reachChanges struct{}

func (reachChanges) PoliciesChanged() {}
func (reachChanges) SlotsChanged()    {}

// reachEnv is the seeded panel: node 1 with VLESS XHTTP (443/tcp), Hysteria2 (the range
// 20000-20999/udp), TUIC (8443/udp) and VLESS Vision (8443/tcp), device binding on, and one
// user on the Standard plan, whose reports go to book.
type reachEnv struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	h     *Handler
	cfg   func(context.Context) (Config, error)
	book  *reachFakeBook
	now   time.Time
	clock func() time.Time
	user  db.User
}

func reachSetup(t *testing.T) *reachEnv {
	t.Helper()
	e := &reachEnv{t: t, ctx: context.Background(), st: openStore(t), now: time.Unix(1_800_000_000, 0),
		book: &reachFakeBook{on: true, check: devreport.Ticket{Counted: true, Next: devreport.Every}, record: devreport.Ticket{Counted: true, Next: 912 * time.Second}}}
	e.clock = func() time.Time { return e.now }
	if err := domain.Seed(e.ctx, e.st, e.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(e.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyDomain: "vpn.example.com", settings.KeyPanelPort: 21355} {
		if err := settings.Set(e.ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	hy := e.inbound("hysteria2")
	if _, err := e.st.Q.UpdateInbound(e.ctx, db.UpdateInboundParams{Port: "20000-20999", Enabled: 1, Config: hy.Config, UpdatedAt: hy.UpdatedAt, ID: hy.ID}); err != nil {
		t.Fatal(err)
	}
	e.cfg = func(ctx context.Context) (Config, error) {
		return LoadConfig(ctx, ConfigDeps{Settings: set, Q: e.st.Q, Pages: subpage.NewService(e.st.Q), Now: e.clock, SubBase: func(context.Context) string { return "" }})
	}
	e.h = NewHandler(e.st, e.cfg, nil, e.clock, domain.NewDevices(e.st, domain.NewPool(e.st, e.clock), reachChanges{}, e.clock), false)
	e.h.SetReports(e.book)
	e.user = e.newUser("a")
	return e
}

func (e *reachEnv) newUser(name string) db.User {
	e.t.Helper()
	tariffs, err := e.st.Q.ListTariffs(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	u, err := domain.NewUsers(e.st, domain.NewPool(e.st, e.clock), reachChanges{}, e.clock).Create(e.ctx, domain.CreateInput{Name: name, TariffID: tariffs[1].ID})
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

func (e *reachEnv) inbound(name string) db.Inbound {
	e.t.Helper()
	all, err := e.st.Q.ListInbounds(e.ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, in := range all {
		if in.Name == name {
			return in
		}
	}
	e.t.Fatalf("no inbound %s", name)
	return db.Inbound{}
}

// served are the panel's servers of u's profile as the mikan app gets it.
func (e *reachEnv) served(u db.User) []submodel.Proxy {
	e.t.Helper()
	p, err := e.h.PreviewUser(e.ctx, u, PreviewInput{Headers: http.Header{"User-Agent": {reachUA}}})
	if err != nil {
		e.t.Fatal(err)
	}
	var out []submodel.Proxy
	for _, px := range p.Served {
		if px.Inbound != 0 {
			out = append(out, px)
		}
	}
	if len(out) == 0 {
		e.t.Fatalf("no servers: %s %s", p.Outcome, p.Stub)
	}
	return out
}

// proxyOf is the server of served that reaches the inbound called name.
func (e *reachEnv) proxyOf(served []submodel.Proxy, name string) submodel.Proxy {
	e.t.Helper()
	id := e.inbound(name).ID
	for _, p := range served {
		if p.Inbound == id {
			return p
		}
	}
	e.t.Fatalf("no server of %s in %+v", name, served)
	return submodel.Proxy{}
}

// post sends a report to token's path with the mikan app's headers; kv sets more headers,
// or takes one away with "". Every answer must keep caches off.
func (e *reachEnv) post(token, body string, kv ...string) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/"+token+"/app/reach", strings.NewReader(body))
	r.Header.Set("X-Mikan-App", "mikan/1.4.0")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", reachUA)
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] == "" {
			r.Header.Del(kv[i])
		} else {
			r.Header.Set(kv[i], kv[i+1])
		}
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		e.t.Errorf("Cache-Control %q on %d %s", cc, w.Code, w.Body)
	}
	return w
}

// reachOf is what an app reports of p, dialed as the profile gives it.
func reachOf(p submodel.Proxy, result string, ms float64) map[string]any {
	m := map[string]any{"proxy": p.Name, "server": p.Server, "port": p.Port, "result": result, "ms": ms}
	if p.TLS != nil && p.TLS.SNI != "" {
		m["sni"] = p.TLS.SNI
	}
	return m
}

// reachProfileAt is when the reporting apps got their profiles: as the panel was set up.
const reachProfileAt = 1_800_000_000

// reachBody is a report's body with results, from reachNetwork, of a profile the app got at
// reachProfileAt, and a field the panel does not know.
func reachBody(t *testing.T, results ...map[string]any) string {
	t.Helper()
	return reachBodyAt(t, reachProfileAt, results...)
}

// reachBodyAt is reachBody of a profile the app got at profileAt.
func reachBodyAt(t *testing.T, profileAt any, results ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"network": reachNetwork, "profile_at": profileAt, "results": results, "app_build": 42})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// reachAnswerOf reads a report's answer, which must be a 200 with JSON.
func reachAnswerOf(t *testing.T, w *httptest.ResponseRecorder) reachAnswer {
	t.Helper()
	var a reachAnswer
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &a) != nil {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	return a
}

// reachFailed checks a refusal: the status and the code of its JSON body.
func reachFailed(t *testing.T, what string, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var got struct{ Code string }
	if w.Code != status || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Code != code {
		t.Errorf("%s: %d %s, want %d %s", what, w.Code, w.Body, status, code)
	}
}

// Whatever is not a mikan app's report while the switch is on gets the very 404 of a path
// the panel does not know, and the book hears of none of it.
func TestReachReportNotFound(t *testing.T) {
	e := reachSetup(t)
	token := e.user.SubToken
	body := reachBody(t, reachOf(e.served(e.user)[0], "ok", 10))
	unknown := httptest.NewRecorder()
	e.h.ServeHTTP(unknown, httptest.NewRequest(http.MethodPost, "/"+token+"/app/other", strings.NewReader(body)))
	bare := httptest.NewRecorder()
	server.NotFound(bare)
	if unknown.Code != http.StatusNotFound || unknown.Body.String() != bare.Body.String() || !reflect.DeepEqual(unknown.Header(), bare.Header()) {
		t.Fatalf("an unknown path: %d %v %s", unknown.Code, unknown.Header(), unknown.Body)
	}
	notFound := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusNotFound || w.Body.String() != bare.Body.String() || !reflect.DeepEqual(w.Header(), bare.Header()) {
			t.Errorf("%s: %d %v %s", what, w.Code, w.Header(), w.Body)
		}
	}

	get := httptest.NewRecorder()
	e.h.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/"+token+"/app/reach", nil))
	notFound("GET", get)
	for _, app := range []string{"", "mikan", "mikan/", "/1.4.0", "mikan/1.4.0 beta", "mikan/-1", "1mikan/1.4.0", "mikan/" + strings.Repeat("1", 33)} {
		notFound("X-Mikan-App "+app, e.post(token, body, "X-Mikan-App", app))
	}
	notFound("a 23-character token", e.post(token[:23], body))
	notFound("a token of nobody's", e.post(strings.Repeat("z", 24), body))
	e.book.on = false
	notFound("the switch off", e.post(token, body))
	e.book.on = true

	bookless := NewHandler(e.st, e.cfg, nil, e.clock, nil, false)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/"+token+"/app/reach", strings.NewReader(body))
	r.Header.Set("X-Mikan-App", "mikan/1.4.0")
	r.Header.Set("Content-Type", "application/json")
	bookless.ServeHTTP(w, r)
	notFound("no book", w)
	if len(e.book.checks)+len(e.book.reports) != 0 {
		t.Errorf("the book was asked: %+v %+v", e.book.checks, e.book.reports)
	}

	// The apps' own headers pass, a version with a pre-release and a build too.
	for _, app := range []string{"mikan/1.4.2", "kabosu/0.9.0-rc.1+b7"} {
		if w := e.post(token, body, "X-Mikan-App", app); w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", app, w.Code, w.Body)
		}
	}
}

// A switch the panel cannot read, or a report the book fails to record, is the panel's own
// failure, not an unknown path; each fault is logged once an hour, not at every report. A
// request without the app's header is the plain 404 before the panel reads anything for it.
func TestReachReportFailures(t *testing.T) {
	e := reachSetup(t)
	var log bytes.Buffer
	e.h.SetLogger(slog.New(slog.NewTextHandler(&log, nil)))
	body := reachBody(t, reachOf(e.served(e.user)[0], "ok", 10))
	e.book.onErr = errors.New("the database is gone")
	for range 2 {
		reachFailed(t, "switch unread", e.post(e.user.SubToken, body), http.StatusInternalServerError, "internal")
	}
	if w := e.post(e.user.SubToken, body, "X-Mikan-App", ""); w.Code != http.StatusNotFound {
		t.Errorf("no app's header: %d %s", w.Code, w.Body)
	}
	e.book.onErr = nil
	e.book.recErr = errors.New("the database is gone")
	for range 2 {
		reachFailed(t, "record", e.post(e.user.SubToken, body), http.StatusInternalServerError, "internal")
	}
	if len(e.book.checks) != 2 || len(e.book.reports) != 2 {
		t.Errorf("checks %+v, reports %+v", e.book.checks, e.book.reports)
	}
	logged := log.String()
	if strings.Count(logged, "switch was not read") != 1 || strings.Count(logged, "not recorded") != 1 || strings.Contains(logged, e.user.SubToken) {
		t.Errorf("log:\n%s", logged)
	}
	e.now = e.now.Add(time.Hour)
	reachFailed(t, "record an hour later", e.post(e.user.SubToken, body), http.StatusInternalServerError, "internal")
	if n := strings.Count(log.String(), "not recorded"); n != 2 {
		t.Errorf("an hour later, %d lines:\n%s", n, log.String())
	}
}

// A body that is no report is refused before the book hears of it: 400, or 413 past 64 KiB.
func TestReachReportBadBodies(t *testing.T) {
	e := reachSetup(t)
	token := e.user.SubToken
	one := `{"proxy":"x","server":"vpn.example.com","port":443,"result":"ok"}`
	at := `"profile_at":1800000000,`
	many := func(n int) string {
		return `{` + at + `"results":[` + strings.TrimSuffix(strings.Repeat(one+",", n), ",") + `]}`
	}
	for _, c := range []struct{ what, body, typ string }{
		{"text", many(1), "text/plain"},
		{"no type", many(1), ""},
		{"broken JSON", `{` + at + `"results":[` + one, "application/json"},
		{"two values", many(1) + many(1), "application/json"},
		{"no results", `{` + at + `"network":{"mcc":"250"}}`, "application/json"},
		{"null", `null`, "application/json"},
		{"empty results", `{` + at + `"results":[]}`, "application/json"},
		{"257 results", many(devreport.MaxResults + 1), "application/json"},
		{"a port as text", `{` + at + `"results":[{"proxy":"x","server":"s","port":"443","result":"ok"}]}`, "application/json"},
		{"an MCC as a number", `{` + at + `"network":{"mcc":250},"results":[` + one + `]}`, "application/json; charset=utf-8"},
		{"no time of the profile", `{"results":[` + one + `]}`, "application/json"},
		{"the time of the profile as text", `{"profile_at":"1800000000","results":[` + one + `]}`, "application/json"},
		{"the time of the profile in milliseconds", `{"profile_at":1800000000000,"results":[` + one + `]}`, "application/json"},
		{"a profile of later than the panel's clock", `{"profile_at":1800000601,"results":[` + one + `]}`, "application/json"},
	} {
		reachFailed(t, c.what, e.post(token, c.body, "Content-Type", c.typ), http.StatusBadRequest, "bad_request")
	}
	huge := `{` + at + `"results":[{"proxy":"` + strings.Repeat("a", reachMaxBody) + `","server":"s","port":1,"result":"ok"}]}`
	reachFailed(t, "over 64 KiB", e.post(token, huge), http.StatusRequestEntityTooLarge, "too_large")
	if len(e.book.checks) != 0 {
		t.Fatalf("the book was asked of a bad body: %+v", e.book.checks)
	}
	// 256 results are a report; the server x is no server of the profile.
	if a := reachAnswerOf(t, e.post(token, many(devreport.MaxResults), "Content-Type", "application/json; charset=utf-8")); a.Ignored != devreport.MaxResults || a.Accepted != 0 {
		t.Errorf("256 results: %+v", a)
	}
	// A fraction of a second, and an app's clock a little ahead of the panel's, are a time.
	for _, at := range []string{"1799999999.75", "1800000600"} {
		if a := reachAnswerOf(t, e.post(token, `{"profile_at":`+at+`,"results":[`+one+`]}`)); a.Ignored != 1 {
			t.Errorf("profile_at %s: %+v", at, a)
		}
	}
}

// A subscription sends 30 reports in 10 minutes, its devices together; the 31st waits the
// rest of the block, and another subscription is not held back meanwhile.
func TestReachReportRateLimit(t *testing.T) {
	e := reachSetup(t)
	e.book.check = devreport.Ticket{Next: devreport.Every}
	body := reachBody(t, map[string]any{"proxy": "x", "server": "s", "port": 1, "result": "ok"})
	for i := range reachLimit {
		if w := e.post(e.user.SubToken, body); w.Code != http.StatusOK {
			t.Fatalf("report %d: %d %s", i+1, w.Code, w.Body)
		}
		e.now = e.now.Add(time.Second)
	}
	w := e.post(e.user.SubToken, body, "X-Hwid", "laptop-0123456789")
	reachFailed(t, "the 31st report", w, http.StatusTooManyRequests, "too_many_requests")
	if got := w.Header().Get("Retry-After"); got != "599" {
		t.Errorf("Retry-After %q", got)
	}
	if w := e.post(e.newUser("b").SubToken, body); w.Code != http.StatusOK {
		t.Errorf("another subscription: %d %s", w.Code, w.Body)
	}
	if len(e.book.checks) != reachLimit+1 {
		t.Errorf("the book was asked %d times", len(e.book.checks))
	}
	e.now = e.now.Add(reachWindow)
	if w := e.post(e.user.SubToken, body); w.Code != http.StatusOK {
		t.Errorf("after the block: %d %s", w.Code, w.Body)
	}
}

// A report the book would not count costs no profile and is not recorded; the app is told
// when to come back, in whole seconds.
func TestReachReportNotCounted(t *testing.T) {
	e := reachSetup(t)
	e.book.check = devreport.Ticket{Next: devreport.Every + 1500*time.Millisecond}
	p := e.served(e.user)[0]
	a := reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, reachOf(p, "ok", 50)), "X-Hwid", "phone-0123456789"))
	if a != (reachAnswer{Next: 902}) {
		t.Errorf("answer %+v", a)
	}
	want := reachCheck{user: e.user.ID, hwid: "phone-0123456789", n: devreport.NormalizeNetwork(reachNetwork)}
	if len(e.book.checks) != 1 || e.book.checks[0] != want || len(e.book.reports) != 0 {
		t.Errorf("checks %+v, reports %+v", e.book.checks, e.book.reports)
	}
}

// Every server of the profile maps to its inbound, node and transport, in the report's
// order, with the outcome the app named and the latency of a check that got through. The
// profile is worked out as for a fetch, and no device takes a place for it.
func TestReachReportMapsEveryServer(t *testing.T) {
	e := reachSetup(t)
	served := e.served(e.user)
	byName := map[string]db.Inbound{}
	all, err := e.st.Q.ListInbounds(e.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range all {
		byName[domain.ProxyName(in)] = in
	}
	transport := map[string]string{"vless": "tcp", "hysteria2": "udp", "tuic": "udp"}
	var results []map[string]any
	var want []devreport.Result
	for i, p := range served {
		in := byName[p.Name]
		if p.Inbound != in.ID || p.Node != in.NodeID || transport[p.Type] == "" {
			t.Fatalf("%s: %+v, inbound %+v", p.Name, p, in)
		}
		results = append(results, reachOf(p, "ok", float64(100+i)))
		want = append(want, devreport.Result{Inbound: in.ID, Node: in.NodeID, Transport: transport[p.Type], Outcome: devreport.OK, Ms: 100 + i})
	}
	if len(served) != 4 {
		t.Fatalf("%d servers: %+v", len(served), served)
	}
	a := reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, results...), "X-Hwid", "phone-0123456789"))
	if a != (reachAnswer{Accepted: len(served), Counted: true, Next: 912}) {
		t.Errorf("answer %+v", a)
	}
	if len(e.book.reports) != 1 {
		t.Fatalf("reports %+v", e.book.reports)
	}
	r := e.book.reports[0]
	if r.User != e.user.ID || r.HWID != "phone-0123456789" || r.Network != devreport.NormalizeNetwork(reachNetwork) || !reflect.DeepEqual(r.Results, want) {
		t.Errorf("report %+v\nwant results %+v", r, want)
	}
	if devs, err := e.st.Q.ListBoundDevices(e.ctx, e.user.ID); err != nil || len(devs) != 0 {
		t.Errorf("the report bound a device: %+v %v", devs, err)
	}

	// The outcomes: an unknown word is another failure; a latency counts only for a check that
	// got through and only from 1 ms to a minute, a timer's fraction rounded.
	for _, c := range []struct {
		result string
		ms     float64
		want   devreport.Outcome
		wantMs int
	}{
		{"ok", 0, devreport.OK, 0}, {"ok", 60_000, devreport.OK, 60_000}, {"ok", 60_001, devreport.OK, 0}, {"ok", -3, devreport.OK, 0},
		{"ok", 143.7, devreport.OK, 144}, {"ok", 0.4, devreport.OK, 0}, {"ok", 0.5, devreport.OK, 1}, {"ok", 60_000.4, devreport.OK, 60_000}, {"ok", 60_000.5, devreport.OK, 0},
		{"timeout", 50, devreport.Timeout, 0}, {"reset", 0, devreport.Reset, 0}, {"refused", 0, devreport.Refused, 0},
		{"tls", 0, devreport.TLS, 0}, {"dns", 0, devreport.DNS, 0}, {"other", 0, devreport.Other, 0}, {"quic_blocked", 7, devreport.Other, 0},
	} {
		e.book.reports = nil
		reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, reachOf(served[0], c.result, c.ms))))
		if len(e.book.reports) != 1 || len(e.book.reports[0].Results) != 1 {
			t.Fatalf("%s: %+v", c.result, e.book.reports)
		}
		if got := e.book.reports[0].Results[0]; got.Outcome != c.want || got.Ms != c.wantMs {
			t.Errorf("%s %v ms: %+v", c.result, c.ms, got)
		}
	}

	// A device id that is not one (Remnawave's rule) reaches the book as the shared device's.
	for _, hwid := range []string{"short", "phone 0123456789!"} {
		e.book.checks, e.book.reports = nil, nil
		reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, reachOf(served[0], "ok", 10)), "X-Hwid", hwid))
		if len(e.book.checks) != 1 || e.book.checks[0].hwid != "" || len(e.book.reports) != 1 || e.book.reports[0].HWID != "" {
			t.Errorf("X-Hwid %q: checks %+v, reports %+v", hwid, e.book.checks, e.book.reports)
		}
	}
}

// Two protocols behind the shared 443 are one address and one port with their own names:
// each report maps to its own inbound by the server's name.
func TestReachReportSharedPort(t *testing.T) {
	e := reachSetup(t)
	if err := e.st.Q.SetNodeSNIRouter(e.ctx, db.SetNodeSNIRouterParams{SniRouter: 1, UpdatedAt: 1, ID: 1}); err != nil {
		t.Fatal(err)
	}
	shared := func(name, site, port string) db.Inbound {
		t.Helper()
		config, err := presets.NewConfig("vless_reality_vision", site+":443")
		if err != nil {
			t.Fatal(err)
		}
		tpl, err := proto.Parse(config)
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.SetSNI443(tpl, true); err != nil {
			t.Fatal(err)
		}
		in, err := e.st.Q.CreateInbound(e.ctx, db.CreateInboundParams{NodeID: 1, Name: name, Preset: "vless_reality_vision", Port: port, Config: proto.Marshal(tpl), CreatedAt: 1, UpdatedAt: 1})
		if err != nil {
			t.Fatal(err)
		}
		if in, err = e.st.Q.UpdateInbound(e.ctx, db.UpdateInboundParams{Port: in.Port, Enabled: 1, Config: in.Config, DisplayName: name, UpdatedAt: 1, ID: in.ID}); err != nil {
			t.Fatal(err)
		}
		return in
	}
	a, b := shared("Reality A", "a.example.com", "9001"), shared("Reality B", "b.example.com", "9002")
	served := e.served(e.user)
	pa, pb := e.proxyOf(served, a.Name), e.proxyOf(served, b.Name)
	if pa.Name == pb.Name || pa.Server != pb.Server || pa.Port != 443 || pb.Port != 443 || pa.TLS == nil || pb.TLS == nil || pa.TLS.SNI == pb.TLS.SNI {
		t.Fatalf("not one address and port: %+v %+v", pa, pb)
	}
	reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, reachOf(pb, "tls", 0), reachOf(pa, "ok", 80))))
	if len(e.book.reports) != 1 {
		t.Fatalf("reports %+v", e.book.reports)
	}
	got := e.book.reports[0].Results
	if len(got) != 2 || got[0].Inbound != b.ID || got[0].Outcome != devreport.TLS || got[1].Inbound != a.ID || got[1].Outcome != devreport.OK || got[1].Ms != 80 {
		t.Errorf("results %+v; a %d, b %d", got, a.ID, b.ID)
	}
	// A's name with B's site is no server the profile gives now.
	wrong := reachOf(pa, "ok", 80)
	wrong["sni"] = pb.TLS.SNI
	if ans := reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, wrong))); ans.Stale != 1 || ans.Accepted != 0 {
		t.Errorf("A at B's site: %+v", ans)
	}
}

// A server the app dials another way than the profile gives it is stale: another address,
// a port outside its own or its Hysteria2 range, another TLS name, or an inbound changed
// after the app got its profile. Names compare without case, and a port of the range is the
// server as it is.
func TestReachReportStale(t *testing.T) {
	e := reachSetup(t)
	served := e.served(e.user)
	xhttp, vision, hy, tuic := e.proxyOf(served, "vless-xhttp"), e.proxyOf(served, "vless-vision"), e.proxyOf(served, "hysteria2"), e.proxyOf(served, "tuic")
	if hy.Ports != "20000-20999" || xhttp.TLS == nil || xhttp.TLS.SNI == "" {
		t.Fatalf("hysteria2 %+v, xhttp %+v", hy, xhttp)
	}
	with := func(p submodel.Proxy, k string, v any) map[string]any {
		m := reachOf(p, "timeout", 0)
		m[k] = v
		return m
	}
	a := reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, with(xhttp, "sni", "www.example.org"), with(vision, "port", 443),
		with(hy, "port", 21000), with(tuic, "server", "other.example.com"))))
	if a != (reachAnswer{Stale: 4, Next: 900}) || len(e.book.reports) != 0 {
		t.Errorf("stale: %+v, reports %+v", a, e.book.reports)
	}
	upper := with(xhttp, "server", strings.ToUpper(xhttp.Server))
	upper["sni"] = strings.ToUpper(xhttp.TLS.SNI)
	a = reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, upper, with(vision, "port", vision.Port), with(hy, "port", 20500), with(tuic, "port", tuic.Port))))
	if a != (reachAnswer{Accepted: 4, Counted: true, Next: 912}) || len(e.book.reports) != 1 || len(e.book.reports[0].Results) != 4 {
		t.Errorf("as given: %+v, reports %+v", a, e.book.reports)
	}

	// The admin changed Vision a minute after the app got its profile (new keys, say): the
	// address, port and name are the same, and the app checks it with the old keys.
	in := e.inbound("vless-vision")
	if _, err := e.st.Q.UpdateInbound(e.ctx, db.UpdateInboundParams{Port: in.Port, Enabled: in.Enabled, Config: in.Config, DisplayName: in.DisplayName,
		UpdatedAt: reachProfileAt + 60, ID: in.ID}); err != nil {
		t.Fatal(err)
	}
	e.book.reports = nil
	a = reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, reachOf(xhttp, "ok", 10), reachOf(vision, "tls", 0))))
	if a != (reachAnswer{Accepted: 1, Stale: 1, Counted: true, Next: 912}) || len(e.book.reports) != 1 || len(e.book.reports[0].Results) != 1 {
		t.Errorf("an inbound changed after the profile: %+v, reports %+v", a, e.book.reports)
	}
	// The profile the app gets after the change is the panel's.
	a = reachAnswerOf(t, e.post(e.user.SubToken, reachBodyAt(t, reachProfileAt+60, reachOf(xhttp, "ok", 10), reachOf(vision, "tls", 0))))
	if a != (reachAnswer{Accepted: 2, Counted: true, Next: 912}) {
		t.Errorf("a profile of the change: %+v", a)
	}
}

// What the panel cannot use is ignored and named in the count: a server it does not give, a
// name told twice, an entry without its server's name, address, port or outcome, a name
// past 256 bytes, an entry without the TLS name the profile gives its server. Each entry
// here would be taken but for that.
func TestReachReportIgnored(t *testing.T) {
	e := reachSetup(t)
	served := e.served(e.user)
	without := func(p submodel.Proxy, k string) map[string]any {
		m := reachOf(p, "ok", 10)
		delete(m, k)
		return m
	}
	long := reachOf(served[0], "ok", 10)
	long["proxy"] = strings.Repeat("x", reachMaxName+1)
	nobody := reachOf(served[0], "ok", 10)
	nobody["proxy"] = "🇳🇱 Nobody"
	a := reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, reachOf(served[0], "ok", 10), nobody, reachOf(served[0], "timeout", 0),
		without(served[1], "proxy"), without(served[1], "server"), without(served[2], "port"), without(served[3], "result"), long)))
	if a != (reachAnswer{Accepted: 1, Ignored: 7, Counted: true, Next: 912}) {
		t.Errorf("answer %+v", a)
	}
	if len(e.book.reports) != 1 || len(e.book.reports[0].Results) != 1 || e.book.reports[0].Results[0].Outcome != devreport.OK {
		t.Errorf("reports %+v", e.book.reports)
	}

	// A server the profile gives a TLS name is checked with one: without it, the check may be
	// of the name an older profile gave.
	xhttp := e.proxyOf(served, "vless-xhttp")
	if xhttp.TLS == nil || xhttp.TLS.SNI == "" {
		t.Fatalf("xhttp %+v", xhttp)
	}
	e.book.reports = nil
	if a := reachAnswerOf(t, e.post(e.user.SubToken, reachBody(t, without(xhttp, "sni")))); a != (reachAnswer{Ignored: 1, Next: 900}) || len(e.book.reports) != 0 {
		t.Errorf("no sni: %+v, reports %+v", a, e.book.reports)
	}
}

// An app the subscription turns away, and a subscription that cannot connect, have no
// servers of the panel: their reports are ignored whole and never recorded.
func TestReachReportNoServers(t *testing.T) {
	e := reachSetup(t)
	served := e.served(e.user)
	var results []map[string]any
	for _, p := range served {
		results = append(results, reachOf(p, "timeout", 0))
	}
	body := reachBody(t, results...)
	none := reachAnswer{Ignored: len(served), Next: 900}
	if err := SaveRules(e.ctx, e.st.Q, []apps.Rule{testRule("mikan", apps.Action{Respond: apps.Respond403})}); err != nil {
		t.Fatal(err)
	}
	if a := reachAnswerOf(t, e.post(e.user.SubToken, body)); a != none {
		t.Errorf("a rule turns the app away: %+v", a)
	}
	if err := SaveRules(e.ctx, e.st.Q, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, sql string }{
		{"disabled", `UPDATE users SET status = 'disabled' WHERE id = $1`},
		{"expired", `UPDATE users SET status = 'active', expires_at = 1 WHERE id = $1`},
	} {
		if _, err := e.st.DB.ExecContext(e.ctx, c.sql, e.user.ID); err != nil {
			t.Fatal(err)
		}
		if a := reachAnswerOf(t, e.post(e.user.SubToken, body)); a != none {
			t.Errorf("%s: %+v", c.what, a)
		}
	}
	if len(e.book.reports) != 0 || len(e.book.checks) != 3 {
		t.Errorf("checks %+v, reports %+v", e.book.checks, e.book.reports)
	}
}
