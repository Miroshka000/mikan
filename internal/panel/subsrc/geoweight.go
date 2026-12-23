package subsrc

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"

	"mikan/internal/panel/action"
	"mikan/internal/panel/safefetch"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/serve"
	"mikan/internal/sub/xray"
)

// IOSGeoLimit is the memory ceiling of an iOS NetworkExtension (50 MiB): when a profile's
// geoip and geosite files exceed it, iOS may terminate Happ or INCY.
const IOSGeoLimit int64 = 50 << 20

const (
	defaultMetaCubeXGeosite = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geosite.dat"
	defaultMetaCubeXGeoIP   = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip-lite.dat"
	defaultMetaCubeXMMDB    = "https://github.com/MetaCubeX/meta-rules-dat/releases/download/latest/geoip.metadb"
	defaultLoyalGeosite     = "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geosite.dat"
	defaultLoyalGeoIP       = "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/geoip.dat"

	geoCacheTTL       = 6 * time.Hour
	geoNegCacheTTL    = 5 * time.Minute
	geoCacheMax       = 128
	geoHeadTimeout    = 3 * time.Second
	geoMeasureTimeout = 5 * time.Second
)

// pinnedGeoSizes stores exact byte sizes for pinned release files so checks are instant and
// deterministic offline.
var pinnedGeoSizes = map[string]int64{
	routing.RunetfreedomGeosite: 73703302,
	routing.RunetfreedomGeoIP:   17963090,
}

// fallbackGeoSizes provides approximate byte sizes for well-known floating URLs when a HEAD
// request fails (offline panel, rate limit).
var fallbackGeoSizes = map[string]int64{
	defaultMetaCubeXGeosite: 4360000,
	defaultMetaCubeXMMDB:    8540000,
	defaultMetaCubeXGeoIP:   210000,
	defaultLoyalGeosite:     11860000,
	defaultLoyalGeoIP:       16700000,
}

// GeoFile is one geosite or geoip file referenced by a subscription profile.
type GeoFile struct {
	Kind string `json:"kind" enum:"geosite,geoip"`
	URL  string `json:"url"`
	Size int64  `json:"size" doc:"Размер файла в байтах; 0 — размер не удалось определить"`
}

// GeoWeight summarizes the combined size of a profile's geoip and geosite files against the
// iOS NetworkExtension memory limit (50 MiB).
type GeoWeight struct {
	Files   []GeoFile `json:"files" doc:"Файлы geosite и geoip, которые использует профиль"`
	Total   int64     `json:"total" doc:"Суммарный размер файлов geoip и geosite в байтах"`
	Limit   int64     `json:"limit" doc:"Лимит памяти приложения на iOS в байтах (50 МиБ)"`
	Exceeds bool      `json:"exceeds" doc:"true — файлы тяжелее лимита iOS (50 МиБ)"`
}

type geoCacheEntry struct {
	size    int64
	expires time.Time
}

type geoSizer struct {
	mu      sync.Mutex
	cache   map[string]geoCacheEntry
	headFn  func(context.Context, string) (int64, error)
	nowFn   func() time.Time
	fetcher *safefetch.Client
}

func newGeoSizer(now func() time.Time) *geoSizer {
	return &geoSizer{
		cache:   map[string]geoCacheEntry{},
		nowFn:   now,
		fetcher: safefetch.New(safefetch.Options{Timeout: geoHeadTimeout, Agent: "mikan-panel"}),
	}
}

func (g *geoSizer) size(ctx context.Context, rawURL string) int64 {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return 0
	}
	if n, ok := pinnedGeoSizes[rawURL]; ok {
		return n
	}
	now := g.nowFn()
	g.mu.Lock()
	if ent, ok := g.cache[rawURL]; ok && now.Before(ent.expires) {
		g.mu.Unlock()
		return ent.size
	}
	headFn := g.headFn
	g.mu.Unlock()

	// The address may be of a body an addon sent (preview-sub-template): the panel does not go there
	// for it, past its own way out (spec §9.3). It gets what is known without asking.
	if action.By(ctx) == action.Addon {
		return fallbackGeoSizes[rawURL]
	}
	if headFn == nil {
		headFn = g.fetcher.HeadSize
	}
	if ctx.Err() != nil {
		return fallbackGeoSizes[rawURL]
	}
	n, err := headFn(ctx, rawURL)
	ttl := geoCacheTTL
	if err != nil {
		if ctx.Err() != nil {
			return fallbackGeoSizes[rawURL]
		}
		n = fallbackGeoSizes[rawURL]
		ttl = geoNegCacheTTL
	}
	g.mu.Lock()
	if len(g.cache) >= geoCacheMax {
		clear(g.cache)
	}
	g.cache[rawURL] = geoCacheEntry{size: n, expires: now.Add(ttl)}
	g.mu.Unlock()
	return n
}

// SetGeoSizer overrides the HTTP HEAD size lookup (for deterministic unit tests).
func (h *Handler) SetGeoSizer(fn func(context.Context, string) (int64, error)) {
	if h.geo == nil {
		h.geo = newGeoSizer(h.now)
	}
	h.geo.mu.Lock()
	h.geo.headFn = fn
	h.geo.cache = map[string]geoCacheEntry{}
	h.geo.mu.Unlock()
}

// CheckHappGeo returns the geo file weight of a Happ routing setting ("auto" or routing link).
func (h *Handler) CheckHappGeo(ctx context.Context, happRouting string) *GeoWeight {
	return h.measureGeo(ctx, happLinkGeoFiles(happRouting))
}

func (h *Handler) measureGeo(ctx context.Context, files []GeoFile) *GeoWeight {
	if len(files) == 0 {
		return nil
	}
	mctx, cancel := context.WithTimeout(ctx, geoMeasureTimeout)
	defer cancel()
	return h.measureGeoWithCtx(mctx, files)
}

func (h *Handler) measureGeoWithCtx(ctx context.Context, files []GeoFile) *GeoWeight {
	if len(files) == 0 {
		return nil
	}
	if h.geo == nil {
		h.geo = newGeoSizer(h.now)
	}
	out := make([]GeoFile, len(files))
	var total int64
	for i, f := range files {
		sz := h.geo.size(ctx, f.URL)
		out[i] = GeoFile{Kind: f.Kind, URL: f.URL, Size: sz}
		total += sz
	}
	return &GeoWeight{
		Files:   out,
		Total:   total,
		Limit:   IOSGeoLimit,
		Exceeds: total > IOSGeoLimit,
	}
}

func (h *Handler) heavierGeo(ctx context.Context, a, b []GeoFile) *GeoWeight {
	mctx, cancel := context.WithTimeout(ctx, geoMeasureTimeout)
	defer cancel()
	wa := h.measureGeoWithCtx(mctx, a)
	wb := h.measureGeoWithCtx(mctx, b)
	if wb != nil && (wa == nil || wb.Total > wa.Total) {
		return wb
	}
	return wa
}

func (h *Handler) userPreviewGeo(ctx context.Context, p serve.Preview) *GeoWeight {
	if r := p.Header.Get("routing"); r != "" {
		return h.measureGeo(ctx, happLinkGeoFiles(r))
	}
	switch p.Format {
	case serve.FormatClash:
		return h.measureGeo(ctx, clashGeoFiles(p.Body))
	case serve.FormatXray:
		return h.measureGeo(ctx, xrayGeoFiles(p.Body, ""))
	case serve.FormatSingBox:
		return h.measureGeo(ctx, singboxGeoFiles(p.Body))
	}
	return nil
}

func (h *Handler) templatePreviewGeo(ctx context.Context, core submodel.Core, body []byte, happRouting string, simple bool) *GeoWeight {
	switch core {
	case submodel.CoreMihomo:
		clash := clashGeoFiles(body)
		if simple && happRouting != "" {
			return h.heavierGeo(ctx, clash, happLinkGeoFiles(happRouting))
		}
		return h.measureGeo(ctx, clash)
	case submodel.CoreXray:
		usesSite, usesIP := xray.ConfigUsesGeodata(body)
		if !usesSite && !usesIP {
			if happRouting != "" && happRouting != xray.HappRoutingAuto {
				return h.measureGeo(ctx, happLinkGeoFiles(happRouting))
			}
			return nil
		}
		if happRouting != "" {
			return h.heavierGeo(ctx, xrayGeoFiles(body, ""), happLinkGeoFiles(happRouting))
		}
		return h.measureGeo(ctx, xrayGeoFiles(body, ""))
	case submodel.CoreSingBox:
		return h.measureGeo(ctx, singboxGeoFiles(body))
	}
	return nil
}

func clashGeoFiles(body []byte) []GeoFile {
	var doc struct {
		GeodataMode bool              `yaml:"geodata-mode"`
		GeoxURL     map[string]string `yaml:"geox-url"`
		Rules       []string          `yaml:"rules"`
		DNS         struct {
			Policy map[string]any `yaml:"nameserver-policy"`
		} `yaml:"dns"`
	}
	if len(body) == 0 || yaml.Unmarshal(body, &doc) != nil {
		return nil
	}
	usesSite, usesIP := clashUsesGeo(doc.Rules, doc.DNS.Policy)
	var out []GeoFile
	if u := strings.TrimSpace(doc.GeoxURL["geosite"]); u != "" {
		out = append(out, GeoFile{Kind: "geosite", URL: u})
	} else if usesSite {
		out = append(out, GeoFile{Kind: "geosite", URL: defaultMetaCubeXGeosite})
	}
	if ipURL := clashGeoIPURL(doc.GeoxURL, doc.GeodataMode, usesIP); ipURL != "" {
		out = append(out, GeoFile{Kind: "geoip", URL: ipURL})
	}
	return out
}

func clashGeoIPURL(geox map[string]string, geodataMode, usesIP bool) string {
	if geodataMode {
		if u := strings.TrimSpace(geox["geoip"]); u != "" {
			return u
		}
		if usesIP {
			return defaultMetaCubeXGeoIP
		}
		return ""
	}
	if u := strings.TrimSpace(geox["mmdb"]); u != "" {
		return u
	}
	if u := strings.TrimSpace(geox["geoip"]); u != "" {
		return u
	}
	if usesIP {
		return defaultMetaCubeXMMDB
	}
	return ""
}

func clashUsesGeo(rules []string, policy map[string]any) (site, ip bool) {
	for _, r := range rules {
		up := strings.ToUpper(strings.TrimSpace(r))
		if strings.Contains(up, "GEOSITE,") {
			site = true
		}
		if strings.Contains(up, "GEOIP,") && !strings.HasPrefix(up, "GEOIP,LAN,") {
			ip = true
		}
	}
	for k := range policy {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(k)), "geosite:") {
			site = true
		}
	}
	return site, ip
}

func xrayGeoFiles(body []byte, happRouting string) []GeoFile {
	usesSite, usesIP := xray.ConfigUsesGeodata(body)
	if !usesSite && !usesIP {
		return nil
	}
	siteURL, ipURL := defaultLoyalGeosite, defaultLoyalGeoIP
	if gs, gi, ok := xray.HappRoutingGeoURLs(happRouting); ok {
		if gs != "" {
			siteURL = gs
		}
		if gi != "" {
			ipURL = gi
		}
	}
	var out []GeoFile
	if usesSite {
		out = append(out, GeoFile{Kind: "geosite", URL: siteURL})
	}
	if usesIP {
		out = append(out, GeoFile{Kind: "geoip", URL: ipURL})
	}
	return out
}

func happLinkGeoFiles(happRouting string) []GeoFile {
	gs, gi, ok := xray.HappRoutingGeoURLs(happRouting)
	if !ok {
		return nil
	}
	var out []GeoFile
	if gs != "" {
		out = append(out, GeoFile{Kind: "geosite", URL: gs})
	}
	if gi != "" {
		out = append(out, GeoFile{Kind: "geoip", URL: gi})
	}
	return out
}

func singboxGeoFiles(body []byte) []GeoFile {
	var doc struct {
		Route struct {
			RuleSet []struct {
				Type string `json:"type"`
				Tag  string `json:"tag"`
				URL  string `json:"url"`
			} `json:"rule_set"`
		} `json:"route"`
	}
	if len(body) == 0 || json.Unmarshal(body, &doc) != nil {
		return nil
	}
	var out []GeoFile
	for _, rs := range doc.Route.RuleSet {
		if rs.Type != "remote" || strings.TrimSpace(rs.URL) == "" {
			continue
		}
		low := strings.ToLower(rs.Tag + " " + rs.URL)
		switch {
		case strings.Contains(low, "geosite"):
			out = append(out, GeoFile{Kind: "geosite", URL: strings.TrimSpace(rs.URL)})
		case strings.Contains(low, "geoip"):
			out = append(out, GeoFile{Kind: "geoip", URL: strings.TrimSpace(rs.URL)})
		}
	}
	return out
}
