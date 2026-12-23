package uiserve

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/server"
)

// Sec-Fetch-Dest tells what a browser asks a file for and Sec-Fetch-Site whose page asks. On the
// panel's origin a page goes to destFrame alone and the other files to pageLoads, which is all
// a page may load by its policy.
const (
	fetchDest = "Sec-Fetch-Dest"
	fetchSite = "Sec-Fetch-Site"
	destFrame = "iframe"
	destTab   = "document"
	siteCross = "cross-site"
)

var pageLoads = []string{"script", "style", "image", "font"}

// How long a browser keeps a file. A page is asked for anew each time it opens: a suspension
// takes it away then, and its headers, the policy with who may frame it, are those of now. What
// it loads is of one sha256 at its address, as the panel's own assets are (server.SPA).
const (
	keepPage   = "no-store"
	keepLoaded = "public, max-age=31536000, immutable"
)

// emptyPolicy is the policy of every answer of the addons' domain that is no file.
const emptyPolicy = "sandbox; default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// Bundles opens the files of the bundles (v3store.UIBundles). v3auth.ErrNotFound: the bundle has
// no such file, or the panel has not got it.
type Bundles interface {
	File(ctx context.Context, iid, bundle, path string) (v3store.UIFile, error)
}

// Deps are what the pages are served from.
type Deps struct {
	Installs v3auth.InstallStore
	Bundles  Bundles
	Secrets  Secrets
	// Origins is nil for a panel without an addons' domain.
	Origins Origins
	Log     *slog.Logger
	Now     func() time.Time
}

// Pages serves the addons' pages and knows their addresses.
type Pages struct {
	d Deps
	// key is the fallback path's, nil until it is first needed (frameKey).
	key atomic.Pointer[[]byte]
}

var _ server.AddonPages = (*Pages)(nil)

func New(d Deps) *Pages {
	if d.Origins == nil {
		d.Origins = noOrigins{}
	}
	return &Pages{d: d}
}

// ServeFallback answers a frame of the admin panel with a file on the panel's own origin and
// says whether it did (server.AddonPages). It answers only at an address the panel made
// (FrameURL), and there only a frame of the panel's with a page and a page with what it loads
// (byPage): opened in a tab, a page would stand at the panel's own address. A page that goes to
// another by itself gets none, as its request is cross-site: the bridge is given to the first
// document that loads in the frame, which is to be the one the panel opened.
func (p *Pages) ServeFallback(w http.ResponseWriter, r *http.Request) bool {
	k, a, ok := parseFallback(r.URL.Path)
	framed := r.Header.Get(fetchDest) == destFrame && server.FetchSite(r.Header, r.Host) != server.SiteCross
	if !ok || !framed && !byPage(r) {
		return false
	}
	ours, err := p.made(r.Context(), k, a)
	if err != nil {
		p.failed(r, a, err)
	}
	if !ours {
		return false
	}
	f, answered := p.open(w, r, a)
	if f == nil {
		return answered
	}
	defer f.Close()
	if isPage(f) != framed {
		return false
	}
	h := w.Header()
	fileHeaders(h, f, "'self'")
	h.Set("X-Frame-Options", "SAMEORIGIN")
	http.ServeContent(w, r, "", time.Time{}, f.File)
	return true
}

// byPage: an addon's page asks for what it loads. The sandbox gives the page an origin of its
// own, so its requests are cross-site with the panel, and those of the panel's own pages are
// not. The admin panel's policy runs any script of the panel's origin: markup that got into the
// admin panel must find none of an addon's there.
func byPage(r *http.Request) bool {
	return slices.Contains(pageLoads, r.Header.Get(fetchDest)) && server.FetchSite(r.Header, r.Host) == server.SiteCross
}

// ServeDomain answers every request to the addons' domain: with a file at its address, else
// with the plain 404 under a policy that lets nothing in (§8.6). A file opened in a tab is
// none: the pages are the admin panel's frames, and alone under the admin's name one could
// pass for a page of theirs. Nor is a page another goes to by itself, as on the fallback path,
// where the browser tells the admin panel's request from its own (ofOneSite).
func (p *Pages) ServeDomain(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	closedHeaders(h)
	rest, ok := strings.CutPrefix(r.URL.Path, domainPrefix)
	a, named := parseAddress(rest)
	if !ok || !named || r.Header.Get(fetchDest) == destTab {
		server.NotFound(w)
		return
	}
	f, answered := p.open(w, r, a)
	if f == nil {
		if !answered {
			server.NotFound(w)
		}
		return
	}
	defer f.Close()
	if isPage(f) && r.Header.Get(fetchSite) == siteCross && p.ofOneSite() {
		server.NotFound(w)
		return
	}
	fileHeaders(h, f, p.domainAncestors())
	http.ServeContent(w, r, "", time.Time{}, f.File)
}

// NoPages answers every request to the addons' domain of a panel that serves no addons' pages, as
// ServeDomain answers where it has no file.
func NoPages(w http.ResponseWriter, _ *http.Request) {
	closedHeaders(w.Header())
	server.NotFound(w)
}

// closedHeaders are those of an answer of the addons' domain that is no file (emptyPolicy).
func closedHeaders(h http.Header) {
	server.SecurityHeaders(h)
	h.Set("Content-Security-Policy", emptyPolicy)
}

// open is the file at a, for the caller to close; nil when there is none, and answered then
// says that r has its answer already: it does not read, or a store failed.
func (p *Pages) open(w http.ResponseWriter, r *http.Request, a address) (f *v3store.UIFile, answered bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return nil, true
	}
	file, err := p.find(r.Context(), a)
	switch {
	case errors.Is(err, v3auth.ErrNotFound):
		return nil, false
	case err != nil:
		p.failed(r, a, err)
		w.Header().Set("Cache-Control", keepPage)
		http.Error(w, "the panel could not read the page", http.StatusInternalServerError)
		return nil, true
	}
	return &file, false
}

// find opens the file at a while the build the installation runs acts by its grant and its
// manifest names the bundle; v3auth.ErrNotFound otherwise.
func (p *Pages) find(ctx context.Context, a address) (v3store.UIFile, error) {
	inst, err := p.d.Installs.InstallByIID(ctx, a.iid)
	if err != nil {
		return v3store.UIFile{}, err
	}
	bundle := bundlePrefix + a.hash
	if !inst.Live(p.d.Now()) || inst.Grant.UIBundle != bundle {
		return v3store.UIFile{}, v3auth.ErrNotFound
	}
	return p.d.Bundles.File(ctx, a.iid, bundle, a.file)
}

// failed logs what kept the file at a from r, but for a browser that went away.
func (p *Pages) failed(r *http.Request, a address, err error) {
	if r.Context().Err() == nil {
		p.d.Log.Error("addon pages: file not served", "iid", a.iid, "file", a.file, "err", err)
	}
}

// isPage: f is a document, which a frame opens.
func isPage(f *v3store.UIFile) bool { return strings.HasPrefix(f.ContentType, "text/html") }

// fileHeaders puts the headers of f in place of the panel's own (server.SecurityHeaders), whose
// rules of framing and of origins are not the page's: its policy is §8.6's, ancestors who may
// frame it. The page's origin is opaque, so to load its own scripts, styles and fonts it needs
// them open to any origin.
func fileHeaders(h http.Header, f *v3store.UIFile, ancestors string) {
	h.Set("Content-Security-Policy", "sandbox allow-scripts; default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; "+
		"font-src 'self'; connect-src 'none'; frame-ancestors "+ancestors+"; base-uri 'none'; form-action 'none'")
	h.Del("X-Frame-Options") // names no origin but the file's own
	h.Del("Cross-Origin-Opener-Policy")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Content-Type", f.ContentType)
	h.Set("ETag", `"`+f.SHA256+`"`)
	keep := keepLoaded
	if isPage(f) {
		keep = keepPage
	}
	h.Set("Cache-Control", keep)
	h.Set("Vary", fetchDest+", "+fetchSite) // what a cache keeps for a page answers nothing else
}
