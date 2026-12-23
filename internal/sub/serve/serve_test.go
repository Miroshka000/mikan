package serve

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
	"mikan/internal/sub/xray"
)

const testToken = "0123456789abcdefghijklmn"

// fakeSub is a subscription with the servers of the golden files' default user, that
// remembers what it was asked and what the log was told. The errors, when set, are what
// its methods fail with.
type fakeSub struct {
	cfg         Config
	user        User
	userErr     error
	keysErr     error
	keys        []Device
	inboundsErr error
	inbounds    []model.Inbound // in place of the default user's when set
	pool        int64           // the group of the first inbound; 0: the main traffic
	hosts       []model.Host    // the first inbound's
	bound       int64
	boundErr    error
	boundCalls  int
	groups      AppGroups
	groupsErr   error
	groupsCalls int
	fetched     int
	fetchedErrs []error // the error of the context of each call of Fetched
	log         []LogEntry
}

func (f *fakeSub) Config() Config                     { return f.cfg }
func (f *fakeSub) User(context.Context) (User, error) { return f.user, f.userErr }
func (f *fakeSub) Bound(context.Context) (int64, error) {
	f.boundCalls++
	return f.bound, f.boundErr
}
func (f *fakeSub) Bot(context.Context) string { return "" }
func (f *fakeSub) Keys(_ context.Context, dev Device) (proto.Slot, error) {
	f.keys = append(f.keys, dev)
	return subtest.Keys, f.keysErr
}
func (f *fakeSub) Inbounds(context.Context) ([]model.Inbound, error) {
	if f.inboundsErr != nil {
		return nil, f.inboundsErr
	}
	ins := f.inbounds
	if ins == nil {
		ins = subtest.Defaults("").Build.Inbounds
	}
	ins[0].Pool, ins[0].Hosts = f.pool, f.hosts
	return ins, nil
}
func (f *fakeSub) Fetched(ctx context.Context, _ string) {
	f.fetched++
	f.fetchedErrs = append(f.fetchedErrs, ctx.Err())
}
func (f *fakeSub) Groups(context.Context) (AppGroups, error) {
	f.groupsCalls++
	return f.groups, f.groupsErr
}
func (f *fakeSub) Record(_ context.Context, e LogEntry) { f.log = append(f.log, e) }

type fakeSource struct{ sub *fakeSub }

func (s fakeSource) Subscription(_ context.Context, token string) (Subscription, error) {
	if token != testToken {
		return nil, ErrNotFound
	}
	return s.sub, nil
}

// newSub is a subscription served by policy.
func newSub(t *testing.T, p apps.Policy) *fakeSub {
	t.Helper()
	r, err := apps.NewResponder(p)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeSub{
		cfg:  Config{Brand: "Mikan", Nodes: subtest.Defaults("").Build.Nodes, Responses: r, Lang: "en"},
		user: User{Token: testToken, Name: "u", State: StateActive},
	}
}

// testNow is the time of the handlers of handlerOf.
var testNow = time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)

func handlerOf(sub *fakeSub) *Handler {
	return New(fakeSource{sub}, func() time.Time { return testNow }, func(*http.Request) string { return "192.0.2.7" })
}

// fetch is a GET of the subscription by an app with the User-Agent ua.
func fetch(t *testing.T, sub *fakeSub, ua string, kv ...string) *httptest.ResponseRecorder {
	t.Helper()
	return fetchAs(t, sub, http.MethodGet, "/"+testToken, ua, kv...)
}

func fetchAs(t *testing.T, sub *fakeSub, method, target, ua string, kv ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, target, nil)
	if ua != "" {
		r.Header.Set("User-Agent", ua)
	}
	for i := 0; i+1 < len(kv); i += 2 {
		r.Header.Set(kv[i], kv[i+1])
	}
	w := httptest.NewRecorder()
	handlerOf(sub).Serve(w, r, testToken)
	return w
}

func rule(name, ua string, do apps.Action) apps.Rule {
	return apps.Rule{Name: name, Enabled: true, Do: do,
		When: apps.Group{Op: apps.And, Conds: []apps.Cond{{Header: "User-Agent", Op: apps.OpContains, Value: ua}}}}
}

// stubName is the name of the placeholder entry of a stub in the format of a link list.
// stubName is the names of a stub's links, a line each.
func stubName(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(w.Body.String())
	if err != nil {
		t.Fatalf("not links: %q", w.Body.String())
	}
	var names []string
	for link := range strings.SplitSeq(string(raw), "\n") {
		_, frag, _ := strings.Cut(link, "#")
		name, err := url.PathUnescape(strings.TrimSpace(frag))
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	return strings.Join(names, "\n")
}

func oneEntry(t *testing.T, sub *fakeSub) LogEntry {
	t.Helper()
	if len(sub.log) != 1 {
		t.Fatalf("the log has %d entries, want 1: %+v", len(sub.log), sub.log)
	}
	return sub.log[0]
}

func TestServedRequestIsLogged(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	w := fetch(t, sub, "Happ/3.4.1")
	if w.Code != 200 || len(sub.keys) != 1 {
		t.Fatalf("%d, %d keys given", w.Code, len(sub.keys))
	}
	e := oneEntry(t, sub)
	want := LogEntry{At: testNow, IP: "192.0.2.7", Agent: "Happ/3.4.1", App: "happ", Format: FormatURI, Outcome: OutcomeServed}
	if e != want {
		t.Errorf("%+v, want %+v", e, want)
	}
	// The log has no token: nothing of the link, of the keys or of the profile.
	if got := strings.Join([]string{e.IP, e.Agent, e.App, e.Rule, e.Format, string(e.Outcome)}, " "); strings.Contains(got, testToken) || strings.Contains(got, subtest.Keys.UUID) {
		t.Errorf("secrets in the log: %q", got)
	}
}

func TestLogBoundsTheAgent(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	fetch(t, sub, "Happ/"+strings.Repeat("9", 5000))
	if n := len([]rune(oneEntry(t, sub).Agent)); n != MaxAgent {
		t.Errorf("%d letters of the User-Agent kept", n)
	}
}

func TestUnknownTokenIsNotLogged(t *testing.T) {
	sub := newSub(t, apps.Policy{})
	w := httptest.NewRecorder()
	handlerOf(sub).Serve(w, httptest.NewRequest(http.MethodGet, "/nothing", nil), "nothing")
	if w.Code != 404 || len(sub.log) != 0 {
		t.Errorf("%d, %d entries", w.Code, len(sub.log))
	}
}

func TestHeadIsNotLogged(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	w := fetchAs(t, sub, http.MethodHead, "/"+testToken, "Happ/3.4.1")
	if w.Code != 200 || w.Header().Get("Subscription-Userinfo") == "" || len(sub.keys) != 0 || len(sub.log) != 0 {
		t.Errorf("%d, %d keys, %d entries: a HEAD peeks at the headers", w.Code, len(sub.keys), len(sub.log))
	}
}

func TestRuleAnswers403And404(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{
		rule("no curl", "curl", apps.Action{Respond: apps.Respond403, Headers: []apps.Header{{Name: "X-Why", Value: "scraper"}}}),
		rule("no wget", "wget", apps.Action{Respond: apps.Respond404}),
	}})
	w := fetch(t, sub, "curl/8.9")
	if w.Code != 403 || w.Header().Get("X-Why") != "scraper" || w.Header().Get("Cache-Control") != "no-store" || len(sub.keys) != 0 {
		t.Errorf("403: %d %v, %d keys", w.Code, w.Header(), len(sub.keys))
	}
	if e := oneEntry(t, sub); e.Outcome != OutcomeBlocked || e.Rule != "no curl" || e.Format != "" {
		t.Errorf("%+v", e)
	}
	w = fetch(t, sub, "Wget/1.21")
	if w.Code != 404 || w.Body.String() != "404 Not Found\n" || len(sub.keys) != 0 {
		t.Errorf("404: %d %q", w.Code, w.Body)
	}
	if e := sub.log[1]; e.Outcome != OutcomeBlocked || e.Rule != "no wget" {
		t.Errorf("%+v", e)
	}
	// A HEAD is refused the same way, and not logged.
	if w := fetchAs(t, sub, http.MethodHead, "/"+testToken, "curl/8.9"); w.Code != 403 || len(sub.log) != 2 {
		t.Errorf("HEAD: %d, %d entries", w.Code, len(sub.log))
	}
}

func TestRulePage(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("page", "mozilla", apps.Action{
		Respond: apps.RespondHTML, HTML: "<h1>Use Happ</h1>",
		// A rule cannot loosen what the page is served with.
		Headers: []apps.Header{{Name: "Content-Security-Policy", Value: "default-src *"}, {Name: "X-Own", Value: "1"}},
	})}})
	w := fetch(t, sub, "Mozilla/5.0", "Accept", "text/html")
	if w.Code != 200 || w.Body.String() != "<h1>Use Happ</h1>" || w.Header().Get("X-Own") != "1" {
		t.Fatalf("%d %q %v", w.Code, w.Body, w.Header())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("content type %q", ct)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "*") {
		t.Errorf("the page runs under %q", csp)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff")
	}
	if e := oneEntry(t, sub); e.Outcome != OutcomeBlocked || e.Rule != "page" {
		t.Errorf("%+v", e)
	}
	if w := fetchAs(t, sub, http.MethodHead, "/"+testToken, "Mozilla/5.0"); w.Code != 200 || w.Body.Len() != 0 {
		t.Errorf("HEAD: %d %q", w.Code, w.Body)
	}
}

// No answer to a subscription is kept by a cache: not the profile, its HEAD, a stub, nor
// what a rule answers in its place.
func TestAnswersAreNotStored(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Blocked: []string{"shadowrocket"}, Rules: []apps.Rule{
		rule("no curl", "curl", apps.Action{Respond: apps.Respond403}),
		rule("no wget", "wget", apps.Action{Respond: apps.Respond404}),
		rule("page", "mozilla", apps.Action{Respond: apps.RespondHTML, HTML: "<h1>Use Happ</h1>"}),
	}})
	for _, c := range []struct {
		name, method, ua string
		code             int
		outcome          Outcome
	}{
		{"GET", http.MethodGet, "Happ/3.4.1", 200, OutcomeServed},
		{"HEAD", http.MethodHead, "Happ/3.4.1", 200, ""},
		{"stub", http.MethodGet, "Shadowrocket/2592 CFNetwork/1568", 200, OutcomeStub},
		{"403", http.MethodGet, "curl/8.9", 403, OutcomeBlocked},
		{"404", http.MethodGet, "Wget/1.21", 404, OutcomeBlocked},
		{"page", http.MethodGet, "Mozilla/5.0", 200, OutcomeBlocked},
	} {
		sub.log = nil
		w := fetchAs(t, sub, c.method, "/"+testToken, c.ua)
		if w.Code != c.code || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %d %v", c.name, w.Code, w.Header())
		}
		if c.outcome != "" && oneEntry(t, sub).Outcome != c.outcome {
			t.Errorf("%s: %+v", c.name, sub.log)
		}
	}
}

// A rule saved with cache headers of its own, before apps.CheckRules refused them, does not
// make an answer storable: a CDN that kept a refusal would refuse after the rule is gone.
func TestRuleCacheControlIsNoStore(t *testing.T) {
	own := []apps.Header{{Name: "Cache-Control", Value: "public, max-age=86400"}, {Name: "CDN-Cache-Control", Value: "max-age=86400"},
		{Name: "Cloudflare-CDN-Cache-Control", Value: "max-age=86400"}, {Name: "Surrogate-Control", Value: "max-age=86400"}, {Name: "X-Own", Value: "1"}}
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{
		rule("serve", "happ", apps.Action{Headers: own}),
		rule("stub", "incy", apps.Action{Respond: apps.RespondStub, Headers: own}),
		rule("403", "curl", apps.Action{Respond: apps.Respond403, Headers: own}),
		rule("404", "wget", apps.Action{Respond: apps.Respond404, Headers: own}),
		rule("page", "mozilla", apps.Action{Respond: apps.RespondHTML, HTML: "<h1>Use Happ</h1>", Headers: own}),
	}})
	for _, ua := range []string{"Happ/3.4.1", "INCY/1.0", "curl/8.9", "Wget/1.21", "Mozilla/5.0"} {
		w := fetch(t, sub, ua)
		if got := w.Header().Values("Cache-Control"); len(got) != 1 || got[0] != "no-store" || w.Header().Get("X-Own") != "1" {
			t.Errorf("%s: %d %v", ua, w.Code, w.Header())
		}
		for _, name := range apps.CacheHeaders[1:] {
			if v := w.Header().Values(name); len(v) != 0 {
				t.Errorf("%s: %s %v", ua, name, v)
			}
		}
	}
}

// A real server lets the handler take the connection: the client gets nothing.
func TestRuleDropsTheConnection(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("drop", "badbot", apps.Action{Respond: apps.RespondDrop})}})
	// The client sees the connection closed before the handler has returned: the log is read
	// once it has.
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		handlerOf(sub).Serve(w, r, testToken)
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/"+testToken, nil)
	req.Header.Set("User-Agent", "BadBot/1")
	resp, err := srv.Client().Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("an answer came: %d", resp.StatusCode)
	}
	<-done
	if e := oneEntry(t, sub); e.Outcome != OutcomeDropped || e.Rule != "drop" || e.App != "" {
		t.Errorf("%+v", e)
	}
}

// Where the connection cannot be taken over (HTTP/2) the handler aborts, after the log.
func TestRuleDropAbortsWhereTheConnectionIsNotTheHandlers(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("drop", "badbot", apps.Action{Respond: apps.RespondDrop})}})
	defer func() {
		if p := recover(); !errors.Is(asError(p), http.ErrAbortHandler) {
			t.Errorf("panic %v, want http.ErrAbortHandler", p)
		}
		if e := oneEntry(t, sub); e.Outcome != OutcomeDropped {
			t.Errorf("%+v", e)
		}
	}()
	fetch(t, sub, "BadBot/1")
	t.Fatal("the handler returned")
}

func asError(p any) error {
	err, _ := p.(error)
	return err
}

func TestRuleForcesTheFormat(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("happ gets clash", "happ", apps.Action{Format: FormatClash,
		Headers: []apps.Header{{Name: "Profile-Update-Interval", Value: "6"}}})}})
	w := fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/yaml") || !strings.Contains(w.Body.String(), "proxies:") {
		t.Fatalf("%d %v\n%.200s", w.Code, w.Header(), w.Body)
	}
	// The rule's headers go over the panel's own.
	if got := w.Header().Get("Profile-Update-Interval"); got != "6" {
		t.Errorf("Profile-Update-Interval %q", got)
	}
	if e := oneEntry(t, sub); e.Format != FormatClash || e.Rule != "happ gets clash" || e.App != "happ" || e.Outcome != OutcomeServed {
		t.Errorf("%+v", e)
	}
	// ?format= does not undo it: the rule is the admin's word about this client.
	if w := fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format=uri", "Happ/3.4.1"); !strings.HasPrefix(w.Header().Get("Content-Type"), "text/yaml") {
		t.Errorf("?format= wins: %v", w.Header())
	}
}

// Every format a rule may name is one the handler can write.
func TestEveryNamedFormatIsServed(t *testing.T) {
	for _, f := range Formats {
		sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("f", "curl", apps.Action{Format: f})}})
		if w := fetch(t, sub, "curl/8.9"); w.Code != 200 || w.Body.Len() == 0 || sub.log[0].Format != f {
			t.Errorf("%s: %d, %d bytes, %+v", f, w.Code, w.Body.Len(), sub.log)
		}
	}
	for _, f := range Formats {
		if err := rule("x", "curl", apps.Action{Format: f}).Check("r", apps.CheckOpts{Formats: Formats}); err != nil {
			t.Errorf("%s is named by Formats and refused by Check: %v", f, err)
		}
	}
}

func TestRuleSkipsHWID(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("tv", "smarttv", apps.Action{SkipHWID: true})}})
	fetch(t, sub, "SmartTV/1")
	fetch(t, sub, "Happ/3.4.1")
	if len(sub.keys) != 2 || !sub.keys[0].SkipHWID || sub.keys[1].SkipHWID {
		t.Errorf("devices asked: %+v", sub.keys)
	}
}

func TestBlockedAppGetsAStubWithoutKeys(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true, Blocked: []string{"shadowrocket", "happ"}})
	w := fetch(t, sub, "Shadowrocket/2592 CFNetwork/1568")
	if w.Code != 200 || len(sub.keys) != 0 {
		t.Fatalf("%d, %d keys: a blocked app must not take a device's place", w.Code, len(sub.keys))
	}
	if got := stubName(t, w); got != "⛔ This app is not supported —\ninstall INCY, Koala Clash or Mikan" {
		t.Errorf("stub: %q", got)
	}
	if e := oneEntry(t, sub); e.Outcome != OutcomeStub || e.Rule != apps.RuleApps || e.App != "shadowrocket" || e.Format != FormatURI {
		t.Errorf("%+v", e)
	}
	// The admin's own words, in the format of the app: a Clash app gets a Clash stub, an entry
	// a line of the text.
	sub.cfg.Responses, _ = apps.NewResponder(apps.Policy{NoBuiltin: true, Blocked: []string{"koala"}, Text: "Use Happ\nfrom the store"})
	w = fetch(t, sub, "koala-clash/1.4.1")
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/yaml") || !strings.Contains(w.Body.String(), "name: Use Happ\n") ||
		!strings.Contains(w.Body.String(), "name: from the store\n") {
		t.Errorf("%v\n%.300s", w.Header(), w.Body)
	}
	// An app that is not blocked is served.
	fetch(t, sub, "INCY/2.1.0")
	if e := sub.log[len(sub.log)-1]; e.Outcome != OutcomeServed || e.App != "incy" || len(sub.keys) != 1 {
		t.Errorf("an allowed app: %+v, %d keys", e, len(sub.keys))
	}
}

func TestBuiltinRuleAnswersADiscontinuedApp(t *testing.T) {
	sub := newSub(t, apps.Policy{})
	w := fetch(t, sub, "ClashforWindows/0.20.39")
	if len(sub.keys) != 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/yaml") || !strings.Contains(w.Body.String(), "This app is not supported") {
		t.Errorf("%d %v\n%.300s", w.Code, w.Header(), w.Body)
	}
	if e := oneEntry(t, sub); e.Rule != apps.RuleOld || e.Outcome != OutcomeStub {
		t.Errorf("%+v", e)
	}
}

func TestStubsOfOtherReasonsAreLogged(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.keysErr = ErrDeviceLimit
	fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc")
	if e := oneEntry(t, sub); e.Outcome != OutcomeStub || e.Rule != "" || e.App != "happ" {
		t.Errorf("%+v", e)
	}
	sub = newSub(t, apps.Policy{NoBuiltin: true})
	sub.user.State = StateExpired
	sub.cfg.InactiveServer = true
	fetch(t, sub, "Happ/3.4.1")
	if e := oneEntry(t, sub); e.Outcome != OutcomeStub {
		t.Errorf("an ended subscription: %+v", e)
	}
	sub = newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.Nodes = nil
	fetch(t, sub, "Happ/3.4.1")
	if e := oneEntry(t, sub); e.Outcome != OutcomeStub {
		t.Errorf("nothing to connect to: %+v", e)
	}
}

func TestPageIsLogged(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	h := handlerOf(sub)
	h.SetPage(func(w http.ResponseWriter, _ *http.Request, _ Config) { _, _ = w.Write([]byte("page")) })
	r := httptest.NewRequest(http.MethodGet, "/"+testToken, nil)
	r.Header.Set("User-Agent", "Mozilla/5.0")
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	h.Serve(w, r, testToken)
	if w.Body.String() != "page" {
		t.Fatalf("%q", w.Body)
	}
	if e := oneEntry(t, sub); e.Outcome != OutcomeServed || e.Format != FormatHTML || e.App != "" {
		t.Errorf("%+v", e)
	}
	// A messenger's preview gets the page, and the log says so, not the links Resolve picks.
	for _, c := range []struct{ target, body, format string }{
		{"/" + testToken, "page", FormatHTML},
		{"/" + testToken + "?format=uri", "", FormatURI},
	} {
		sub.log = nil
		r = httptest.NewRequest(http.MethodGet, c.target, nil)
		r.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
		w = httptest.NewRecorder()
		h.Serve(w, r, testToken)
		if c.body != "" && w.Body.String() != c.body || c.body == "" && w.Body.String() == "page" {
			t.Errorf("%s: %q", c.target, w.Body)
		}
		if e := oneEntry(t, sub); e.Outcome != OutcomeServed || e.Format != c.format {
			t.Errorf("%s: %+v", c.target, e)
		}
	}
	// With no page to send, a browser gets the links, and the log says so.
	sub.log = nil
	w = fetch(t, sub, "Mozilla/5.0", "Accept", "text/html")
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || len(stubName(t, w)) == 0 {
		t.Errorf("no page: %v\n%.200s", w.Header(), w.Body)
	}
	if e := oneEntry(t, sub); e.Outcome != OutcomeServed || e.Format != FormatURI {
		t.Errorf("no page: %+v", e)
	}
}

// A stub in place of an xray JSON answer is a link, and the log has the format it went out
// in; its body is the one of the stub with the xray JSON switch off.
func TestStubFormatIsLogged(t *testing.T) {
	for _, c := range []struct {
		name    string
		blocked []string
		keysErr error
	}{
		{"turned away", []string{"happ"}, nil},
		{"device limit", nil, ErrDeviceLimit},
	} {
		var bodies []string
		for _, on := range []bool{false, true} {
			sub := newSub(t, apps.Policy{NoBuiltin: true, Blocked: c.blocked})
			sub.cfg.XrayJSON, sub.keysErr = on, c.keysErr
			w := fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc")
			if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
				t.Errorf("%s, xray JSON %v: %v", c.name, on, w.Header())
			}
			if e := oneEntry(t, sub); e.Outcome != OutcomeStub || e.Format != FormatURI {
				t.Errorf("%s, xray JSON %v: %+v", c.name, on, e)
			}
			bodies = append(bodies, w.Body.String())
		}
		if bodies[0] != bodies[1] {
			t.Errorf("%s: the stub changed with the switch:\n%s\n%s", c.name, bodies[0], bodies[1])
		}
	}
}

func TestResolve(t *testing.T) {
	h := http.Header{"User-Agent": {"Happ/3.4.1"}}
	if got := Resolve(h, "", apps.Decision{}, false); got != FormatURI {
		t.Errorf("%s", got)
	}
	if got := Resolve(h, "clash", apps.Decision{}, true); got != FormatClash {
		t.Errorf("?format=: %s", got)
	}
	// Happ runs whole xray configs while the switch is on, unless the request asks for links.
	if got := Resolve(h, "", apps.Decision{}, true); got != FormatXray {
		t.Errorf("Happ: %s", got)
	}
	if got := Resolve(h, "uri", apps.Decision{}, true); got != FormatURI {
		t.Errorf("Happ asking for links: %s", got)
	}
	if got := Resolve(http.Header{"User-Agent": {"v2rayNG/1.10.20"}}, "", apps.Decision{}, true); got != FormatURI {
		t.Errorf("an xray app off the list: %s", got)
	}
	for _, q := range []string{"xray", "json", "v2ray-json"} {
		if got := Resolve(http.Header{"User-Agent": {"curl/8.9"}}, q, apps.Decision{}, false); got != FormatXray {
			t.Errorf("?format=%s: %s", q, got)
		}
	}
	if got := Resolve(h, "clash", apps.Decision{Action: apps.Action{Format: FormatSingBox}}, true); got != FormatSingBox {
		t.Errorf("a rule's format: %s", got)
	}
	// A stub of Happ's xray JSON answer goes out as links; a stub of the other formats as
	// the format itself.
	if got := StubFormat(Resolve(h, "", apps.Decision{}, true)); got != FormatURI {
		t.Errorf("Happ's stub: %s", got)
	}
	for _, f := range []string{FormatClash, FormatSingBox, FormatURI} {
		if got := StubFormat(f); got != f {
			t.Errorf("StubFormat(%s) = %s", f, got)
		}
	}
}

// Happ gets the xray JSON profile, a list of whole configs, while the switch is on; with it
// off, or for a stub, the links.
func TestXrayJSONForTheAppsOfTheList(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.XrayJSON = true
	w := fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc")
	var configs []map[string]any
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || json.Unmarshal(w.Body.Bytes(), &configs) != nil ||
		len(configs) < 2 || configs[0]["remarks"] != "Auto" {
		t.Fatalf("%d %v\n%.300s", w.Code, w.Header(), w.Body)
	}
	if e := oneEntry(t, sub); e.Format != FormatXray || e.Outcome != OutcomeServed {
		t.Errorf("%+v", e)
	}
	sub.keysErr = ErrDeviceLimit
	if w := fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc"); !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") || !strings.Contains(stubName(t, w), "device places") {
		t.Errorf("the stub is a link: %v\n%.200s", w.Header(), w.Body)
	}
	sub.keysErr, sub.cfg.XrayJSON = nil, false
	if w := fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc"); !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Errorf("switched off: %v", w.Header())
	}
}

// hwidHeaders are the device binding's headers of an answer.
func hwidHeaders(w *httptest.ResponseRecorder) map[string]string {
	out := map[string]string{}
	for k := range w.Header() {
		if strings.HasPrefix(k, "X-Hwid-") {
			out[k] = w.Header().Get(k)
		}
	}
	return out
}

// Every reason Keys gives for no keys has a stub of its own, in the panel's language, and
// the headers the apps that read the device binding show.
func TestKeysErrorStubs(t *testing.T) {
	noHWID := map[string]string{"X-Hwid-Not-Supported": "true"}
	for _, c := range []struct {
		name    string
		err     error
		blocked []string
		en, ru  string
		hdr     map[string]string
	}{
		{"no hwid", ErrNoHWID, nil,
			"⛔ The app does not send a device ID —\ninstall Happ, Koala Clash or INCY",
			"⛔ Приложение не сообщает ID устройства —\nпоставьте Happ, Koala Clash или INCY", noHWID},
		{"no hwid, some apps blocked", ErrNoHWID, []string{"koala"},
			"⛔ The app does not send a device ID —\ninstall Happ or INCY",
			"⛔ Приложение не сообщает ID устройства —\nпоставьте Happ или INCY", noHWID},
		{"no hwid, one app left", ErrNoHWID, []string{"happ", "koala"},
			"⛔ The app does not send a device ID —\ninstall INCY",
			"⛔ Приложение не сообщает ID устройства —\nпоставьте INCY", noHWID},
		{"no hwid, every app blocked", ErrNoHWID, []string{"happ", "koala", "incy"},
			"⛔ The app does not send a device ID —\nopen the subscription link in a browser",
			"⛔ Приложение не сообщает ID устройства —\nоткройте ссылку подписки в браузере", noHWID},
		{"banned", ErrDeviceBanned, nil,
			"⛔ This device is blocked",
			"⛔ Устройство заблокировано", map[string]string{}},
		{"unbound until", &UnboundError{Until: testNow.Add(90 * time.Minute)}, nil,
			"⏸ This device was unbound —\nit can connect again in 2 h",
			"⏸ Устройство отвязано —\nподключится снова через 2 ч", map[string]string{}},
		{"unbound, the time is past", &UnboundError{Until: testNow.Add(-time.Minute)}, nil,
			"⏸ This device was unbound —\nit can connect again in 1 h",
			"⏸ Устройство отвязано —\nподключится снова через 1 ч", map[string]string{}},
		{"unbound forever", &UnboundError{Until: testNow.Add(time.Hour), Forever: true}, nil,
			"⏸ This device was unbound —\nonly the administrator\ncan let it connect again",
			"⏸ Устройство отвязано —\nподключить его снова может\nтолько администратор", map[string]string{}},
	} {
		for lang, want := range map[string]string{"en": c.en, "ru": c.ru} {
			sub := newSub(t, apps.Policy{NoBuiltin: true, Blocked: c.blocked})
			sub.cfg.Lang = lang
			sub.keysErr = c.err
			w := fetch(t, sub, "v2rayNG/1.10.20")
			if w.Code != 200 || len(sub.keys) != 1 {
				t.Fatalf("%s/%s: %d, %d keys asked", c.name, lang, w.Code, len(sub.keys))
			}
			if got := stubName(t, w); got != want {
				t.Errorf("%s/%s: %q, want %q", c.name, lang, got, want)
			}
			if got := hwidHeaders(w); !maps.Equal(got, c.hdr) {
				t.Errorf("%s/%s: headers %v, want %v", c.name, lang, got, c.hdr)
			}
			if e := oneEntry(t, sub); e.Outcome != OutcomeStub || e.Format != FormatURI {
				t.Errorf("%s/%s: %+v", c.name, lang, e)
			}
			// A device that gets no keys took no profile.
			if sub.fetched != 0 {
				t.Errorf("%s/%s: Fetched %d times", c.name, lang, sub.fetched)
			}
		}
	}
}

// A subscription that cannot connect gets the notice of its state, or the admin's words.
func TestInactiveNotice(t *testing.T) {
	for _, c := range []struct {
		state      State
		lang, text string
		want       string
	}{
		{StateLimited, "en", "", "⛔ The traffic is used up —\nbuy more or renew in the bot"},
		{StateLimited, "ru", "", "⛔ Трафик закончился —\nдокупите или продлите подписку в боте"},
		{StateDisabled, "en", "", "⛔ The subscription is turned off —\nwrite to support"},
		{StateDisabled, "ru", "", "⛔ Подписка отключена —\nнапишите в поддержку"},
		// The admin's lines are entries of their own, and a long one goes on in the next.
		{StateLimited, "en", "{name}, top up at {brand}\nnow", "u, top up at Mikan\nnow"},
		{StateDisabled, "ru", "{name} — напишите в {brand}", "u — напишите в Mikan"},
		{StateDisabled, "ru", "Подписка {name} отключена. Чтобы её включить, напишите в поддержку {brand}",
			"Подписка u отключена.\nЧтобы её включить,\nнапишите в поддержку Mikan"},
		// The admin's text that fills to nothing gives way to the built-in one.
		{StateLimited, "en", "{tariff}", "⛔ The traffic is used up —\nbuy more or renew in the bot"},
		{StateLimited, "en", "{tariff}\n \n", "⛔ The traffic is used up —\nbuy more or renew in the bot"},
	} {
		sub := newSub(t, apps.Policy{NoBuiltin: true})
		sub.cfg.Lang, sub.cfg.InactiveServer, sub.cfg.InactiveText = c.lang, true, c.text
		sub.user.State = c.state
		w := fetch(t, sub, "v2rayNG/1.10.20")
		if got := stubName(t, w); w.Code != 200 || got != c.want {
			t.Errorf("%s/%s %q: %d %q, want %q", c.state, c.lang, c.text, w.Code, got, c.want)
		}
		if e := oneEntry(t, sub); e.Outcome != OutcomeStub || sub.fetched != 0 {
			t.Errorf("%s/%s: %+v, Fetched %d times", c.state, c.lang, e, sub.fetched)
		}
	}
}

// A subscription whose main traffic ran out still connects to its server groups apart from it,
// which the nodes let it into: it gets their servers in place of the notice, without the
// servers of the main traffic that the nodes turn away. A group on the main traffic or with its
// own limit used up leaves it the notice, and so does an ended term whatever its groups.
func TestInactiveNoticeKeepsTheGroupsApart(t *testing.T) {
	for _, c := range []struct {
		name  string
		state State
		group AppGroup
		apart bool
	}{
		{"without a limit", StateLimited, AppGroup{ID: 7, Name: "VPS", Mode: GroupUnlimited, State: "active"}, true},
		{"own limit with traffic left", StateLimited, AppGroup{ID: 7, Name: "WL", Mode: GroupOwn, Limit: ptr(50 << 30), Left: ptr(1 << 30), State: "active"}, true},
		{"own limit used up", StateLimited, AppGroup{ID: 7, Name: "WL", Mode: GroupOwn, Limit: ptr(50 << 30), Left: ptr(0), State: "exhausted"}, false},
		{"on the main traffic", StateLimited, AppGroup{ID: 7, Name: "Main", Mode: GroupMain, State: "active"}, false},
		{"term over", StateExpired, AppGroup{ID: 7, Name: "VPS", Mode: GroupUnlimited, State: "active"}, false},
	} {
		sub := newSub(t, apps.Policy{NoBuiltin: true})
		sub.cfg.InactiveServer = true
		sub.user.State = c.state
		sub.groups, sub.pool = AppGroups{V: 1, Groups: []AppGroup{c.group}}, 7
		w := fetch(t, sub, "v2rayNG/1.10.20")
		e := oneEntry(t, sub)
		if !c.apart {
			if e.Outcome != OutcomeStub || !strings.HasPrefix(stubName(t, w), "⛔") {
				t.Errorf("%s: %s %q, want the notice", c.name, e.Outcome, stubName(t, w))
			}
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(w.Body.String())
		if err != nil {
			t.Fatalf("%s: not links: %q", c.name, w.Body)
		}
		links := strings.Fields(string(raw))
		if w.Code != 200 || e.Outcome != OutcomeServed || len(links) != 1 || !strings.HasSuffix(links[0], "#VLESS%20XHTTP") || sub.fetched != 1 {
			t.Errorf("%s: %d %s, Fetched %d times, want the group's server alone: %q", c.name, w.Code, e.Outcome, sub.fetched, links)
		}
	}
}

func testGroups() AppGroups {
	return AppGroups{V: 1, Groups: []AppGroup{{ID: 7, Name: "Video", Mode: GroupOwn, Limit: ptr(10 << 30), Left: ptr(3 << 30), State: "active", Proxies: []string{"NL"}}}}
}

// The Mikan app that asks for the groups gets X-Mikan-Groups beside the profile, the
// servers of each named as that profile has them; any other request goes without it, and
// without asking.
func TestGroupsHeader(t *testing.T) {
	for _, target := range []string{"/" + testToken, "/" + testToken + "?format=clash"} {
		sub := newSub(t, apps.Policy{NoBuiltin: true})
		sub.groups, sub.pool = testGroups(), 7
		w := fetchAs(t, sub, http.MethodGet, target, "MikanApp/1.0", apps.FeaturesHeader, "routes, groups")
		if w.Code != 200 || w.Header().Get(GroupsHeader) == "" || sub.groupsCalls != 1 {
			t.Fatalf("%s: %d %v, %d calls", target, w.Code, w.Header(), sub.groupsCalls)
		}
		// The source's "NL" is no server of the profile: the group has the one in it alone.
		if g := decodeGroups(t, w.Header().Get(GroupsHeader)).Groups; len(g) != 1 || !slices.Equal(g[0].Proxies, []string{"VLESS XHTTP"}) {
			t.Errorf("%s: groups %+v", target, g)
		}
		w = fetchAs(t, sub, http.MethodGet, target, "MikanApp/1.0")
		if _, ok := w.Header()[GroupsHeader]; ok || sub.groupsCalls != 1 {
			t.Errorf("%s: groups sent unasked: %v, %d calls", target, w.Header(), sub.groupsCalls)
		}
	}
}

// Groups that cannot be read cost the app its header, not its profile.
func TestGroupsErrorServesTheProfile(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	want := fetch(t, sub, "MikanApp/1.0").Body.String()
	sub.groups, sub.groupsErr = testGroups(), errors.New("db is gone")
	var logged bytes.Buffer
	h := handlerOf(sub)
	h.SetLogger(slog.New(slog.NewTextHandler(&logged, nil)))
	r := httptest.NewRequest(http.MethodGet, "/"+testToken, nil)
	r.Header.Set("User-Agent", "MikanApp/1.0")
	r.Header.Set(apps.FeaturesHeader, "groups")
	w := httptest.NewRecorder()
	h.Serve(w, r, testToken)
	if _, ok := w.Header()[GroupsHeader]; w.Code != 200 || ok || w.Body.String() != want {
		t.Errorf("%d %v\n%.200s", w.Code, w.Header(), w.Body)
	}
	if e := sub.log[len(sub.log)-1]; e.Outcome != OutcomeServed {
		t.Errorf("%+v", e)
	}
	if !strings.Contains(logged.String(), `msg="subscription: the server groups for the Mikan app are not read" err="db is gone"`) {
		t.Errorf("logged %q", logged.String())
	}
}

// failingSource cannot read subscriptions at all.
type failingSource struct{}

func (failingSource) Subscription(context.Context, string) (Subscription, error) {
	return nil, errors.New("db is gone")
}

// A failure of the panel's own is a bare 500 that tells nothing of why, and is not logged:
// the request log is of what clients were given.
func TestPanelFailuresAre500(t *testing.T) {
	check := func(name string, sub *fakeSub, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != 500 || w.Body.String() != "internal error\n" || len(sub.log) != 0 {
			t.Errorf("%s: %d %q, %d entries", name, w.Code, w.Body, len(sub.log))
		}
	}
	// A source that fails has no subscription whose log could be written: only the answer
	// is checked.
	w := httptest.NewRecorder()
	New(failingSource{}, time.Now, func(*http.Request) string { return "" }).Serve(w, httptest.NewRequest(http.MethodGet, "/"+testToken, nil), testToken)
	if w.Code != 500 || w.Body.String() != "internal error\n" {
		t.Errorf("source: %d %q", w.Code, w.Body)
	}

	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.userErr = errors.New("db is gone")
	check("user", sub, fetch(t, sub, "Happ/3.4.1"))
	if len(sub.keys) != 0 {
		t.Errorf("user: %d keys asked", len(sub.keys))
	}

	sub = newSub(t, apps.Policy{NoBuiltin: true})
	sub.keysErr = errors.New("db is gone")
	check("keys", sub, fetch(t, sub, "Happ/3.4.1"))

	sub = newSub(t, apps.Policy{NoBuiltin: true})
	sub.inboundsErr = errors.New("db is gone")
	check("inbounds", sub, fetch(t, sub, "Happ/3.4.1"))
	if len(sub.keys) != 1 || sub.fetched != 0 {
		t.Errorf("inbounds: %d keys asked, Fetched %d times", len(sub.keys), sub.fetched)
	}

	// A profile the renderers fail on for a reason of their own; nothing for the app to
	// connect to is a stub instead.
	sub = newSub(t, apps.Policy{NoBuiltin: true})
	w = httptest.NewRecorder()
	if out := handlerOf(sub).profileFailed(w, sub.cfg, &exchange{format: FormatSingBox}, errors.New("marshal")); out != "" || w.Code != 500 || w.Body.String() != "internal error\n" {
		t.Errorf("render: %q %d %q", out, w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	if out := handlerOf(sub).profileFailed(w, sub.cfg, &exchange{format: FormatURI}, model.ErrNoProxies); out != OutcomeStub ||
		stubName(t, w) != "⛔ There are no servers\nthis app can use —\nopen the subscription link in a browser" {
		t.Errorf("no proxies: %q %q", out, stubName(t, w))
	}
}

// Fetched is recorded once a profile went out, and only then: the block detector must not
// trust a device that got a stub or nothing, whatever the request asked for.
func TestFetchedOnceTheProfileWentOut(t *testing.T) {
	for _, c := range []struct {
		name    string
		method  string
		target  string
		ua      string
		set     func(*fakeSub)
		fetched int
	}{
		{"clash", http.MethodGet, "/" + testToken + "?format=clash", "Happ/3.4.1", nil, 1},
		{"links", http.MethodGet, "/" + testToken, "Happ/3.4.1", nil, 1},
		{"HEAD", http.MethodHead, "/" + testToken, "Happ/3.4.1", nil, 0},
		{"a rule's stub", http.MethodGet, "/" + testToken, "Happ/3.4.1", func(s *fakeSub) {
			s.cfg.Responses, _ = apps.NewResponder(apps.Policy{NoBuiltin: true, Blocked: []string{"happ"}})
		}, 0},
		{"device limit", http.MethodGet, "/" + testToken, "Happ/3.4.1", func(s *fakeSub) { s.keysErr = ErrDeviceLimit }, 0},
		{"nothing to connect to", http.MethodGet, "/" + testToken, "Happ/3.4.1", func(s *fakeSub) { s.cfg.Nodes = nil }, 0},
	} {
		sub := newSub(t, apps.Policy{NoBuiltin: true})
		if c.set != nil {
			c.set(sub)
		}
		w := fetchAs(t, sub, c.method, c.target, c.ua)
		if w.Code != 200 || sub.fetched != c.fetched {
			t.Errorf("%s: %d, Fetched %d times, want %d", c.name, w.Code, sub.fetched, c.fetched)
		}
	}
}

// A client that hangs up as the profile is written still took it: the record does not go
// with the request's context.
func TestFetchedOutlivesTheClient(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/"+testToken, nil)
	r.Header.Set("User-Agent", "Happ/3.4.1")
	w := httptest.NewRecorder()
	handlerOf(sub).Serve(&hangUp{ResponseRecorder: w, cancel: cancel}, r, testToken)
	if w.Code != 200 || len(sub.fetchedErrs) != 1 || sub.fetchedErrs[0] != nil {
		t.Errorf("%d, Fetched with %v", w.Code, sub.fetchedErrs)
	}
}

// hangUp is a client that hangs up as soon as the body is written.
type hangUp struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (h *hangUp) Write(b []byte) (int, error) {
	defer h.cancel()
	return h.ResponseRecorder.Write(b)
}

// {devices} counts the bound devices only with binding on and a text that uses it.
func TestAnnouncementDevices(t *testing.T) {
	u := User{Name: "u", Devices: ptr(3), Places: true}
	for _, c := range []struct {
		name     string
		announce string
		binding  bool
		boundErr error
		want     string
		calls    int
	}{
		{"counted", "{name}: {devices}", true, nil, "u: 2/3", 1},
		{"binding off", "{name}: {devices}", false, nil, "u: up to 3 at once", 0},
		{"not counted", "{name}: {devices}", true, errors.New("db is gone"), "u: up to 3 at once", 1},
		{"not used", "{name}", true, nil, "u", 0},
		{"none", "", true, nil, "", 0},
	} {
		sub := newSub(t, apps.Policy{NoBuiltin: true})
		sub.bound, sub.boundErr = 2, c.boundErr
		sub.cfg.Announce, sub.cfg.Binding = c.announce, c.binding
		if got := Announcement(context.Background(), sub, u, sub.cfg, testNow); got != c.want || sub.boundCalls != c.calls {
			t.Errorf("%s: %q, %d counts; want %q, %d", c.name, got, sub.boundCalls, c.want, c.calls)
		}
	}
}

// The title and the branding of a fetch show the bound devices, and the page is the one of
// the panel's own address.
func TestFetchShowsBoundDevices(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.bound = 2
	sub.user.Devices, sub.user.Places = ptr(3), true
	sub.cfg.Binding, sub.cfg.Title = true, "{brand} · {devices}"
	sub.cfg.App = AppBrand{Enabled: true}
	sub.cfg.SubBase = "https://sub.example.com/s"
	w := fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc")
	for k, v := range map[string]string{
		"Profile-Title":           "base64:" + base64.StdEncoding.EncodeToString([]byte("Mikan · 2/3")),
		"Profile-Web-Page-Url":    "https://sub.example.com/s/" + testToken,
		"X-Brand-Renew-URL":       "https://sub.example.com/s/" + testToken,
		"X-Brand-Max-Devices":     "3",
		"X-Brand-Current-Devices": "2",
	} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s: %q, want %q", k, got, v)
		}
	}
	// Once for the title and the branding both.
	if sub.boundCalls != 1 {
		t.Errorf("counted %d times", sub.boundCalls)
	}
	// Devices that cannot be counted leave the count out, the limit in.
	sub.boundErr = errors.New("db is gone")
	w = fetch(t, sub, "Happ/3.4.1", "X-Hwid", "abc")
	if _, ok := w.Header()["X-Brand-Current-Devices"]; ok || w.Header().Get("X-Brand-Max-Devices") != "3" {
		t.Errorf("not counted: %v", w.Header())
	}
}

// ownClash is an admin's own Clash profile with a rule of its own to tell it by.
const ownClash = "proxy-groups:\n  - {name: Net, type: select, include-all-proxies: true}\nrules:\n  - DOMAIN-SUFFIX,mine.example,DIRECT\n  - MATCH,Net\n"

// Stash takes no own profile: with a Clash template of the admin's it gets the built-in
// profile, the same as without one.
func TestStashGetsTheBuiltInProfile(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	const stash = "Stash/3.1.1 Clash/1.9.0"
	builtIn := fetch(t, sub, stash).Body.String()
	sub.cfg.Templates = []model.Template{{ID: 1, Core: model.CoreMihomo, Default: true, Body: ownClash}}
	if w := fetch(t, sub, "mihomo/1.19.31"); !strings.Contains(w.Body.String(), "mine.example") {
		t.Fatalf("a mihomo app gets the template:\n%s", w.Body)
	}
	if w := fetch(t, sub, stash); w.Code != http.StatusOK || w.Body.String() != builtIn {
		t.Fatalf("Stash: %d\n%s", w.Code, w.Body)
	}
}

// Happ and INCY, which take no Clash profile, read their routing of the Clash template all
// the same: the one the Clash profile of the request would be made of.
func TestHappRoutingOfTheClashTemplate(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.Happ.Routing = xray.HappRoutingAuto
	sub.cfg.Templates = []model.Template{{ID: 1, Core: model.CoreMihomo, Default: true, Body: ownClash}}
	w := fetch(t, sub, "Happ/3.4.1")
	if p := decodeHapp(t, w.Header().Get("routing")); !slices.Contains(p.DirectSites, "domain:mine.example") {
		t.Fatalf("Happ: %+v", p)
	}
	if w := fetch(t, sub, "INCY/2.1.0"); w.Header().Get("routing") != incyAutoRouting(sub.cfg, ownClash) || w.Header().Get("routing") == incyAutoRouting(sub.cfg, "") {
		t.Fatalf("INCY: %q", w.Header().Get("routing"))
	}
}

func TestRuleMatchesSubjectAndSkipsAutoRoutingForLightXray(t *testing.T) {
	lightBody := `{
  "mikan": {"types": ["vless"]},
  "inbounds": [{"tag": "socks", "protocol": "socks", "listen": "127.0.0.1", "port": 10808}],
  "outbounds": [{"tag": "direct", "protocol": "freedom"}],
  "routing": {"domainStrategy": "AsIs", "rules": [{"network": "tcp,udp", "outboundTag": "proxy"}]}
}`
	geoBody := `{
  "inbounds": [{"tag": "socks", "protocol": "socks", "listen": "127.0.0.1", "port": 10808}],
  "outbounds": [{"tag": "direct", "protocol": "freedom"}],
  "routing": {"domainStrategy": "AsIs", "rules": [{"domain": ["geosite:category-ru"], "outboundTag": "direct"}, {"network": "tcp,udp", "outboundTag": "proxy"}]}
}`
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{
		{Name: "ios-tariff-5", Enabled: true, When: apps.Group{Op: apps.And, Conds: []apps.Cond{
			{Header: "X-Device-Os", Op: apps.OpEquals, Value: "ios"},
			{Kind: apps.CondTariff, Value: "5"},
		}}, Do: apps.Action{Respond: apps.RespondServe, Format: FormatXray, Template: 10}},
	}})
	sub.cfg.Happ.Routing = xray.HappRoutingAuto
	sub.cfg.XrayJSON = true
	sub.cfg.Templates = []model.Template{
		{ID: 10, Core: model.CoreXray, Body: lightBody},
		{ID: 11, Core: model.CoreXray, Default: true, Body: geoBody},
	}
	sub.cfg.Subject = apps.Subject{Tariff: 5, Group: 2}
	r := httptest.NewRequest(http.MethodGet, "/"+testToken, nil)
	r.Header.Set("User-Agent", "Happ/4.7.0")
	r.Header.Set("X-Device-Os", "ios")
	w := httptest.NewRecorder()
	handlerOf(sub).Serve(w, r, testToken)
	if w.Code != http.StatusOK || w.Header().Get("routing") != "" {
		t.Fatalf("light xray template should omit auto routing header: code=%d routing=%q", w.Code, w.Header().Get("routing"))
	}
	if strings.Contains(w.Body.String(), "Hysteria2") || strings.Contains(w.Body.String(), `"mikan"`) {
		t.Fatalf("light xray template should filter protocols and strip mikan key:\n%s", w.Body.String())
	}
	// Another tariff gets the default xray template with geosite, so auto routing stays on.
	sub.cfg.Subject = apps.Subject{Tariff: 1, Group: 2}
	w = httptest.NewRecorder()
	handlerOf(sub).Serve(w, r, testToken)
	if w.Code != http.StatusOK || w.Header().Get("routing") == "" {
		t.Fatalf("geodata xray template should keep auto routing header: code=%d routing=%q", w.Code, w.Header().Get("routing"))
	}
	// If a geodata-free Xray template fails to render and falls back to built-in Xray, the routing header stays on.
	brokenLight := `{
  "inbounds": [{"tag": "socks", "protocol": "socks", "listen": "127.0.0.1", "port": 10808}],
  "outbounds": [{"tag": "direct", "protocol": "freedom"}],
  "routing": {"domainStrategy": "AsIs", "rules": [{"network": "tcp,udp", "outboundTag": "missing"}]}
}`
	sub.cfg.Templates = []model.Template{{ID: 10, Core: model.CoreXray, Body: brokenLight}}
	sub.cfg.Subject = apps.Subject{Tariff: 5, Group: 2}
	w = httptest.NewRecorder()
	handlerOf(sub).Serve(w, r, testToken)
	if w.Code != http.StatusOK || w.Header().Get("routing") == "" {
		t.Fatalf("fallback from broken light xray template should keep auto routing header: code=%d routing=%q", w.Code, w.Header().Get("routing"))
	}
	// A template that takes none of the user's servers leaves them the built-in profile, not an error.
	sub.cfg.Templates = []model.Template{{ID: 10, Core: model.CoreXray, Body: strings.Replace(lightBody, `"vless"`, `"trojan-of-nobody"`, 1)}}
	w = httptest.NewRecorder()
	handlerOf(sub).Serve(w, r, testToken)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "vless") {
		t.Fatalf("a template with none of the user's servers: code=%d\n%s", w.Code, w.Body.String())
	}
}

// Happ is told to put a password on its local proxies with every answer, a HEAD's and a
// stub's too, whatever format it gets and with no setting; INCY and the other apps are not,
// and the admin's own header says otherwise.
func TestHappLocalProxiesTakeAPassword(t *testing.T) {
	auth := func(w *httptest.ResponseRecorder) [2]string {
		return [2]string{w.Header().Get("socks-auth-mode"), w.Header().Get("http-auth-mode")}
	}
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("stub", "turned-away", apps.Action{Respond: apps.RespondStub})}})
	for _, json := range []bool{true, false} {
		sub.cfg.XrayJSON = json
		for name, w := range map[string]*httptest.ResponseRecorder{
			"GET":       fetch(t, sub, "Happ/3.4.1"),
			"HEAD":      fetchAs(t, sub, http.MethodHead, "/"+testToken, "Happ/3.4.1"),
			"stub":      fetch(t, sub, "Happ/3.4.1 turned-away"),
			"the links": fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format=uri", "Happ/3.4.1"),
		} {
			if w.Code != http.StatusOK || auth(w) != [2]string{"auto", "auto"} {
				t.Errorf("Xray configs %v, %s: %d %v", json, name, w.Code, w.Header())
			}
		}
		for _, ua := range []string{"INCY/2.1.0", "INCY/2.1 Happ", "v2RayTun/5.1", "mihomo/1.19.31", "MikanApp/1.0"} {
			if w := fetch(t, sub, ua); w.Code != http.StatusOK || auth(w) != [2]string{} {
				t.Errorf("Xray configs %v, %s: %d %v", json, ua, w.Code, w.Header())
			}
		}
	}
	sub.cfg.Headers = []apps.Header{{Name: "socks-auth-mode", Value: "disable"}}
	if w := fetch(t, sub, "Happ/3.4.1"); auth(w) != [2]string{"disable", "auto"} || len(w.Header().Values("socks-auth-mode")) != 1 {
		t.Errorf("the admin's own mode: %v", w.Header())
	}
}

// The built-in Clash profile that sends what is Russian past the tunnel names the list of apps
// to offer to keep out of the VPN, to any app: ClashFest and the Mikan app read it. A HEAD, a
// stub and the links go without it, as do an own template and the mode that sends everything
// through the VPN; the admin's own header stays over the panel's.
func TestBypassPresetGoesWithTheBuiltInProfile(t *testing.T) {
	const mikan = "mihomo Mikan/1.5.0"
	preset := func(w *httptest.ResponseRecorder) []string { return w.Header().Values(PresetHeader) }
	sub := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("stub", "turned-away", apps.Action{Respond: apps.RespondStub})}})
	for _, mode := range []routing.Mode{"", routing.RUDirect, routing.Blocked} {
		sub.cfg.Mode = mode
		for name, w := range map[string]*httptest.ResponseRecorder{
			"the Mikan app":  fetch(t, sub, mikan),
			"ClashFest":      fetch(t, sub, "mihomo/1.19.32 ClashFest/1.2.0 (xdrive; fragment)"),
			"another Clash":  fetch(t, sub, "clash-verge/v2.4.2"),
			"Stash":          fetch(t, sub, "Stash/3.1.1 Clash/1.9.0"),
			"Clash for Happ": fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format=clash", "Happ/3.4.1"),
		} {
			if w.Code != http.StatusOK || !slices.Equal(preset(w), []string{"ru"}) || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/yaml") {
				t.Errorf("%q, %s: %d %v", mode, name, w.Code, w.Header())
			}
		}
		for name, w := range map[string]*httptest.ResponseRecorder{
			"HEAD":     fetchAs(t, sub, http.MethodHead, "/"+testToken, mikan),
			"stub":     fetch(t, sub, mikan+" turned-away"),
			"links":    fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format=uri", mikan),
			"sing-box": fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format=singbox", "SFA/1.12.4"),
			"Xray":     fetchAs(t, sub, http.MethodGet, "/"+testToken+"?format=xray", "Happ/3.4.1"),
		} {
			if w.Code != http.StatusOK || len(preset(w)) != 0 {
				t.Errorf("%q, %s: %d %v", mode, name, w.Code, w.Header())
			}
		}
	}

	// Everything through the VPN: nothing to recommend, unless the admin sends the Russian apps
	// and sites past the tunnel by hand.
	sub.cfg.Mode = routing.All
	if w := fetch(t, sub, mikan); w.Code != http.StatusOK || len(preset(w)) != 0 {
		t.Errorf("everything through the VPN: %d %v", w.Code, w.Header())
	}
	sub.cfg.Routes = routing.Routes{Direct: []string{"ru"}}
	if w := fetch(t, sub, mikan); w.Code != http.StatusOK || !slices.Equal(preset(w), []string{"ru"}) {
		t.Errorf("the Russian apps past the tunnel: %d %v", w.Code, w.Header())
	}

	// An own template routes its own way; a simple one is the built-in profile of its routing.
	sub.cfg.Mode, sub.cfg.Routes = routing.RUDirect, routing.Routes{}
	sub.cfg.Templates = []model.Template{{ID: 1, Core: model.CoreMihomo, Default: true, Body: ownClash}}
	if w := fetch(t, sub, mikan); w.Code != http.StatusOK || len(preset(w)) != 0 || !strings.Contains(w.Body.String(), "mine.example") {
		t.Errorf("an own template: %d %v", w.Code, w.Header())
	}
	sub.cfg.Templates = []model.Template{{ID: 9, Core: model.CoreMihomo, Simple: true, Default: true}}
	sub.cfg.Routings = map[int64]Routing{9: {Mode: routing.All}}
	if w := fetch(t, sub, mikan); w.Code != http.StatusOK || len(preset(w)) != 0 {
		t.Errorf("a simple template that sends everything through the VPN: %d %v", w.Code, w.Header())
	}
	sub.cfg.Mode, sub.cfg.Routings = routing.All, map[int64]Routing{9: {Mode: routing.Blocked}}
	if w := fetch(t, sub, mikan); w.Code != http.StatusOK || !slices.Equal(preset(w), []string{"ru"}) {
		t.Errorf("a simple template that sends the Russian past the tunnel: %d %v", w.Code, w.Header())
	}

	// The admin's own header and a response rule's go over the panel's, "none" among them.
	sub.cfg.Templates, sub.cfg.Mode = nil, routing.RUDirect
	sub.cfg.Headers = []apps.Header{{Name: "x-bypass-preset", Value: "none"}}
	if w := fetch(t, sub, mikan); !slices.Equal(preset(w), []string{"none"}) || w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("the admin's own: %v", w.Header())
	}
	ruled := newSub(t, apps.Policy{NoBuiltin: true, Rules: []apps.Rule{rule("iran", "mikan", apps.Action{Headers: []apps.Header{{Name: PresetHeader, Value: "ir"}}})}})
	ruled.cfg.Headers = sub.cfg.Headers
	if w := fetch(t, ruled, mikan); !slices.Equal(preset(w), []string{"ir"}) {
		t.Errorf("a response rule's: %v", w.Header())
	}
}

// Config.Profile hands the renderers every setting of the profile; only the app is the
// Clash profile's to set.
func TestConfigProfile(t *testing.T) {
	cfg := Config{Nodes: []model.Node{{ID: 1}}, Direct: []string{"203.0.113.7"}, Rules: []routing.Rule{{}},
		Routes: routing.Routes{Services: map[string]string{"youtube": routing.TargetVPN}}, Lang: "ru",
		Sections: []model.Section{{ID: 3, Name: "Быстрые"}}}
	p := reflect.ValueOf(cfg.Profile([]model.Proxy{{Name: "NL"}}))
	for i := range p.NumField() {
		if name := p.Type().Field(i).Name; name != "App" && p.Field(i).IsZero() {
			t.Errorf("%s is not set", name)
		}
	}
}

// The names of hosts get the user's values, {devices} too, counted once; with no host name
// that has a variable the devices are not counted at all.
func TestHostNamesFilled(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	sub.cfg.Binding, sub.bound = true, 2
	w := fetch(t, sub, "clash.meta/1.19.32")
	if w.Code != http.StatusOK || sub.boundCalls != 0 {
		t.Fatalf("no host names: %d, %d counts", w.Code, sub.boundCalls)
	}
	sub.hosts = []model.Host{{}, {Name: "{name} · {devices}"}}
	w = fetch(t, sub, "clash.meta/1.19.32")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "u · 2") || sub.boundCalls != 1 {
		t.Fatalf("host name not filled (%d counts):\n%s", sub.boundCalls, w.Body.String())
	}
}
