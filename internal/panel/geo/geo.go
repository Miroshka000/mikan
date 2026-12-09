// Package geo keeps the geo bases of the server's routing: geosite.dat and geoip.metadb,
// which the panel downloads (by the admin's button, and once a day when asked to) from public
// https addresses alone, checks, and writes whole under its data directory with their SHA-256.
// The nodes never download a base: the panel sends each node the file its rules need
// (nodesync, PUT /v1/geo/{kind}). The panel reads the bases itself for the rules' checks and
// the route test (domain.GeoBases), without the core.
package geo

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/pace"
	"mikan/internal/panel/safefetch"
	"mikan/internal/panel/settings"
)

// The addresses the bases come from unless the admin names others (GeoConfig).
const (
	DefaultGeositeURL = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geosite.dat"
	DefaultGeoIPURL   = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip.metadb"
)

// ErrBusy: a download of the bases is under way already (409 routing_geo_busy).
var ErrBusy = errors.New("routing_geo_busy")

// ErrNotLoaded: the panel holds no base of the kind asked for.
var ErrNotLoaded = errors.New("geo: the base is not loaded")

// Options are what the manager needs.
type Options struct {
	// Dir holds the bases and what is known of them: <the panel's data directory>/geo.
	Dir      string
	Settings *settings.Settings
	Log      *slog.Logger
	Now      func() time.Time
	// Changed tells the nodes' sync that a base in force changed, a new one or another
	// content, after a download by Refresh or Run (nodesync's SlotsChanged); nil tells no one.
	Changed func()
}

// GeoConfig is what the admin sets: where the bases come from and whether the panel downloads
// them anew every day. An empty address is the default one.
type GeoConfig struct {
	GeositeURL string `json:"geosite_url,omitempty" maxLength:"2048" doc:"https-адрес geosite.dat; пусто — MetaCubeX meta-rules-dat"`
	GeoIPURL   string `json:"geoip_url,omitempty" maxLength:"2048" doc:"https-адрес geoip.metadb; пусто — MetaCubeX meta-rules-dat"`
	AutoUpdate *bool  `json:"auto_update,omitempty" doc:"Скачивать базы заново раз в сутки; нет — как было"`
}

// GeoStatus is what the panel holds of both bases.
type GeoStatus struct {
	Geosite    GeoBase `json:"geosite"`
	GeoIP      GeoBase `json:"geoip"`
	AutoUpdate bool    `json:"auto_update"`
	Refreshing bool    `json:"refreshing" doc:"Базы скачиваются сейчас"`
}

// GeoBase is one base: where it comes from, what was downloaded last and how the last attempt
// went. Loaded stays while later downloads fail: the last good file is in force.
type GeoBase struct {
	Kind      string `json:"kind" enum:"geosite,geoip"`
	URL       string `json:"url"`
	Loaded    bool   `json:"loaded"`
	SHA256    string `json:"sha256,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Entries   int    `json:"entries,omitempty" doc:"Категорий geosite или кодов geoip в базе"`
	FetchedAt int64  `json:"fetched_at,omitempty" doc:"Последняя удачная загрузка, unix"`
	CheckedAt int64  `json:"checked_at,omitempty" doc:"Последняя попытка, unix"`
	Error     string `json:"error,omitempty" doc:"Почему не удалась последняя попытка: routing_geo_timeout, routing_geo_too_big, routing_geo_http, routing_geo_invalid, routing_geo_blocked, routing_geo_failed"`
}

// kinds are the bases, in the order the status names them.
var kinds = []string{nodeapi.GeoSite, nodeapi.GeoIP}

// Manager keeps the bases. It is safe for concurrent use.
type Manager struct {
	o       Options
	fetch   *safefetch.Client
	maxSize int64       // nodeapi.MaxGeoSize; tests lower it
	busy    atomic.Bool // a Refresh is under way

	// mu guards bases and state; whoever reads a base's file holds it shared, so the file
	// a newer download replaces is not removed under a reader.
	mu    sync.RWMutex
	bases map[string]*base     // the base in force of each kind
	state map[string]baseState // what is known of each kind's downloads
}

// New opens the bases a former run left in Dir; a base whose file is gone or no longer reads
// as its kind is not in force.
func New(o Options) *Manager {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	m := &Manager{o: o, fetch: safefetch.New(safefetch.Options{Timeout: fetchTimeout, Agent: "mikan-panel"}),
		maxSize: nodeapi.MaxGeoSize, bases: map[string]*base{}, state: map[string]baseState{}}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		o.Log.Warn("geo bases: the directory", "err", err)
		return m
	}
	m.load()
	return m
}

// Run downloads the bases anew once a day while AutoUpdate is on and a base was loaded
// once, until ctx ends.
func (m *Manager) Run(ctx context.Context) {
	m.autoRefresh(ctx)
	pace.Tick(ctx, runTick, m.autoRefresh)
}

func (m *Manager) Status(ctx context.Context) (GeoStatus, error) {
	cfg, err := m.config(ctx)
	if err != nil {
		return GeoStatus{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return GeoStatus{Geosite: m.baseStatus(nodeapi.GeoSite, cfg), GeoIP: m.baseStatus(nodeapi.GeoIP, cfg),
		AutoUpdate: cfg.AutoUpdate, Refreshing: m.busy.Load()}, nil
}

// baseStatus is kind's part of the status; the caller holds mu.
func (m *Manager) baseStatus(kind string, cfg storedConfig) GeoBase {
	st := m.state[kind]
	out := GeoBase{Kind: kind, URL: cfg.url(kind), FetchedAt: st.FetchedAt, CheckedAt: st.CheckedAt, Error: st.Error}
	if b := m.bases[kind]; b != nil {
		out.Loaded, out.SHA256, out.Size, out.Entries = true, b.asset.SHA256, b.asset.Size, len(b.names)
	}
	return out
}

// Names are the categories (geosite) or codes (geoip) of the loaded base, sorted; nil
// without one.
func (m *Manager) Names(kind string) []string {
	b := m.base(kind)
	if b == nil {
		return nil
	}
	return slices.Clone(b.names)
}

// The domain's view of the bases (domain.GeoBases).

func (m *Manager) Loaded(kind string) bool { return m.base(kind) != nil }

func (m *Manager) Known(kind, name string) bool {
	b := m.base(kind)
	if b == nil {
		return false
	}
	name = strings.ToLower(name)
	if kind == nodeapi.GeoSite {
		list, _, _ := strings.Cut(name, "@")
		_, ok := b.sites[list]
		return ok
	}
	return b.codes[name]
}

func (m *Manager) Asset(kind string) (nodeapi.GeoAsset, bool) {
	b := m.base(kind)
	if b == nil {
		return nodeapi.GeoAsset{}, false
	}
	return b.asset, true
}

// Open is the loaded base of kind for a node, with its hash and size (nodesync.GeoFiles).
// The file stays readable to the end even when a newer download replaces it meanwhile.
func (m *Manager) Open(kind string) (io.ReadCloser, nodeapi.GeoAsset, error) {
	if m == nil {
		return nil, nodeapi.GeoAsset{}, ErrNotLoaded
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b := m.bases[kind]
	if b == nil {
		return nil, nodeapi.GeoAsset{}, ErrNotLoaded
	}
	f, err := os.Open(b.path)
	if err != nil {
		return nil, nodeapi.GeoAsset{}, err
	}
	return f, b.asset, nil
}

// base is the base of kind in force, nil without one.
func (m *Manager) base(kind string) *base {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.bases[kind]
}

// MatchSite says whether host is in the geosite category name ("list" or "list@attr…").
func (m *Manager) MatchSite(name, host string) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b := m.bases[nodeapi.GeoSite]
	if b == nil {
		return false
	}
	ok, err := b.matchSite(name, host)
	if err != nil {
		m.o.Log.Warn("geo bases: geosite", "err", err)
	}
	return ok
}

// MatchIP says whether ip has the geoip code.
func (m *Manager) MatchIP(code string, ip netip.Addr) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b := m.bases[nodeapi.GeoIP]
	return b != nil && slices.Contains(b.ip.codesOf(ip), strings.ToLower(code))
}
