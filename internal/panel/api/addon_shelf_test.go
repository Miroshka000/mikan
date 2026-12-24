package api

import (
	"context"
	"log/slog"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/store/db"
)

// Where the releases of a shelf are.
const (
	shelfCatalog  = "https://catalog.example/v3/"
	shelfRegistry = "https://registry.example/v3/"
	shelfSource   = "https://source.example/addons/"
)

// addonShelf is what the catalog, the registry and the sources publish for addons v3, with no network:
// nothing until a test puts a release there.
type addonShelf struct {
	*addons.Manager // makes the addresses
	now             func() time.Time
	mu              sync.Mutex
	files           map[string][]byte // by address
	// features are the capabilities the host reports, and hostIDs the ids of v1 and v2 it has.
	features, hostIDs []string
	// registries are where the registries of images lead, a public address without one.
	registries map[string]netip.Addr
	// identities learns of the repositories of the registry of v2, whose index the shelf has too.
	identities *v3migrate.Identities
}

// shelfRegistryV2 signs the index of the registry of v2, which is at addons.CommunityURL.
var shelfRegistryV2 = v3trusttest.Key("registry of v2")

func newAddonShelf(now func() time.Time) *addonShelf {
	return &addonShelf{Manager: addons.New("", "", "dev", slog.New(slog.DiscardHandler), now), now: now, files: map[string][]byte{},
		features: slices.Sorted(maps.Keys(spec.HostFeatures)), registries: map[string]netip.Addr{}}
}

func (s *addonShelf) index(rows v3index.Rows) *v3index.Index {
	return v3index.New(v3index.Options{
		Catalog:  v3index.Site{URL: shelfCatalog + v3trust.RootFile, Origin: v3trusttest.Catalog(s.now()).Origin()},
		Registry: v3index.Site{URL: shelfRegistry + v3trust.RootFile, Origin: v3trusttest.Registry(s.now()).Origin()},
		Net:      s, Rows: rows, Log: slog.New(slog.DiscardHandler), Now: s.now})
}

// put publishes r at the address at in place of what was there.
func (s *addonShelf) put(at string, r v3trusttest.Release) {
	s.mu.Lock()
	defer s.mu.Unlock()
	maps.DeleteFunc(s.files, func(url string, _ []byte) bool { return strings.HasPrefix(url, at) })
	for name, body := range r.Files() {
		s.files[at+name] = body
	}
}

// SourceGet implements v3index.Net.
func (s *addonShelf) SourceGet(_ context.Context, url string, limit int64) ([]byte, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if body, ok := s.files[url]; ok {
		if int64(len(body)) > limit {
			return nil, http.StatusOK, addons.ErrSourceTooLarge
		}
		return body, http.StatusOK, nil
	}
	return nil, http.StatusNotFound, nil
}

func (s *addonShelf) resolve(_ context.Context, host string) ([]netip.Addr, error) {
	if a, ok := s.registries[host]; ok {
		return []netip.Addr{a}, nil
	}
	return []netip.Addr{netip.MustParseAddr("198.51.100.7")}, nil
}

// installer is v3install as app wires it, over the host of w.outside.
func (w *v3World) installer() *v3install.Service {
	log := slog.New(slog.DiscardHandler)
	w.shelf.identities = v3migrate.NewIdentities(v3migrate.IdentitiesDeps{Q: w.st.Q, Fetch: w.shelf.SourceGet, URL: addons.CommunityURL,
		Key: v3trusttest.Public(shelfRegistryV2), Log: log, Now: w.now})
	return v3install.New(v3install.Deps{Store: w.st, Grants: w.grants, Host: outsideHost{w.outside}, HostFeatures: func() []string { return w.shelf.features },
		Build:   w.outside.builds.Build,
		HostIDs: func() ([]string, error) { return w.shelf.hostIDs, nil }, Identify: w.shelf.identities.Fill, Explain: v3migrate.PreviousRights,
		Resolve: w.shelf.resolve, Bot: w.holder, Log: log, Now: w.now})
}

// addShelfSource is the source of the fixtures as the admin added it.
func (w *v3World) addShelfSource() {
	w.t.Helper()
	w.exec(`INSERT INTO addon_sources (id, url, key, title, added_at, format, key_v3) VALUES ($1, $2, '', 'Solo', 1, 3, $3)`,
		v3trusttest.SourceID, shelfSource+v3trust.RootFile, v3trusttest.KeyText(v3trusttest.Key("source")))
}

// grantSlot is the slot of iid as the database has it, false for none.
func (w *v3World) grantSlot(iid, slot string) (db.AddonGrantsV3, bool) {
	g, err := w.st.Q.GetAddonGrantSlot(context.Background(), db.GetAddonGrantSlotParams{Iid: iid, Slot: slot})
	return g, err == nil
}
