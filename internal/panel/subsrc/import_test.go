package subsrc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subpage"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/serve"

	"golang.org/x/net/html"
)

const importBase = "https://vpn.example.com:2096/sub"

// importEnv is a panel with one subscription whose apps are asked for at the import page.
type importEnv struct {
	t   *testing.T
	st  *store.Store
	u   db.User
	cfg Config
	h   *Handler
}

func newImportEnv(t *testing.T) *importEnv {
	t.Helper()
	e := &importEnv{t: t, st: openStore(t), cfg: Config{Config: serve.Config{SubBase: importBase, Brand: "Мой VPN", Lang: "ru"}, LogDays: 14}}
	e.u = newUser(t, e.st, 1)
	e.h = NewHandler(e.st, func(context.Context) (Config, error) { return e.cfg, nil }, nil, time.Now, nil, false)
	e.h.SetPages(subpage.NewService(e.st.Q))
	return e
}

func (e *importEnv) get(target string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

func (e *importEnv) open(app string) *httptest.ResponseRecorder {
	return e.get("/" + e.u.SubToken + "?import=" + url.QueryEscape(app))
}

// opened is the import page as a browser reads it.
type opened struct {
	link, page string // where the button and the link to the subscription page lead
	text       string // what is read on it
	scripts    []string
	nonces     []string // of the scripts and the styles
	external   []string // the addresses the page would load something from
}

func readImport(t *testing.T, w *httptest.ResponseRecorder) opened {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	doc, err := html.Parse(strings.NewReader(w.Body.String()))
	if err != nil {
		t.Fatal(err)
	}
	var out opened
	for n := range doc.Descendants() {
		out.add(n)
	}
	return out
}

func (o *opened) add(n *html.Node) {
	if n.Type == html.TextNode && n.Parent.Data != "script" && n.Parent.Data != "style" {
		o.text += n.Data
	}
	if n.Type != html.ElementNode {
		return
	}
	at := map[string]string{}
	for _, a := range n.Attr {
		at[a.Key] = a.Val
	}
	if at["src"] != "" || n.Data == "link" {
		o.external = append(o.external, at["src"]+at["href"])
	}
	switch {
	case n.Data == "script":
		o.scripts = append(o.scripts, n.FirstChild.Data)
		o.nonces = append(o.nonces, at["nonce"])
	case n.Data == "style":
		o.nonces = append(o.nonces, at["nonce"])
	case n.Data == "a" && at["id"] == "open":
		o.link = at["href"]
	case n.Data == "a":
		o.page = at["href"]
	}
}

// Every built-in app opens by its own link with the subscription's address and the brand.
func TestImportOpensEveryPreset(t *testing.T) {
	e := newImportEnv(t)
	address := importBase + "/" + e.u.SubToken
	enc := "https%3A%2F%2Fvpn.example.com%3A2096%2Fsub%2F" + e.u.SubToken
	name := "%D0%9C%D0%BE%D0%B9%20VPN"
	want := map[string]string{
		"mikan":      "mikan://install-config?url=" + enc + "&name=" + name,
		"kabosu":     "kabosu://install-config?url=" + enc + "&name=" + name,
		"koala":      "koala-clash://install-config?url=" + enc + "&name=" + name,
		"clashfest":  "clashfest://install-config?url=" + enc + "&name=" + name,
		"slothclash": "slothclash://install-config?url=" + enc + "&name=" + name,
		"verge":      "clash://install-config?url=" + enc + "&name=" + name,
		"happ":       "happ://add/" + address,
		"incy":       "incy://add/" + address,
		"v2raytun":   "v2raytun://import/" + address,
		"streisand":  "streisand://import/" + address + "#" + name,
		"hiddify":    "hiddify://import/" + address + "#" + name,
		"smproxy":    "smproxy://add?url=" + enc,
	}
	catalog := subpage.Presets()
	for _, list := range [][]subpage.CatalogApp{catalog.IOS, catalog.Android, catalog.Windows, catalog.MacOS, catalog.Linux} {
		for _, app := range list {
			if want[app.ID] == "" {
				t.Errorf("the test knows no link of %s", app.ID)
			}
		}
	}
	for id, link := range want {
		got := readImport(t, e.open(id))
		if got.link != link || got.page != address {
			t.Errorf("%s: %q and %q, want %q and %q", id, got.link, got.page, link, address)
		}
	}
}

// An unknown app, one the page hides or the admin blocked and an own app of the admin's are
// answered as a subscription that is not there: the same status, headers and body.
func TestImportRefusalsLookLikeNoSubscription(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	page := subpage.Default()
	for _, list := range []*subpage.PageAppList{&page.Apps.IOS, &page.Apps.Android, &page.Apps.MacOS} {
		list.Hidden = []string{"incy"}
	}
	page.Apps.IOS.Hidden = append(page.Apps.IOS.Hidden, "happ") // Android and macOS still show it
	set := settings.New(e.st.Q)
	if err := settings.Set(ctx, set, settings.KeySubPage, page); err != nil {
		t.Fatal(err)
	}
	own := subpage.AppsConfig{Own: []subpage.OwnApp{{ID: "own-a1", Name: "Своё", Family: "other", Link: "https://acme.dev/?u={url_enc}", Platforms: map[string]subpage.OwnPlatform{"ios": {}}}}}
	if err := settings.Set(ctx, set, settings.KeySubApps, own); err != nil {
		t.Fatal(err)
	}
	var err error
	if e.cfg.Responses, err = apps.NewResponder(apps.Policy{Blocked: []string{"streisand"}}); err != nil {
		t.Fatal(err)
	}
	none := e.get("/" + strings.Repeat("Z", 24))
	if none.Code != http.StatusNotFound {
		t.Fatalf("an unknown token: %d", none.Code)
	}
	same := func(what string, w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != none.Code || w.Body.String() != none.Body.String() || !reflect.DeepEqual(w.Header(), none.Header()) {
			t.Errorf("%s: %d %v %s", what, w.Code, w.Header(), w.Body)
		}
	}
	for _, app := range []string{"", "nope", "Happ", "incy", "streisand", "own-a1", "happ/", `"><script>`} {
		same(app, e.open(app))
	}
	same("an unknown token", e.get("/"+strings.Repeat("Z", 24)+"?import=happ"))
	same("a short token", e.get("/abc?import=happ"))
	if w := e.open("happ"); w.Code != http.StatusOK {
		t.Errorf("an app hidden on one platform alone: %d", w.Code)
	}
}

// The apps are those of the page of the subscriber's own group.
func TestImportTakesTheGroupsPage(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	g, err := e.st.Q.CreateGroup(ctx, db.CreateGroupParams{Name: "g", Color: "gray", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	page := subpage.Default()
	page.Apps.IOS.Hidden = []string{"streisand"} // it is on no other platform
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if err := domain.SetGroupPage(ctx, e.st.Q, g.ID, string(raw)); err != nil {
		t.Fatal(err)
	}
	e.cfg.Appearance = map[int64]domain.GroupAppearance{g.ID: {Page: true}}
	if w := e.open("streisand"); w.Code != http.StatusOK {
		t.Fatalf("outside the group: %d", w.Code)
	}
	if err := e.st.Q.SetUserGroup(ctx, db.SetUserGroupParams{UserID: e.u.ID, GroupID: g.ID}); err != nil {
		t.Fatal(err)
	}
	if w := e.open("streisand"); w.Code != http.StatusNotFound {
		t.Fatalf("in the group that hides it: %d", w.Code)
	}
}

// Whatever the subscription and the brand are named, the page is the same page with the names
// in its text: no element, attribute or script of theirs.
func TestImportEscapesTheNames(t *testing.T) {
	e := newImportEnv(t)
	const evil = `"'></p></script><script>alert(1)</script><img src=x onerror=alert(1)>{{.Nonce}} javascript:alert(1)`
	if _, err := e.st.DB.ExecContext(context.Background(), "UPDATE users SET name = $1 WHERE id = $2", evil, e.u.ID); err != nil {
		t.Fatal(err)
	}
	e.cfg.Brand = evil
	for _, id := range []string{"happ", "streisand", "mikan"} {
		w := e.open(id)
		got := readImport(t, w)
		if len(got.scripts) != 1 || strings.Contains(got.scripts[0], "alert") || len(got.external) != 0 {
			t.Fatalf("%s: scripts %q, external %q", id, got.scripts, got.external)
		}
		if strings.Count(got.text, evil) != 2 { // the brand and the subscription's name
			t.Errorf("%s: the names are not read as they are: %s", id, got.text)
		}
		if !strings.HasPrefix(got.link, id+"://") || strings.ContainsAny(got.link, "\"'<> ") {
			t.Errorf("%s: %q", id, got.link)
		}
	}
}

// The page is kept nowhere, tells its address to nobody and runs its own script alone, by a
// nonce that is new every time.
func TestImportHeaders(t *testing.T) {
	e := newImportEnv(t)
	seen := map[string]bool{}
	for range 2 {
		w := e.open("happ")
		got := readImport(t, w)
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" ||
			w.Header().Get("Content-Type") != "text/html; charset=utf-8" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%v", w.Header())
		}
		if len(got.nonces) != 2 || got.nonces[0] == "" || got.nonces[0] != got.nonces[1] || seen[got.nonces[0]] {
			t.Fatalf("nonces %q after %v", got.nonces, seen)
		}
		nonce := got.nonces[0]
		seen[nonce] = true
		want := "default-src 'none'; script-src 'nonce-" + nonce + "'; style-src 'nonce-" + nonce + "'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
		if csp := w.Header().Get("Content-Security-Policy"); csp != want {
			t.Fatalf("policy %q", csp)
		}
		if len(got.external) != 0 {
			t.Fatalf("the page loads %q", got.external)
		}
	}
}

// With the address hidden by a crypt link Happ is opened by it alone; another app by its own.
func TestImportOpensHappsCryptLink(t *testing.T) {
	e := newImportEnv(t)
	e.cfg.HappCrypt = HappCryptLocal
	want, err := e.h.HappLink(context.Background(), e.u)
	if err != nil {
		t.Fatal(err)
	}
	if got := readImport(t, e.open("happ")); got.link != want || !strings.HasPrefix(want, "happ://crypt5/") {
		t.Errorf("%q, want %q", got.link, want)
	}
	if got := readImport(t, e.open("incy")); got.link != "incy://add/"+importBase+"/"+e.u.SubToken {
		t.Errorf("incy: %q", got.link)
	}
	// No crypt link is no page: the plain one would show the address.
	e.cfg.HappCrypt = "unknown"
	if w := e.open("happ"); w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "happ://") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// A panel without an address of its own opens the app with the address it was asked at.
func TestImportTakesTheAskedAddress(t *testing.T) {
	e := newImportEnv(t)
	e.cfg.SubBase = ""
	want := "https://example.com/" + e.u.SubToken // httptest's host
	if got := readImport(t, e.open("happ")); got.link != "happ://add/"+want || got.page != want {
		t.Errorf("%q %q", got.link, got.page)
	}
}

func TestImportLanguage(t *testing.T) {
	e := newImportEnv(t)
	for _, c := range []struct{ panel, browser, want string }{
		{"ru", "en-US", "ru"}, {"en", "ru-RU", "en"}, {"", "en-US, RU;q=0.5", "ru"}, {"", "de", "en"}, {"", "", "en"},
	} {
		e.cfg.Lang = c.panel
		w := e.get("/"+e.u.SubToken+"?import=happ", "Accept-Language", c.browser)
		words := map[string]string{"ru": "Открыть в Happ", "en": "Open in Happ"}[c.want]
		if body := w.Body.String(); !strings.Contains(body, `<html lang="`+c.want+`">`) || !strings.Contains(body, words) {
			t.Errorf("%+v: %s", c, body)
		}
	}
}

// seatless is a Binder no import may ask for anything.
type seatless struct {
	Binder
	t *testing.T
}

func (s seatless) Bind(context.Context, db.User, domain.DeviceInfo, bool) (db.Slot, error) {
	s.t.Error("the import page took a device's place")
	return db.Slot{}, domain.ErrDeviceLimit
}

// The page is no fetch of the subscription, even asked by an app that sends its device's id:
// no place of a device, no fetch for the block detector, no line of the request log.
func TestImportIsNoFetch(t *testing.T) {
	e := newImportEnv(t)
	e.cfg.Binding = true
	e.h.devices = seatless{t: t}
	if w := e.get("/"+e.u.SubToken+"?import=happ&format=clash", "User-Agent", "Happ/3.4.1", "X-Hwid", "device-1"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "happ://add/") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	ctx := context.Background()
	if rows, err := e.st.Q.ListSubLog(ctx, db.ListSubLogParams{UserID: e.u.ID, Limit: 10}); err != nil || len(rows) != 0 {
		t.Errorf("the request log: %v %+v", err, rows)
	}
	var fetches int
	if err := e.st.DB.QueryRowContext(ctx, "SELECT count(*) FROM sub_fetches").Scan(&fetches); err != nil || fetches != 0 {
		t.Errorf("fetches: %v %d", err, fetches)
	}
}

// Without ?import the subscription is answered as before, by serve.Handler, whatever else the
// query holds.
func TestWithoutImportTheSubscriptionIsAsItWas(t *testing.T) {
	e := newImportEnv(t)
	e.cfg.Binding = true // binder gives the keys then: the user has none of its own
	now := time.Unix(1_800_000_000, 0)
	e.h = NewHandler(e.st, func(context.Context) (Config, error) { return e.cfg, nil }, nil, func() time.Time { return now }, &binder{}, false)
	for _, query := range []string{"", "?", "?format=clash", "?Import=happ", "?imports=happ", "?x=import"} {
		for _, agent := range []string{"Happ/3.4.1", "clash-verge/v2.0.0"} {
			ask := func(serveIt http.HandlerFunc) string {
				r := httptest.NewRequest(http.MethodGet, "/"+e.u.SubToken+query, nil)
				r.Header.Set("User-Agent", agent)
				w := httptest.NewRecorder()
				serveIt(w, r)
				return fmt.Sprint(w.Code, w.Header(), w.Body)
			}
			got := ask(e.h.ServeHTTP)
			want := ask(func(w http.ResponseWriter, r *http.Request) { e.h.profiles.Serve(w, r, e.u.SubToken) })
			if got != want || !strings.HasPrefix(got, "200 ") || strings.Contains(got, "<html") {
				t.Errorf("%q for %s:\n%s\nwant\n%s", query, agent, got, want)
			}
		}
	}
}
