package v3index

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/store/db"
)

// Where the releases of a world are.
const (
	catalogAt  = "https://catalog.example/v3/"
	registryAt = "https://registry.example/v3/"
	sourceAt   = "https://source.example/addons/"
)

// world is the network, the table of sources and the clock an Index of a test lives in.
type world struct {
	t   *testing.T
	dir string
	log bytes.Buffer

	mu    sync.Mutex
	now   time.Time
	files map[string][]byte // by address
	// down answers for an address instead of its file.
	down func(url string) (status int, err error)
	// before is called before each answer: a release may change between two requests.
	before func(url string)
	asked  []string

	rows *table
	net  *addons.Manager // makes the addresses
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, dir: t.TempDir(), now: v3trusttest.Now, files: map[string][]byte{}, rows: &table{}}
	w.net = addons.New("", "", "dev", slog.New(slog.NewTextHandler(io.Discard, nil)), w.clock)
	return w
}

// open is the panel started: an Index with nothing in memory over what the disk has.
func (w *world) open() *Index {
	x := New(Options{Catalog: Site{URL: catalogAt + v3trust.RootFile, Origin: v3trusttest.Catalog(w.now).Origin()},
		Registry: Site{URL: registryAt + v3trust.RootFile, Origin: v3trusttest.Registry(w.now).Origin()},
		Net:      w, Rows: w.rows, Dir: w.dir, Log: slog.New(slog.NewTextHandler(&w.log, nil)), Now: w.clock})
	x.pageWait = time.Minute // a slow machine is no slow network
	return x
}

func (w *world) clock() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *world) advance(d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(d)
}

// publish puts the files of a release in place of all there was at the address.
func (w *world) publish(at string, r v3trusttest.Release) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.put(at, r)
}

func (w *world) put(at string, r v3trusttest.Release) {
	maps.DeleteFunc(w.files, func(url string, _ []byte) bool { return strings.HasPrefix(url, at) })
	for name, b := range r.Files() {
		w.files[at+name] = b
	}
}

// publishAll publishes the fixtures, with the source of the table.
func (w *world) publishAll() {
	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	w.publish(registryAt, v3trusttest.Registry(w.now))
	w.publish(sourceAt, v3trusttest.Source(w.now))
	w.rows.add(sourceRow())
}

// sourceRow is the row of the source of the fixtures, added by its index of protocol 3.
func sourceRow() db.AddonSource {
	return db.AddonSource{ID: v3trusttest.SourceID, Url: sourceAt + v3trust.RootFile, Format: addons.FormatV3, KeyV3: v3trusttest.KeyText(v3trusttest.Key("source"))}
}

func (w *world) SourceGet(ctx context.Context, url string, limit int64) ([]byte, int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.asked = append(w.asked, url)
	if w.before != nil {
		w.before(url)
	}
	if w.down != nil {
		if status, err := w.down(url); status != 0 || err != nil {
			return nil, status, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, fmt.Errorf("%w: %s", addons.ErrSourceUnreachable, err.Error())
	}
	b, ok := w.files[url]
	switch {
	case !ok:
		return nil, http.StatusNotFound, nil
	case int64(len(b)) > limit:
		return nil, http.StatusOK, addons.ErrSourceTooLarge
	}
	return b, http.StatusOK, nil
}

func (w *world) SourceFile(address, file string) (string, error) {
	return w.net.SourceFile(address, file)
}
func (w *world) SourceTitle(address string) string { return w.net.SourceTitle(address) }

// requests are the addresses asked for since the last call.
func (w *world) requests() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	asked := w.asked
	w.asked = nil
	return asked
}

// unreachable makes every address under at fail, as when the network is down.
func (w *world) unreachable(at string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down = func(url string) (int, error) {
		if strings.HasPrefix(url, at) {
			return 0, addons.ErrSourceUnreachable
		}
		return 0, nil
	}
}

func (w *world) back() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down, w.before = nil, nil
}

// table is addon_sources in memory.
type table struct {
	mu   sync.Mutex
	rows []db.AddonSource
}

func (r *table) add(s db.AddonSource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = append(r.rows, s)
}

func (r *table) remove(id int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows = slices.DeleteFunc(r.rows, func(s db.AddonSource) bool { return s.ID == id })
}

func (r *table) get(id int64) db.AddonSource {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.rows {
		if s.ID == id {
			return s
		}
	}
	return db.AddonSource{}
}

func (r *table) change(id int64, f func(s *db.AddonSource) bool) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.rows {
		if r.rows[i].ID == id && f(&r.rows[i]) {
			return 1
		}
	}
	return 0
}

func (r *table) ListAddonSources(context.Context) ([]db.AddonSource, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.rows), nil
}

func (r *table) PinAddonSourceV3(_ context.Context, a db.PinAddonSourceV3Params) (int64, error) {
	return r.change(a.ID, func(s *db.AddonSource) bool {
		if s.KeyV3 != a.Was {
			return false
		}
		s.Format, s.KeyV3, s.Seq = addons.FormatV3, a.KeyV3, 0
		return true
	}), nil
}

func (r *table) RaiseAddonSourceSeq(_ context.Context, a db.RaiseAddonSourceSeqParams) error {
	r.change(a.ID, func(s *db.AddonSource) bool {
		if s.KeyV3 == a.KeyV3 && s.Seq < a.Seq {
			s.Seq = a.Seq
		}
		return true
	})
	return nil
}

func (r *table) SetAddonSourceFetch(_ context.Context, a db.SetAddonSourceFetchParams) error {
	r.change(a.ID, func(s *db.AddonSource) bool { s.FetchedAt, s.Error = a.FetchedAt, a.Error; return true })
	return nil
}

// The places of the fixtures.
var (
	inCatalog  = Place{Kind: v3auth.SourceCatalog}
	inRegistry = Place{Kind: v3auth.SourceRegistry}
	inSource   = Place{Kind: v3auth.SourceThirdParty, SourceID: v3trusttest.SourceID}
)

// wantStale fails t unless err is catalog_stale of document.
func wantStale(t *testing.T, err error, document string) {
	t.Helper()
	wantRefusal(t, err, v3trust.CodeCatalogStale, document)
}

func wantRefusal(t *testing.T, err error, code, value string) {
	t.Helper()
	var refused *spec.InstallError
	if !errors.As(err, &refused) || refused.Code != code || refused.Value != value {
		t.Errorf("got %v, want %s %q", err, code, value)
	}
}

// refsOf are the refs of a list in its order, with the place of each.
func refsOf(entries []Entry) string {
	var refs []string
	for _, e := range entries {
		refs = append(refs, string(e.Kind)+":"+e.Ref)
	}
	return strings.Join(refs, " ")
}
