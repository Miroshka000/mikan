package geo

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/safefetch"
	"mikan/internal/panel/settings"
)

// The pace and the bounds of the downloads.
const (
	fetchTimeout = 3 * time.Minute // a base of tens of megabytes from a release page
	refreshEvery = 24 * time.Hour
	runTick      = time.Hour
	accept       = "application/octet-stream, */*;q=0.5"
)

// keyConfig keeps GeoConfig in the settings.
const keyConfig = "geo_bases"

// Why a download was not taken (GeoBase.Error), and the refusals of the admin's input.
const (
	codeTimeout = "routing_geo_timeout"
	codeTooBig  = "routing_geo_too_big"
	codeHTTP    = "routing_geo_http"
	codeInvalid = "routing_geo_invalid"
	codeBlocked = "routing_geo_blocked"
	codeFailed  = "routing_geo_failed"
	codeURL     = "routing_geo_url"
	codeKind    = "routing_geo_kind"
)

// storedConfig is GeoConfig as the settings keep it.
type storedConfig struct {
	GeositeURL string `json:"geosite_url,omitempty"`
	GeoIPURL   string `json:"geoip_url,omitempty"`
	AutoUpdate bool   `json:"auto_update"`
}

// url is where the base of kind comes from.
func (c storedConfig) url(kind string) string {
	if kind == nodeapi.GeoSite {
		return cmp.Or(c.GeositeURL, DefaultGeositeURL)
	}
	return cmp.Or(c.GeoIPURL, DefaultGeoIPURL)
}

// config is what the admin set; a panel that never set it downloads from the defaults, once
// a day after the first download.
func (m *Manager) config(ctx context.Context) (storedConfig, error) {
	def := storedConfig{AutoUpdate: true}
	if m.o.Settings == nil {
		return def, nil
	}
	c, _, err := settings.GetOver(ctx, m.o.Settings, keyConfig, def)
	return c, err
}

// Configure saves c; a bad address is a *domain.RoutingError (routing_geo_url).
func (m *Manager) Configure(ctx context.Context, c GeoConfig) (GeoStatus, error) {
	if m.o.Settings == nil {
		return GeoStatus{}, errors.New("geo: no settings to keep the addresses in")
	}
	next, err := m.config(ctx)
	if err != nil {
		return GeoStatus{}, err
	}
	next.GeositeURL, next.GeoIPURL = strings.TrimSpace(c.GeositeURL), strings.TrimSpace(c.GeoIPURL)
	if c.AutoUpdate != nil {
		next.AutoUpdate = *c.AutoUpdate
	}
	for _, f := range []struct{ field, url string }{{"geosite_url", next.GeositeURL}, {"geoip_url", next.GeoIPURL}} {
		if f.url != "" && m.fetch.CheckURL(f.url) != nil {
			return GeoStatus{}, &domain.RoutingError{Field: f.field, Code: codeURL, Value: f.url}
		}
	}
	if err := settings.Set(ctx, m.o.Settings, keyConfig, next); err != nil {
		return GeoStatus{}, err
	}
	return m.Status(ctx)
}

// Refresh downloads the bases of kinds (both when empty) now and waits for them: ErrBusy
// while another download runs. A failed download is in the status, not an error.
func (m *Manager) Refresh(ctx context.Context, want []string) (GeoStatus, error) {
	ks := kinds
	if len(want) > 0 {
		ks = nil
		for _, k := range want {
			if !slices.Contains(kinds, k) {
				return GeoStatus{}, &domain.RoutingError{Field: "kinds", Code: codeKind, Value: k}
			}
			if !slices.Contains(ks, k) {
				ks = append(ks, k)
			}
		}
	}
	cfg, err := m.config(ctx)
	if err != nil {
		return GeoStatus{}, err
	}
	if !m.busy.CompareAndSwap(false, true) {
		return GeoStatus{}, ErrBusy
	}
	var wg sync.WaitGroup
	var changed atomic.Bool
	for _, kind := range ks {
		wg.Go(func() {
			if m.refreshOne(ctx, kind, cfg.url(kind)) {
				changed.Store(true)
			}
		})
	}
	wg.Wait()
	m.busy.Store(false)
	if changed.Load() && m.o.Changed != nil {
		m.o.Changed()
	}
	return m.Status(ctx)
}

// refreshOne downloads the base of kind from u and puts it in force, or says in the state
// why not: the base in force stays. changed says whether the base in force is another now.
func (m *Manager) refreshOne(ctx context.Context, kind, u string) (changed bool) {
	now := m.o.Now().Unix()
	b, code, err := m.download(ctx, kind, u)
	if code == "" {
		if changed, err = m.install(b, now); err != nil {
			code, err = codeFailed, errors.Join(err, b.close())
			m.removeStale([]string{kind}, false)
		}
	}
	if code != "" {
		m.o.Log.Warn("geo bases: download", "kind", kind, "code", code, "err", withoutURL(err))
		m.recordFailure(kind, now, code)
	}
	return changed
}

// download fetches the base of kind from u into Dir under the name of its content, and opens
// it: the file is in force only once install says so. code says why it was not taken.
func (m *Manager) download(ctx context.Context, kind, u string) (b *base, code string, err error) {
	if err := m.fetch.CheckURL(u); err != nil {
		if errors.Is(err, safefetch.ErrURLLocal) {
			return nil, codeBlocked, err
		}
		return nil, codeFailed, err
	}
	tmp, sum, err := m.fetchTemp(ctx, kind, u)
	if err != nil {
		return nil, failure(err), err
	}
	path := filepath.Join(m.o.Dir, fileName(kind, sum))
	// The same content is the same file: one in force is left as it is.
	if _, err := os.Stat(path); err == nil {
		if err := os.Remove(tmp); err != nil {
			return nil, codeFailed, err
		}
	} else if err := os.Rename(tmp, path); err != nil {
		return nil, codeFailed, errors.Join(err, os.Remove(tmp))
	}
	if b, err = openBase(kind, path); err != nil {
		m.removeStale([]string{kind}, false)
		return nil, codeInvalid, err
	}
	return b, "", nil
}

// fetchTemp downloads u into a new file of Dir, flushed to disk, with its SHA-256.
func (m *Manager) fetchTemp(ctx context.Context, kind, u string) (path, sum string, err error) {
	f, err := os.CreateTemp(m.o.Dir, "."+kind+"-*.tmp")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	_, err = m.fetch.Fetch(ctx, u, accept, m.maxSize, io.MultiWriter(f, h))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", "", errors.Join(err, os.Remove(f.Name()))
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), nil
}

// failure is the code of a download that was not taken.
func failure(err error) string {
	var status *safefetch.StatusError
	switch {
	case errors.As(err, &status):
		return codeHTTP
	case errors.Is(err, safefetch.ErrTooBig):
		return codeTooBig
	case errors.Is(err, safefetch.ErrBlocked):
		return codeBlocked
	case safefetch.Timeout(err):
		return codeTimeout
	}
	return codeFailed
}

// withoutURL is err without the address it names: an address may carry a token in its query.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// autoRefresh downloads anew, while the admin wants it, the bases downloaded once whose last
// attempt is a day old.
func (m *Manager) autoRefresh(ctx context.Context) {
	cfg, err := m.config(ctx)
	if err != nil {
		m.o.Log.Warn("geo bases: the settings", "err", err)
		return
	}
	if !cfg.AutoUpdate {
		return
	}
	var due []string
	m.mu.RLock()
	for _, kind := range kinds {
		st := m.state[kind]
		if st.FetchedAt != 0 && m.o.Now().Sub(time.Unix(st.CheckedAt, 0)) >= refreshEvery {
			due = append(due, kind)
		}
	}
	m.mu.RUnlock()
	if len(due) == 0 {
		return
	}
	if _, err := m.Refresh(ctx, due); err != nil && !errors.Is(err, ErrBusy) {
		m.o.Log.Warn("geo bases: the daily download", "err", err)
	}
}
