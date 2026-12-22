package server

import (
	"net/http"
	"path"
	"strings"
	"sync/atomic"

	"mikan/internal/frontpage"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
)

// Server routes by the first path segment: the secret admin path, the subscription
// path, or nothing. Everything else gets the same bare 404, so a scanner cannot tell
// a panel from any other HTTPS endpoint.
type Server struct {
	paths  atomic.Pointer[settings.Paths]
	admin  http.Handler
	sub    http.Handler
	relay  func(http.ResponseWriter, *http.Request) bool // dedicated subscription key only, on the panel listener
	legacy http.Handler                                  // the old panel's links (settings.Paths.Legacy); nil: none
	site   http.Handler                                  // every other path (OwnSite); nil: NotFound
	hsts   atomic.Pointer[func() bool]
	// hello answers a node's hello and says so; whatever it does not answer is served
	// like any unknown path (see nodehello). nil: none.
	hello func(w http.ResponseWriter, r *http.Request) bool
	// self answers the panel's own probe of its address (selfaddr) the same way. nil: none.
	self func(w http.ResponseWriter, r *http.Request) bool
	// pages are the addons' pages, on the panel listener alone; nil: none.
	pages AddonPages
}

// AddonPages are the pages of the addons in the admin panel (uiserve.Pages).
type AddonPages interface {
	// ServeFallback answers a frame of the admin panel at the pages' path on the panel's own
	// address and says so; whatever it does not answer it leaves untouched, the headers
	// included, and that is served like any unknown path.
	ServeFallback(w http.ResponseWriter, r *http.Request) bool
	// FrameSources are the origins besides the panel's own the admin panel may frame. They are
	// asked for every answer, so a change of them holds from the next one.
	FrameSources() []string
}

// SetSubscriptionRelay installs the authenticated mikan-sub endpoint.
func (s *Server) SetSubscriptionRelay(h func(http.ResponseWriter, *http.Request) bool) { s.relay = h }

// SetHello takes the handler of the nodes' hellos.
func (s *Server) SetHello(h func(w http.ResponseWriter, r *http.Request) bool) { s.hello = h }

// SetSelf takes the handler of the panel's own probes of its address.
func (s *Server) SetSelf(h func(w http.ResponseWriter, r *http.Request) bool) { s.self = h }

// SetAddonPages takes the addons' pages.
func (s *Server) SetAddonPages(p AddonPages) { s.pages = p }

// SetLegacy takes the handler of the old panel's subscription links.
func (s *Server) SetLegacy(h http.Handler) { s.legacy = h }

// SetSite takes the handler of the paths the panel does not own (OwnSite).
func (s *Server) SetSite(h http.Handler) { s.site = h }

func New(admin, sub http.Handler) *Server {
	s := &Server{admin: admin, sub: sub}
	s.paths.Store(&settings.Paths{})
	return s
}

func (s *Server) SetPaths(p settings.Paths) { s.paths.Store(&p) }

// SetHSTS makes the answers tell browsers to use HTTPS for this host from now on, while on
// says so. Only for a panel that serves TLS itself, and only while its certificate is one
// browsers trust: a browser that remembers HSTS offers no way past a certificate warning,
// so a panel that falls back to its self-signed certificate (a renewal that failed, a
// custom one that expired) would lock its admin out. nil: never.
func (s *Server) SetHSTS(on func() bool) {
	if on == nil {
		s.hsts.Store(nil)
		return
	}
	s.hsts.Store(&on)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.serve(w, r, true) }

// SubOnly serves the subscription path alone, for the subscription port: the admin panel
// is not there, and its path gets the same 404 as any other.
func (s *Server) SubOnly() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serve(w, r, false) })
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request, admin bool) {
	SecurityHeaders(w.Header())
	if on := s.hsts.Load(); on != nil && (*on)() {
		w.Header().Set("Strict-Transport-Security", HSTSValue)
	}
	p := r.URL.Path
	// Reject non-canonical paths ("//", "/./", "/../") instead of guessing what they mean.
	if p == "" || p[0] != '/' || (path.Clean(p) != p && path.Clean(p)+"/" != p) {
		s.other(w, r)
		return
	}
	seg, rest, _ := strings.Cut(p[1:], "/")
	paths := s.paths.Load()
	switch {
	case admin && s.relay != nil && paths.Sub != "" && secure.Equal(seg, paths.Sub) && strings.HasPrefix(rest, "relay/"):
		r2 := r.Clone(r.Context())
		r2.URL.Path, r2.URL.RawPath = strings.TrimPrefix(rest, "relay"), ""
		if !s.relay(w, r2) {
			// Without the key it is one more path under the subscriptions: their handler
			// answers it as it answers any other one it does not know.
			s.forward(w, r, s.sub, seg, rest, p)
		}
	case admin && seg != "" && paths.Admin != "" && secure.Equal(seg, paths.Admin):
		s.allowFrames(w.Header())
		s.forward(w, r, s.admin, seg, rest, p)
	case seg != "" && paths.Sub != "" && secure.Equal(seg, paths.Sub):
		s.forward(w, r, s.sub, seg, rest, p)
	case admin && s.pages != nil && s.pages.ServeFallback(w, r):
	case s.legacy != nil && paths.Legacy != "" && strings.HasPrefix(p, "/"+paths.Legacy+"/"):
		// The old panel's links: on every port, as the old panel had them on its own.
		r2 := r.Clone(r.Context())
		r2.URL.Path = p[len(paths.Legacy)+1:]
		r2.URL.RawPath = ""
		s.legacy.ServeHTTP(w, r2)
	case s.hello != nil && s.hello(w, r):
	case s.self != nil && s.self(w, r):
	default:
		s.other(w, r)
	}
}

// allowFrames lets the admin panel frame the addons' pages where they are now. Their domain is
// named to the admin panel alone: the policy of every other answer (SecurityHeaders), the one
// to a stranger included, frames the panel's own origin and says nothing of it.
func (s *Server) allowFrames(h http.Header) {
	if s.pages != nil {
		h.Set("Content-Security-Policy", contentPolicy(s.pages.FrameSources()))
	}
}

func (s *Server) other(w http.ResponseWriter, r *http.Request) {
	if s.site == nil {
		NotFound(w)
		return
	}
	s.site.ServeHTTP(w, r)
}

func (s *Server) forward(w http.ResponseWriter, r *http.Request, h http.Handler, seg, rest, full string) {
	if !strings.HasPrefix(full[1+len(seg):], "/") {
		// "/<secret>" without the trailing slash: relative asset URLs need the slash.
		http.Redirect(w, r, "/"+seg+"/", http.StatusFound)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + rest
	r2.URL.RawPath = ""
	h.ServeHTTP(w, r2)
}

// HSTSValue: a year, for this host only. includeSubDomains and preload are left out: the
// panel does not know what else the host's domain serves.
const HSTSValue = "max-age=31536000"

// contentPolicy is the Content-Security-Policy of the panel's own pages, which may frame its
// origin and the origins of frames.
func contentPolicy(frames []string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; frame-src " +
		strings.Join(append([]string{"'self'"}, frames...), " ") + "; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'"
}

func SecurityHeaders(h http.Header) {
	h.Set("Content-Security-Policy", contentPolicy(nil))
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=(), usb=()")
}

// FrameCSP is the policy of an addon's admin pages (docs/pipeline/addons.md, section 9). The
// sandbox gives the frame an opaque origin even when it is opened directly: no cookies, no
// storage, no admin API, no parent, no navigation of the top window.
const FrameCSP = "sandbox allow-scripts; default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'self'; base-uri 'none'; form-action 'none'; object-src 'none'"

// FrameHeaders replace SecurityHeaders' framing rules for an addon's pages: the admin panel
// may frame them, and CORP is cross-origin because the opaque frame could not load its
// own scripts with same-origin. nosniff and no-referrer stay.
func FrameHeaders(h http.Header) {
	h.Set("Content-Security-Policy", FrameCSP)
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("Cross-Origin-Resource-Policy", "cross-origin")
}

// NotFound is the plain 404 (frontpage.NotFound).
func NotFound(w http.ResponseWriter) { frontpage.NotFound(w) }
