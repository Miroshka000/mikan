package geo

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/safefetch"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/storetest"
)

// geoKit is a manager over a directory of its own, the bases served by httptest's 127.0.0.1,
// which its client alone takes for a public address.
type geoKit struct {
	t     *testing.T
	ctx   context.Context
	dir   string
	set   *settings.Settings
	now   time.Time
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string][]byte // path → body; nil body: 404
	hits  atomic.Int32
}

func newGeoKit(t *testing.T) *geoKit {
	k := &geoKit{t: t, ctx: context.Background(), dir: t.TempDir(), now: time.Unix(1_800_000_000, 0), files: map[string][]byte{}}
	st, err := storetest.Open(k.ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	k.set = settings.New(st.Q)
	k.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k.hits.Add(1)
		k.mu.Lock()
		body, ok := k.files[r.URL.Path]
		k.mu.Unlock()
		if !ok || body == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(k.srv.Close)
	k.serve("/geosite.dat", geositeFile(testSites...))
	k.serve("/geoip.metadb", mmdbFile(dbMeta, map[string]any{"198.51.100.0/24": "nl"}))
	return k
}

func (k *geoKit) serve(path string, body []byte) {
	k.mu.Lock()
	k.files[path] = body
	k.mu.Unlock()
}

// manager is a manager over the kit's directory that takes the kit's server for a public one.
func (k *geoKit) manager() *Manager {
	m := New(Options{Dir: k.dir, Settings: k.set, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return k.now }})
	roots := x509.NewCertPool()
	roots.AddCert(k.srv.Certificate())
	loopback := netip.MustParseAddr("127.0.0.1")
	m.fetch = safefetch.New(safefetch.Options{Allowed: func(a netip.Addr) bool { return a == loopback }, TLS: &tls.Config{RootCAs: roots}, Timeout: 5 * time.Second})
	return m
}

// configured is a manager whose bases come from the kit's server.
func (k *geoKit) configured() *Manager {
	k.t.Helper()
	m := k.manager()
	if _, err := m.Configure(k.ctx, GeoConfig{GeositeURL: k.srv.URL + "/geosite.dat", GeoIPURL: k.srv.URL + "/geoip.metadb"}); err != nil {
		k.t.Fatal(err)
	}
	return m
}

func (k *geoKit) refresh(m *Manager, kinds ...string) GeoStatus {
	k.t.Helper()
	st, err := m.Refresh(k.ctx, kinds)
	if err != nil {
		k.t.Fatal(err)
	}
	return st
}

// files are the names in the kit's directory.
func (k *geoKit) dirFiles() []string {
	k.t.Helper()
	entries, err := os.ReadDir(k.dir)
	if err != nil {
		k.t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// The panel downloads both bases, keeps each under the name of its content with what it read
// of it, and hands the nodes the file with its hash; a manager started anew over the
// directory has them in force again.
func TestRefresh(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	if m.Loaded(nodeapi.GeoSite) || m.Names(nodeapi.GeoIP) != nil {
		t.Fatal("a base before any download")
	}
	st := k.refresh(m)
	site := k.files["/geosite.dat"]
	if !st.Geosite.Loaded || st.Geosite.SHA256 != sum(site) || st.Geosite.Size != int64(len(site)) || st.Geosite.Entries != 4 ||
		st.Geosite.FetchedAt != k.now.Unix() || st.Geosite.Error != "" || !st.GeoIP.Loaded || st.GeoIP.Entries != 1 || st.Refreshing || !st.AutoUpdate {
		t.Fatalf("status %+v", st)
	}
	if want := []string{fileName(nodeapi.GeoIP, st.GeoIP.SHA256), fileName(nodeapi.GeoSite, st.Geosite.SHA256), stateName}; !slices.Equal(k.dirFiles(), want) {
		t.Fatalf("files %v, want %v", k.dirFiles(), want)
	}
	f, asset, err := m.Open(nodeapi.GeoSite)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(f)
	f.Close()
	if !bytes.Equal(got, site) || asset != (nodeapi.GeoAsset{SHA256: sum(site), Size: int64(len(site))}) {
		t.Fatalf("the file for a node: %d bytes, %+v", len(got), asset)
	}
	if !m.Known(nodeapi.GeoSite, "google@cn") || m.Known(nodeapi.GeoSite, "youtube") || !m.Known(nodeapi.GeoIP, "NL") ||
		!m.MatchSite("google", "www.google.com") || !m.MatchIP("nl", netip.MustParseAddr("198.51.100.4")) {
		t.Fatal("the bases do not answer")
	}
	again := k.manager()
	if a, ok := again.Asset(nodeapi.GeoSite); !ok || a.SHA256 != sum(site) || !again.Known(nodeapi.GeoIP, "nl") {
		t.Fatalf("after a restart: %+v %v", a, ok)
	}
	if st, err := again.Status(k.ctx); err != nil || st.Geosite.FetchedAt != k.now.Unix() || st.GeoIP.URL != k.srv.URL+"/geoip.metadb" {
		t.Fatalf("the status after a restart: %+v %v", st, err)
	}
}

// A download that fails leaves the last good base in force and says why: an error page, a
// file of another kind, one past the limit, an address that is no public one. Nothing of it
// stays in the directory.
func TestRefreshKeepsTheLastGoodBase(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	good := k.refresh(m).Geosite
	files := k.dirFiles()
	for _, c := range []struct {
		name  string
		setup func()
		code  string
	}{
		{"an error page", func() { k.serve("/geosite.dat", nil) }, "routing_geo_http"},
		{"another kind of file", func() { k.serve("/geosite.dat", []byte("<html>moved</html>")) }, "routing_geo_invalid"},
		{"too big", func() {
			k.serve("/geosite.dat", geositeFile(testSites...))
			m.maxSize = 16
		}, "routing_geo_too_big"},
		{"a local address", func() {
			m.maxSize = nodeapi.MaxGeoSize
			m.fetch = safefetch.New(safefetch.Options{Timeout: time.Second})
		}, "routing_geo_blocked"},
	} {
		c.setup()
		k.now = k.now.Add(time.Minute)
		st := k.refresh(m, nodeapi.GeoSite).Geosite
		if st.Error != c.code || !st.Loaded || st.SHA256 != good.SHA256 || st.FetchedAt != good.FetchedAt || st.CheckedAt != k.now.Unix() {
			t.Errorf("%s: %+v", c.name, st)
		}
		if !slices.Equal(k.dirFiles(), files) {
			t.Errorf("%s: files %v, want %v", c.name, k.dirFiles(), files)
		}
	}
}

// A new download replaces the base in force; a node being sent the old file reads it to its
// end, and the old file goes once nothing holds it.
func TestRefreshReplaces(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	oldSite := k.files["/geosite.dat"]
	k.refresh(m, nodeapi.GeoSite)
	f, _, err := m.Open(nodeapi.GeoSite)
	if err != nil {
		t.Fatal(err)
	}
	next := geositeFile(append(slices.Clone(testSites), testList{"youtube", []siteDomain{{kind: domainSuffix, value: "youtube.com"}}})...)
	k.serve("/geosite.dat", next)
	st := k.refresh(m, nodeapi.GeoSite)
	if st.Geosite.SHA256 != sum(next) || !m.Known(nodeapi.GeoSite, "youtube") || !m.MatchSite("youtube", "m.youtube.com") {
		t.Fatalf("after the new download: %+v", st.Geosite)
	}
	got, err := io.ReadAll(f)
	f.Close()
	if err != nil || !bytes.Equal(got, oldSite) {
		t.Fatalf("the old file read %d bytes, %v", len(got), err)
	}
	k.refresh(m, nodeapi.GeoSite) // the same content again: the file stays, the old one goes
	if files := k.dirFiles(); slices.Contains(files, fileName(nodeapi.GeoSite, sum(oldSite))) || !slices.Contains(files, fileName(nodeapi.GeoSite, sum(next))) {
		t.Fatalf("files %v", files)
	}
}

// One download at a time; the kinds are geosite and geoip; the addresses are https to a
// public host.
func TestRefreshAndConfigureRefusals(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	m.busy.Store(true)
	if _, err := m.Refresh(k.ctx, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second download: %v", err)
	}
	if st, err := m.Status(k.ctx); err != nil || !st.Refreshing {
		t.Fatalf("the status during a download: %+v %v", st, err)
	}
	m.busy.Store(false)
	var re *domain.RoutingError
	if _, err := m.Refresh(k.ctx, []string{"geosite", "asn"}); !errors.As(err, &re) || re.Code != "routing_geo_kind" || re.Value != "asn" {
		t.Fatalf("an unknown kind: %v", err)
	}
	for field, cfg := range map[string]GeoConfig{
		"geosite_url": {GeositeURL: "http://example.com/geosite.dat"},
		"geoip_url":   {GeoIPURL: "https://10.0.0.1/geoip.metadb"},
	} {
		if _, err := k.manager().Configure(k.ctx, cfg); !errors.As(err, &re) || re.Field != field || re.Code != "routing_geo_url" {
			t.Errorf("%s: %v", field, err)
		}
	}
	off := false
	st, err := m.Configure(k.ctx, GeoConfig{AutoUpdate: &off})
	if err != nil || st.AutoUpdate || st.Geosite.URL != DefaultGeositeURL {
		t.Fatalf("defaults with the daily download off: %+v %v", st, err)
	}
}

// Once a day the panel downloads anew the bases it downloaded once, while the admin wants it.
func TestDailyRefresh(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	m.autoRefresh(k.ctx)
	if k.hits.Load() != 0 {
		t.Fatal("a base never downloaded was downloaded by itself")
	}
	k.refresh(m, nodeapi.GeoIP)
	k.hits.Store(0)
	k.now = k.now.Add(23 * time.Hour)
	m.autoRefresh(k.ctx)
	if k.hits.Load() != 0 {
		t.Fatal("downloaded before a day passed")
	}
	k.now = k.now.Add(time.Hour)
	m.autoRefresh(k.ctx)
	if k.hits.Load() != 1 {
		t.Fatalf("%d downloads after a day, want the geoip base's", k.hits.Load())
	}
	off := false
	if _, err := m.Configure(k.ctx, GeoConfig{GeositeURL: k.srv.URL + "/geosite.dat", GeoIPURL: k.srv.URL + "/geoip.metadb", AutoUpdate: &off}); err != nil {
		t.Fatal(err)
	}
	k.now = k.now.Add(48 * time.Hour)
	m.autoRefresh(k.ctx)
	if k.hits.Load() != 1 {
		t.Fatal("downloaded with the daily download off")
	}
}

// The nodes' sync hears of a base in force that changed, by the admin's download or the
// daily one, once a download; the same content again or a failed download change nothing.
func TestChangedTellsTheNodes(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	var calls atomic.Int32
	m.o.Changed = func() { calls.Add(1) }
	for _, c := range []struct {
		name  string
		setup func()
		run   func()
		want  int32
	}{
		{"both new", func() {}, func() { k.refresh(m) }, 1},
		{"the same", func() {}, func() { k.refresh(m) }, 1},
		{"failed", func() { k.serve("/geosite.dat", nil) }, func() { k.refresh(m, nodeapi.GeoSite) }, 1},
		{"another content", func() { k.serve("/geosite.dat", geositeFile(testSites[1:]...)) }, func() { k.refresh(m, nodeapi.GeoSite) }, 2},
		{"the daily download", func() {
			k.serve("/geoip.metadb", mmdbFile(dbMeta, map[string]any{"203.0.113.0/24": "ru"}))
			k.now = k.now.Add(refreshEvery)
		}, func() { m.autoRefresh(k.ctx) }, 3},
		{"the daily download of the same", func() { k.now = k.now.Add(refreshEvery) }, func() { m.autoRefresh(k.ctx) }, 3},
	} {
		c.setup()
		c.run()
		if calls.Load() != c.want {
			t.Fatalf("%s: told %d times, want %d", c.name, calls.Load(), c.want)
		}
	}
}

// A base whose file was changed after its download is not in force after a restart.
func TestChangedFileIsNotInForce(t *testing.T) {
	k := newGeoKit(t)
	m := k.configured()
	st := k.refresh(m, nodeapi.GeoSite)
	path := filepath.Join(k.dir, fileName(nodeapi.GeoSite, st.Geosite.SHA256))
	if err := os.WriteFile(path, geositeFile(testSites[:1]...), 0o600); err != nil {
		t.Fatal(err)
	}
	if again := k.manager(); again.Loaded(nodeapi.GeoSite) {
		t.Fatal("a changed file is in force")
	}
}
