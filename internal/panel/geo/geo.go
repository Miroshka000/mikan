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
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/settings"
)

// The addresses the bases come from unless the admin names others (GeoConfig).
const (
	DefaultGeositeURL = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geosite.dat"
	DefaultGeoIPURL   = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip.metadb"
)

// ErrBusy: a download of the bases is under way already (409 routing_geo_busy).
var ErrBusy = errors.New("routing_geo_busy")

// WF-4 contract: the signatures below are fixed for the API, the domain and the nodes' sync.
var errGeoTODO = errors.New("geo: not implemented yet")

// Options are what the manager needs.
type Options struct {
	// Dir holds the bases and what is known of them: <the panel's data directory>/geo.
	Dir      string
	Settings *settings.Settings
	Log      *slog.Logger
	Now      func() time.Time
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

// Manager keeps the bases. It is safe for concurrent use.
type Manager struct {
	o Options
}

func New(o Options) *Manager { return &Manager{o: o} }

// Run downloads the bases anew once a day while AutoUpdate is on and a base was loaded
// once, until ctx ends.
func (m *Manager) Run(ctx context.Context) {}

func (m *Manager) Status(ctx context.Context) (GeoStatus, error) { return GeoStatus{}, errGeoTODO }

// Configure saves c; a bad address is a *domain.RoutingError (routing_geo_url).
func (m *Manager) Configure(ctx context.Context, c GeoConfig) (GeoStatus, error) {
	return GeoStatus{}, errGeoTODO
}

// Refresh downloads the bases of kinds (both when empty) now and waits for them: ErrBusy
// while another download runs. A failed download is in the status, not an error.
func (m *Manager) Refresh(ctx context.Context, kinds []string) (GeoStatus, error) {
	return GeoStatus{}, errGeoTODO
}

// Names are the categories (geosite) or codes (geoip) of the loaded base, sorted; nil
// without one.
func (m *Manager) Names(kind string) []string { return nil }

// The domain's view of the bases (domain.GeoBases).

func (m *Manager) Loaded(kind string) bool                    { return false }
func (m *Manager) Known(kind, name string) bool               { return false }
func (m *Manager) MatchSite(name, host string) bool           { return false }
func (m *Manager) MatchIP(code string, ip netip.Addr) bool    { return false }
func (m *Manager) Asset(kind string) (nodeapi.GeoAsset, bool) { return nodeapi.GeoAsset{}, false }

// Open is the loaded base of kind for a node, with its hash and size (nodesync.GeoFiles).
func (m *Manager) Open(kind string) (io.ReadCloser, nodeapi.GeoAsset, error) {
	return nil, nodeapi.GeoAsset{}, errGeoTODO
}
