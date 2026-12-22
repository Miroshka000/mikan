package uiserve

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/server"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The bundle the installation subs runs with and its files.
const (
	testIID    = "subs"
	testBundle = "sha256:9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a9a"
	page       = "<!doctype html><script type=module src=./assets/app.js></script>"
	script     = "export const pages = 1"
)

// world is a panel with the pages of one running installation, and what the tests change of it.
type world struct {
	t        *testing.T
	installs *fakeInstalls
	bundles  *fakeBundles
	keys     *fakeKeys
	origins  *fakeOrigins
	now      time.Time
	log      bytes.Buffer
	pages    *Pages
	panel    *server.Server
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, installs: &fakeInstalls{Installs: v3authtest.NewInstalls()}, bundles: &fakeBundles{t: t, dir: t.TempDir(), files: map[string]v3store.UIFile{}},
		keys: &fakeKeys{}, origins: &fakeOrigins{}, now: time.Unix(1_800_000_000, 0)}
	for path, file := range map[string]struct{ contentType, data string }{
		"index.html":     {"text/html; charset=utf-8", page},
		"help/faq.html":  {"text/html; charset=utf-8", "<!doctype html>faq"},
		"assets/app.js":  {"text/javascript; charset=utf-8", script},
		"assets/app.css": {"text/css; charset=utf-8", "body{}"},
		"logo.svg":       {"image/svg+xml", "<svg/>"},
		"inter.woff2":    {"font/woff2", "wOF2"},
		"data.json":      {"application/json", "{}"},
	} {
		w.bundles.add(testIID, testBundle, path, file.contentType, file.data)
	}
	w.installs.Put(v3auth.Install{IID: testIID, State: v3auth.InstallRunning, Epoch: 1, RunningDigest: "sha256:build",
		Grant: &v3auth.GrantRecord{Slot: v3auth.SlotCurrent, State: v3auth.GrantActive, Digest: "sha256:build", UIBundle: testBundle}})
	w.pages = w.restart()
	t.Cleanup(w.bundles.allClosed)
	nobody := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	w.panel = server.New(nobody, nobody)
	w.panel.SetPaths(settings.Paths{Admin: "secret-admin", Sub: "secret-sub"})
	w.panel.SetAddonPages(w.pages)
	return w
}

// restart is the pages as a panel started anew has them: nothing of the memory of those before.
func (w *world) restart() *Pages {
	return New(Deps{Installs: w.installs, Bundles: w.bundles, Keys: w.keys, Origins: w.origins,
		Log: slog.New(slog.NewTextHandler(&w.log, nil)), Now: func() time.Time { return w.now }})
}

func (w *world) grant(change func(*v3auth.GrantRecord)) {
	w.installs.Update(testIID, func(inst *v3auth.Install) {
		g := *inst.Grant
		change(&g)
		inst.Grant = &g
	})
}

// frameURL is the address of the entry of iid's bundle for an admin panel open at host.
func (w *world) frameURL(iid, bundle, host string) string {
	w.t.Helper()
	url, err := w.pages.FrameURL(context.Background(), iid, bundle, host)
	if err != nil {
		w.t.Fatal(err)
	}
	return url
}

// file is the address of a file of the installation's bundle on the fallback path.
func (w *world) file(path string) string {
	w.t.Helper()
	return strings.TrimSuffix(w.frameURL(testIID, testBundle, "203.0.113.7:2053"), "index.html") + path
}

// send asks the panel for path as a browser does that puts the answer to dest, "" for a client
// that says nothing of it: the admin panel opens a frame, and what else a page asks for comes
// from the opaque origin its sandbox gives it. more are headers besides, a name and a value each.
func (w *world) send(method, path, dest string, more ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	switch dest {
	case "":
	case "iframe", "document":
		r.Header.Set("Sec-Fetch-Dest", dest)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	default:
		r.Header.Set("Sec-Fetch-Dest", dest)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
	}
	for i := 0; i+1 < len(more); i += 2 {
		r.Header.Set(more[i], more[i+1])
	}
	rec := httptest.NewRecorder()
	w.panel.ServeHTTP(rec, r)
	return rec
}

func (w *world) get(path, dest string, more ...string) *httptest.ResponseRecorder {
	return w.send(http.MethodGet, path, dest, more...)
}

// unknown fails the test unless got is the panel's answer to any path it does not know, by its
// status, body and headers.
func (w *world) unknown(what string, got *httptest.ResponseRecorder) {
	w.t.Helper()
	want := w.get("/anything", "")
	if got.Code != want.Code || got.Body.String() != want.Body.String() || flat(got.Header()) != flat(want.Header()) {
		w.t.Errorf("%s: %d %q\n%s\nwant the answer of any unknown path", what, got.Code, got.Body, flat(got.Header()))
	}
}

// flat is a header as text, a line a value, in the order of the names.
func flat(h http.Header) string {
	var b strings.Builder
	_ = h.Write(&b)
	return b.String()
}

func sha256Hex(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// fakeInstalls are the installations, which count what they are asked.
type fakeInstalls struct {
	*v3authtest.Installs
	asked int
}

func (s *fakeInstalls) InstallByIID(ctx context.Context, iid string) (v3auth.Install, error) {
	s.asked++
	return s.Installs.InstallByIID(ctx, iid)
}

// fakeBundles is the store of the bundles with the files of the tests on disk.
type fakeBundles struct {
	t      *testing.T
	dir    string
	files  map[string]v3store.UIFile // by iid, bundle and path, each without its File
	opened []*os.File
	err    error
	asked  int
}

func (b *fakeBundles) add(iid, bundle, path, contentType, data string) {
	b.t.Helper()
	sum := sha256Hex(data)
	if err := os.WriteFile(filepath.Join(b.dir, sum), []byte(data), 0o600); err != nil {
		b.t.Fatal(err)
	}
	b.files[iid+"|"+bundle+"|"+path] = v3store.UIFile{ContentType: contentType, SHA256: sum}
}

// allClosed fails the test over a file that was opened for a request and stayed open after it.
func (b *fakeBundles) allClosed() {
	for _, f := range b.opened {
		if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
			b.t.Errorf("%s stayed open", f.Name())
		}
	}
}

func (b *fakeBundles) File(_ context.Context, iid, bundle, path string) (v3store.UIFile, error) {
	b.asked++
	if b.err != nil {
		return v3store.UIFile{}, b.err
	}
	file, ok := b.files[iid+"|"+bundle+"|"+path]
	if !ok {
		return v3store.UIFile{}, v3auth.ErrNotFound
	}
	f, err := os.Open(filepath.Join(b.dir, file.SHA256))
	if err != nil {
		return v3store.UIFile{}, err
	}
	file.File, b.opened = f, append(b.opened, f)
	return file, nil
}

// fakeKeys is the settings' table: the first value of a key stays (GetOrCreateSetting).
type fakeKeys struct {
	mu    sync.Mutex
	value string
	err   error
	asked int
}

func (k *fakeKeys) GetOrCreateSetting(_ context.Context, arg db.GetOrCreateSettingParams) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked++
	if k.err != nil {
		return "", k.err
	}
	if k.value == "" {
		k.value = arg.Value
	}
	return k.value, nil
}

type fakeOrigins struct{ addons, panel string }

func (o *fakeOrigins) AddonsDomain() string { return o.addons }
func (o *fakeOrigins) PanelDomain() string  { return o.panel }
