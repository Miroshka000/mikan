package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/config"
	"mikan/internal/release"
)

// releases is a server of files as GitHub serves a release's, each release under a folder of its
// own.
type releases struct {
	*httptest.Server
	mu    sync.Mutex
	files map[string][]byte
	asked map[string]int
}

func newReleases(t *testing.T) *releases {
	t.Helper()
	r := &releases{files: map[string][]byte{}, asked: map[string]int{}}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		b, ok := r.files[req.URL.Path]
		r.asked[req.URL.Path]++
		r.mu.Unlock()
		if !ok {
			http.NotFound(w, req)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(r.Close)
	return r
}

// publish puts the files of a release under folder, such as /source/, in place of what was there.
func (r *releases) publish(folder string, of v3trusttest.Release) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name := range r.files {
		if strings.HasPrefix(name, folder) {
			delete(r.files, name)
		}
	}
	for name, b := range of.Files() {
		r.files[folder+name] = b
	}
}

func (r *releases) requests(path string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.asked[path]
}

// site is where a release of folder is, by its own keys.
func (r *releases) site(folder string, of v3trusttest.Release) v3index.Site {
	return v3index.Site{URL: r.URL + folder + v3trust.RootFile, Origin: of.Origin()}
}

// v3Lab is the lab of the sources with addons v3 on: the catalog, the registry and a source of
// protocol 3 beside those of protocol 2.
type v3Lab struct {
	*srcLab
	at *releases
}

func newV3Lab(t *testing.T) *v3Lab {
	t.Helper()
	at, now := newReleases(t), time.Now()
	at.publish("/catalog/", v3trusttest.Catalog(now))
	at.publish("/registry/", v3trusttest.Registry(now))
	at.publish("/source/", v3trusttest.Source(now))
	l := newSrcLab(t, func(o *Options) {
		o.AddonsV3 = true
		o.AddonsV3Catalog = at.site("/catalog/", v3trusttest.Catalog(now))
		o.AddonsV3Registry = at.site("/registry/", v3trusttest.Registry(now))
	})
	return &v3Lab{l, at}
}

func (l *v3Lab) sourceURL() string { return l.at.URL + "/source/" + v3trust.RootFile }

// sourceV3 is one source of the admin's page with what the views of protocol 2 do not look at.
func (l *v3Lab) source() (s struct {
	ID             int64
	URL            string
	Title          string
	Format         int
	Signed         bool
	Fingerprint    string
	NewFingerprint string `json:"new_fingerprint"`
	Error          string
	Entries        int
	Installed      []string
}) {
	l.t.Helper()
	var v struct{ Sources []json.RawMessage }
	if err := json.Unmarshal(l.call(http.MethodGet, "/addon-sources", nil, http.StatusOK), &v); err != nil || len(v.Sources) != 1 {
		l.t.Fatalf("%d sources, %v", len(v.Sources), err)
	}
	if err := json.Unmarshal(v.Sources[0], &s); err != nil {
		l.t.Fatal(err)
	}
	return s
}

// The panel with addons v3 on reads the releases of the catalog, the registry and a source the
// admin adds, keeps them in its data directory and finds a version of each. Without a network it
// goes on with what it has, after a restart too.
func TestAddonIndex(t *testing.T) {
	l := newV3Lab(t)
	l.call(http.MethodPost, "/addon-sources", map[string]any{"url": l.sourceURL()}, http.StatusCreated)
	ctx, stop := context.WithCancel(t.Context())
	told := make(chan struct{}, 3)
	l.h.p.addonIndex.OnChange(func() { told <- struct{}{} })
	var workers sync.WaitGroup
	for _, run := range l.h.p.addonV3Workers { // as Panel.Run starts them
		workers.Go(func() { run(ctx) })
	}
	for places := 0; places < 3; { // each is told of as it comes
		select {
		case <-told:
		case <-time.After(30 * time.Second):
			t.Fatalf("the worker has read %d places", places)
		}
		indexes, err := l.h.p.addonIndex.AtHand(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		places = 0
		for _, x := range indexes {
			if x.Root != nil { // read, and no stand-in for one that was not (v3trust.Unread)
				places++
			}
		}
	}
	stop()
	workers.Wait()

	source := v3index.Place{Kind: "source", SourceID: l.source().ID}
	l.at.Close()
	restarted := v3index.New(v3index.Options{Catalog: l.at.site("/catalog/", v3trusttest.Catalog(l.h.now)), Registry: l.at.site("/registry/", v3trusttest.Registry(l.h.now)),
		Net: l.h.p.Addons, Rows: l.h.st.Q, Dir: filepath.Join(l.dir, addonIndexDir), Log: l.h.p.log, Now: l.h.clock})
	entries, f, err := restarted.List(t.Context())
	if err != nil || len(entries) != 6 {
		t.Fatalf("listed %d addons, %v", len(entries), err)
	}
	for _, at := range []v3index.Place{{Kind: "catalog"}, {Kind: "registry"}, source} {
		if got := f.Of(at); got.State != v3index.StateFresh {
			t.Errorf("%s: %+v", at.Kind, got)
		}
	}
}

// Where addons v3 are off nothing of theirs is read: a source that publishes both protocols is one
// of protocol 2, as before, and no request goes to its index of protocol 3.
func TestAddonIndexWaitsForAddonsV3(t *testing.T) {
	l := newSrcLab(t)
	if l.h.p.addonIndex != nil || len(l.h.p.addonV3Workers) > 0 || l.h.p.addonUI == nil {
		t.Fatal("the index of addons v3 is wired")
	}
	at := newReleases(t)
	at.publish("/both/", v3trusttest.Source(time.Now()))
	doc, _ := json.Marshal(l.catalogDoc(srcEntry("hello", "1.0.0", "b", "generic")))
	at.mu.Lock()
	at.files["/both/index.json"] = doc
	at.mu.Unlock()
	l.call(http.MethodPost, "/addon-sources", map[string]any{"url": at.URL + "/both/index.json"}, http.StatusCreated)
	l.call(http.MethodPost, "/addon-sources/1/refresh", nil, http.StatusOK)
	v3 := &v3Lab{l, at}
	if s := v3.source(); s.Format != addons.FormatV2 || s.Signed || s.Entries != 1 || s.Error != "" {
		t.Errorf("the source: %+v", s)
	}
	// Addons v3 may have been on before: the source is shown by what the panel reads of it now.
	key := v3trusttest.KeyText(v3trusttest.Key("source"))
	for _, c := range []struct {
		key               string // of its file of protocol 2
		fingerprint, code string
	}{{"", v3trusttest.Fingerprint(v3trusttest.Key("source")), "source_unreachable"}, {release.CatalogKey, addons.Fingerprint(release.CatalogKey), "source_key_changed"}} {
		if _, err := l.h.st.DB.Exec("UPDATE addon_sources SET format = 3, key_v3 = $1, key = $2, error = 'source_unreachable'", key, c.key); err != nil {
			t.Fatal(err)
		}
		l.call(http.MethodPost, "/addon-sources/1/refresh", nil, http.StatusOK)
		if s := v3.source(); s.Format != addons.FormatV3 || !s.Signed || s.Entries != 0 || s.Fingerprint != c.fingerprint || s.Error != c.code {
			t.Errorf("a source of before, its key of protocol 2 %q: %+v", c.key, s)
		}
	}
	if n := at.requests("/both/index.v3.json"); n != 0 {
		t.Errorf("its index of protocol 3 was asked for %d times", n)
	}
}

// A source of protocol 3 from the admin's page: added by the address of any of its files, its key
// pinned and shown, held to it, and removed once nothing is installed from it.
func TestAddonSourceV3(t *testing.T) {
	l := newV3Lab(t)
	key := v3trusttest.Key("source")
	l.call(http.MethodPost, "/addon-sources", map[string]any{"url": l.sourceURL(), "key": v3trusttest.KeyText(v3trusttest.Key("somebody"))},
		http.StatusUnprocessableEntity, "source_key_changed", "body.key")
	l.call(http.MethodPost, "/addon-sources", map[string]any{"url": l.sourceURL(), "key": "ed25519:AAAA"}, http.StatusUnprocessableEntity, "source_key_invalid", "body.key")
	l.call(http.MethodPost, "/addon-sources", map[string]any{"url": l.at.URL + "/source/mikan-addon.json", "key": v3trusttest.KeyText(key)}, http.StatusCreated)
	s := l.source()
	if s.Format != addons.FormatV3 || !s.Signed || s.Fingerprint != v3trusttest.Fingerprint(key) || s.Entries != 2 || s.Error != "" || s.URL != l.sourceURL() || s.Title != "127.0.0.1" {
		t.Errorf("the source: %+v", s)
	}
	for _, url := range []string{l.sourceURL(), l.at.URL + "/source/index.json"} {
		l.call(http.MethodPost, "/addon-sources", map[string]any{"url": url}, http.StatusUnprocessableEntity, "source_exists", "body.url")
	}
	row, err := l.h.st.Q.GetAddonSource(t.Context(), s.ID)
	if err != nil || row.Key != "" || row.KeyV3 != v3trusttest.KeyText(key) || row.Seq != 18 || row.AddedBy.Int64 == 0 {
		t.Errorf("the row: %+v, %v", row, err)
	}
	var audit string
	if err := l.h.st.DB.QueryRow("SELECT details FROM audit_log WHERE action = 'addon.source.add'").Scan(&audit); err != nil || !strings.Contains(audit, v3trusttest.Fingerprint(key)) || !strings.Contains(audit, "solo/tools") {
		t.Errorf("the journal: %s, %v", audit, err)
	}
	// Nothing of it is an entry of protocol 2.
	for _, e := range l.market().Catalog {
		if e.Origin != nil {
			t.Errorf("in the marketplace of protocol 2: %+v", e)
		}
	}

	next := v3trusttest.Source(l.h.now)
	next.Key = v3trusttest.Key("source 2")
	l.at.publish("/source/", next)
	id := "/addon-sources/" + itoa(s.ID)
	l.call(http.MethodPost, id+"/refresh", nil, http.StatusOK)
	s = l.source()
	if s.Error != "source_key_changed" || s.NewFingerprint != v3trusttest.Fingerprint(next.Key) || s.Entries != 0 {
		t.Errorf("after its key changed: %+v", s)
	}
	l.call(http.MethodPost, id+"/refresh?accept="+strings.ReplaceAll(v3trusttest.Fingerprint(key), "+", "%2B"), nil, http.StatusOK)
	if got := l.source(); got.Error != "source_key_changed" {
		t.Errorf("the fingerprint of the old key took the new one: %+v", got)
	}
	// An index that is not read gives no key: the admin is told why, and the new one still waits for them.
	overlong := next
	overlong.Expires = l.h.now.AddDate(1, 0, 0)
	l.at.publish("/source/", overlong)
	accept := id + "/refresh?accept=" + strings.ReplaceAll(s.NewFingerprint, "+", "%2B")
	l.call(http.MethodPost, accept, nil, http.StatusBadGateway, "source_term_invalid")
	if got := l.source(); got.Error != "source_term_invalid" || got.NewFingerprint != s.NewFingerprint || got.Fingerprint != s.Fingerprint || got.Entries != 0 {
		t.Errorf("after the new key was not taken: %+v", got)
	}
	l.at.publish("/source/", next)
	l.call(http.MethodPost, accept, nil, http.StatusOK)
	if got := l.source(); got.Error != "" || got.Fingerprint != s.NewFingerprint || got.Entries != 2 {
		t.Errorf("after the admin took the new key: %+v", got)
	}
	var audited int
	if err := l.h.st.DB.QueryRow("SELECT count(*) FROM audit_log WHERE action = 'addon.source.key'").Scan(&audited); err != nil || audited != 1 {
		t.Errorf("the new key is in the journal %d times, %v", audited, err)
	}

	l.installFrom(s.ID, "tools")
	if got := l.source(); len(got.Installed) != 1 || got.Installed[0] != "tools" {
		t.Errorf("installed from it: %v", got.Installed)
	}
	l.call(http.MethodDelete, id, nil, http.StatusConflict, "source_in_use", "tools")
	if _, err := l.h.st.DB.Exec("UPDATE addon_installs SET state = 'removed', removed_at = 1"); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(l.dir, addonIndexDir, "source-"+itoa(s.ID)+".json")
	if _, err := os.Stat(record); err != nil {
		t.Errorf("the record of the source: %v", err)
	}
	l.call(http.MethodDelete, id, nil, http.StatusOK)
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the record of the removed source: %v", err)
	}
}

// installFrom writes an installation of protocol 3 of the source, as an install does.
func (l *v3Lab) installFrom(source int64, iid string) {
	l.t.Helper()
	v, err := l.h.p.addonIndex.Lookup(l.t.Context(), v3trusttest.Tools, "")
	if err != nil {
		l.t.Fatal(err)
	}
	if _, err := l.h.st.DB.Exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, $4, $5, $6, 1)`,
		v.ManifestSHA256, v.Body, v.Sig, v.Ref, v.Version, v.PublisherFP); err != nil {
		l.t.Fatal(err)
	}
	if _, err := l.h.st.DB.Exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, source_id, manifest_sha256, created_at, updated_at)
		VALUES ($1, $2, $3, 'community', 3, $4, $5, 'running', 'source', $6, $7, 1, 1)`, iid, v.Ref, v.PublisherFP, v.Version, v.Digest, source, v.ManifestSHA256); err != nil {
		l.t.Fatal(err)
	}
}

// Two adds of the same source at once keep one of them, whichever of its files each names; the
// others are told it is there.
func TestAddonSourceV3AddedTwiceAtOnce(t *testing.T) {
	l := newV3Lab(t)
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Go(func() {
			file := []string{v3trust.RootFile, "index.json"}[i%2]
			resp, _ := l.h.do(http.MethodPost, l.api+"/addon-sources", map[string]any{"url": l.at.URL + "/source/" + file}, l.csrf)
			codes[i] = resp.StatusCode
		})
	}
	wg.Wait()
	created := 0
	for _, c := range codes {
		switch c {
		case http.StatusCreated:
			created++
		case http.StatusUnprocessableEntity:
		default:
			t.Fatalf("answers: %v", codes)
		}
	}
	if created != 1 {
		t.Fatalf("answers: %v", codes)
	}
	l.source() // fails unless there is one
}

// With addons v3 on a source of protocol 2 is what it was: added, offered, installed from, held to
// its key and taking a new one by its fingerprint of protocol 2.
func TestSourceOfProtocol2WithAddonsV3On(t *testing.T) {
	l := newV3Lab(t)
	author := newKey(t)
	l.publish("/index.json", l.catalogDoc(srcEntry("hello", "1.0.0", "b", "generic", "kv")), author)
	l.call(http.MethodPost, "/addon-sources", map[string]any{"url": l.url("/index.json")}, http.StatusCreated)
	s := l.source()
	if s.Format != addons.FormatV2 || !s.Signed || s.Entries != 1 || s.Error != "" || strings.Contains(s.Fingerprint, "SHA256") || s.Title != "Test author" {
		t.Errorf("the source: %+v", s)
	}
	l.call(http.MethodPost, "/marketplace/hello/install", approve("kv"), http.StatusAccepted)
	if q := l.h.p.Addons.Pending(); len(q) != 1 || q[0].ID != "hello" {
		t.Errorf("the host's requests: %+v", q)
	}
	l.call(http.MethodPost, "/addon-sources/1/refresh", nil, http.StatusOK)
	l.publish("/index.json", l.catalogDoc(srcEntry("hello", "1.1.0", "c", "generic", "kv")), newKey(t))
	l.call(http.MethodPost, "/addon-sources/1/refresh", nil, http.StatusOK)
	s = l.source()
	if s.Error != "source_key_changed" || s.NewFingerprint == "" || s.Entries != 0 {
		t.Errorf("after its key changed: %+v", s)
	}
	l.call(http.MethodPost, "/addon-sources/1/refresh?accept="+s.NewFingerprint, nil, http.StatusOK)
	if got := l.source(); got.Error != "" || got.Fingerprint != s.NewFingerprint || got.Entries != 1 || got.Format != addons.FormatV2 {
		t.Errorf("after the admin took the new key: %+v", got)
	}
}

// A source that signed its file of protocol 2 and now publishes an index of protocol 3 too, with
// the same key, goes on offering both. An unsigned one waits for the admin with its new key, and
// what it offered it offers still.
func TestSourceOfProtocol2GetsAnIndexOfProtocol3(t *testing.T) {
	for _, signed := range []bool{true, false} {
		t.Run(fmt.Sprintf("signed %t", signed), func(t *testing.T) {
			l := newV3Lab(t)
			key := v3trusttest.Key("source")
			signer := key
			if !signed {
				signer = nil
			}
			l.publish("/index.json", l.catalogDoc(srcEntry("hello", "1.0.0", "b", "generic", "kv")), signer)
			l.call(http.MethodPost, "/addon-sources", map[string]any{"url": l.url("/index.json")}, http.StatusCreated)
			l.mu.Lock()
			for name, b := range v3trusttest.Source(l.h.now).Files() {
				l.files["/"+name] = b
			}
			l.mu.Unlock()
			l.call(http.MethodPost, "/addon-sources/1/refresh", nil, http.StatusOK)
			s := l.source()
			if !signed {
				if s.Format != addons.FormatV2 || s.Signed || s.Error != "source_key_changed" || s.NewFingerprint != v3trusttest.Fingerprint(key) || s.Entries != 1 {
					t.Errorf("before the admin took the key: %+v", s)
				}
				if len(l.market().Catalog) != 2 {
					t.Error("its addon of protocol 2 is not offered")
				}
				l.call(http.MethodPost, "/addon-sources/1/refresh?accept="+strings.ReplaceAll(s.NewFingerprint, "+", "%2B"), nil, http.StatusOK)
				if s = l.source(); s.Format != addons.FormatV3 || !s.Signed || s.Error != "" || s.Entries != 2 {
					t.Errorf("after: %+v", s)
				}
				return
			}
			if s.Format != addons.FormatV3 || s.Fingerprint != v3trusttest.Fingerprint(key) || s.Error != "" || s.Entries != 3 {
				t.Errorf("the source: %+v", s)
			}
			if len(l.market().Catalog) != 2 {
				t.Error("its addon of protocol 2 is not offered")
			}
			l.call(http.MethodPost, "/marketplace/hello/install", approve("kv"), http.StatusAccepted)
		})
	}
}

// The catalog and the registry of a panel run for development are the developer's own, by their own
// keys; the build's floor of seq is not theirs. A key that is none stops the start.
func TestDevAddonSites(t *testing.T) {
	if catalog, registry, err := devAddonSites(config.Config{}); err != nil || catalog.URL != "" || registry.URL != "" {
		t.Errorf("none: %+v %+v %v", catalog, registry, err)
	}
	key := func(name string) string { return v3trusttest.KeyText(v3trusttest.Key(name)) }
	cfg := config.Config{AddonsCatalogV3: config.AddonsSite{URL: "http://127.0.0.1:1/index.v3.json", Key: key("catalog"), Publisher: key("getmikan")},
		AddonsRegistryV3: config.AddonsSite{URL: "http://127.0.0.1:2/index.v3.json", Key: key("registry")}}
	catalog, registry, err := devAddonSites(cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, c := range map[string]struct {
		site v3index.Site
		want v3trust.Origin
	}{"catalog": {catalog, v3trusttest.Catalog(now).Origin()}, "registry": {registry, v3trusttest.Registry(now).Origin()}} {
		if c.site.URL == "" || c.site.Origin.Kind != c.want.Kind || !c.site.Origin.Key.Equal(c.want.Key) || !c.site.Origin.Publisher.Equal(c.want.Publisher) || c.site.Origin.SeqFloor != 0 {
			t.Errorf("%s: %+v", name, c.site)
		}
	}
	for _, spoil := range []func(c *config.Config){
		func(c *config.Config) { c.AddonsCatalogV3.Key = release.CatalogKey }, // the 32 bytes alone
		func(c *config.Config) { c.AddonsCatalogV3.Publisher = "ed25519:" },
		func(c *config.Config) { c.AddonsRegistryV3.Key = "" },
	} {
		bad := cfg
		spoil(&bad)
		if _, _, err := devAddonSites(bad); err == nil {
			t.Errorf("taken: %+v", bad)
		}
	}
}
