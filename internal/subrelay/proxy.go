package subrelay

import (
	"bytes"
	"container/list"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

type entry struct {
	body   []byte
	header http.Header
	until  time.Time
}

// reportSlots are the apps' reports the edge passes on to the panel at once; reportRetry is
// when one turned away for want of a slot may come again, in seconds. A report is no fetch:
// the app sends the next at its usual time, and loses nothing it needs.
const (
	reportSlots = 8
	reportRetry = "60"
)

// bodyWait is how long a client has to send a request's body (1 MiB at most) while it holds
// an upload or report slot.
const bodyWait = 10 * time.Second

// Proxy normally validates every profile with the panel. Bounded saved profiles
// are used only when the panel cannot answer, never in place of an explicit refusal.
type Proxy struct {
	upstream                *url.URL
	token, prefix           string
	client                  *http.Client
	mu                      sync.Mutex
	cache                   map[string]entry
	profiles                map[string]savedProfile
	profileBytes            int
	inflight                chan struct{}
	uploads                 chan struct{}
	reports                 chan struct{} // the mikan apps' reports (appReach), apart from the rest
	breaker                 breaker
	stats                   counters
	epoch                   uint64
	invalidated             map[string]uint64
	invalidationFloor       uint64
	activeProfiles          map[string]int
	profileLimit, byteLimit int
	profileLRU              list.List
	profilePaths            map[string]map[string]struct{}
	offlineRoaming          bool
	lastUpstreamWarning     time.Time
	trustedProxies          []netip.Prefix
	clientIPHeader          string
	relayProof              string
	authWarning             sync.Once
	revokedWarning          sync.Once
	offlineTTL              time.Duration
	bodyWait                time.Duration // bodyWait, unless a test shortens it
	// The last revocation check (credentialsRejected): until when its verdict stands, and
	// whether it found the key revoked.
	authCheckedUntil time.Time
	authRevoked      bool
	now              func() time.Time
}

func New(upstream, token, prefix string) (*Proxy, error) {
	u, err := url.Parse(upstream)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("upstream must be an HTTPS subscription-relay URL")
	}
	if token == "" || strings.ContainsAny(token, "\r\n") || prefix == "" || strings.ContainsAny(prefix, "/\\%?#") {
		return nil, fmt.Errorf("token and a single public path segment are required")
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/" + prefix + "/relay"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxResponseHeaderBytes = 64 << 10
	return &Proxy{upstream: u, token: token, prefix: "/" + prefix, client: &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, cache: map[string]entry{}, profiles: map[string]savedProfile{}, profilePaths: map[string]map[string]struct{}{}, invalidated: map[string]uint64{}, activeProfiles: map[string]int{}, profileLimit: maxProfiles, byteLimit: maxProfileBytes, inflight: make(chan struct{}, 16), uploads: make(chan struct{}, 16), reports: make(chan struct{}, reportSlots), offlineTTL: time.Hour, bodyWait: bodyWait, breaker: breaker{threshold: 3, cooldown: 10 * time.Second}, now: time.Now}, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.stats.requests.Add(1)
	if !strings.HasPrefix(r.URL.Path, p.prefix+"/") {
		http.NotFound(w, r)
		return
	}
	rel := strings.TrimPrefix(r.URL.Path, p.prefix)
	if !Allowed(r.Method, rel) {
		http.NotFound(w, r)
		return
	}
	// Query parameters can alter a response; only query-free assets enter the cache.
	cacheable := r.Method == http.MethodGet && Static(rel) && r.URL.RawQuery == ""
	if cacheable && p.serveCached(w, rel) {
		return
	}
	// A report holds a slot of the reports' own from its body to the panel's answer, and none
	// of those the profile fetches, payments and the Mini App share: a wave of reports is
	// turned away first, never them.
	report := r.Method == http.MethodPost && appReach(rel)
	if report {
		if !p.takeSlot(w, p.reports, reportRetry) {
			return
		}
		defer func() { <-p.reports }()
	}
	body, freeUpload, ok := p.requestBody(w, r, report)
	defer freeUpload()
	if !ok {
		return
	}
	req, err := p.upstreamRequest(r, rel, body)
	if err != nil {
		http.Error(w, "bad request", 400)
		return
	}
	if !report {
		if !p.takeSlot(w, p.inflight, "1") {
			return
		}
		defer func() { <-p.inflight }()
	}
	f := fetch{rel: rel, cacheable: cacheable}
	if profileRequest(r, rel) {
		f.key = p.profileCacheKey(req, r.Host)
	}
	if f.key == "" {
		p.stats.upstream.Add(1)
		p.relay(w, r, req, f)
		return
	}
	p.relayProfile(w, r, req, f)
}

// serveCached answers a request for an asset from the cache, while the copy there is fresh;
// false when there is none.
func (p *Proxy) serveCached(w http.ResponseWriter, rel string) bool {
	p.mu.Lock()
	e, ok := p.cache[rel]
	p.mu.Unlock()
	if !ok || !p.now().Before(e.until) {
		return false
	}
	write(w, e)
	return true
}

// takeSlot takes a place in slots for the request, or turns it away (busy) and says false.
func (p *Proxy) takeSlot(w http.ResponseWriter, slots chan struct{}, retry string) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		p.busy(w, retry)
		return false
	}
}

// requestBody reads the request's body, holding a slot of the uploads for it but in a report,
// which holds a slot of its own; free gives the slot back once the answer is relayed. When it
// cannot, it answers the client itself and says false.
func (p *Proxy) requestBody(w http.ResponseWriter, r *http.Request, report bool) (body []byte, free func(), ok bool) {
	free = func() {}
	bodyReader := r.Body
	if bodyReader == nil {
		bodyReader = http.NoBody
	}
	// HTTP/2 may supply a non-NoBody reader for an already-ended, zero-length stream.
	// Only requests which can contain bytes consume the separate bounded upload budget.
	if bodyReader == http.NoBody || r.ContentLength == 0 {
		return nil, free, true
	}
	if !report {
		if !p.takeSlot(w, p.uploads, "1") {
			return nil, free, false
		}
		free = func() { <-p.uploads }
	}
	body, ok = p.readBody(w, bodyReader)
	return body, free, ok
}

// upstreamRequest is r as it goes to the panel: the same method, path past the prefix, query
// and body.
func (p *Proxy) upstreamRequest(r *http.Request, rel string, body []byte) (*http.Request, error) {
	u := *p.upstream
	u.Path = strings.TrimRight(u.Path, "/") + rel
	u.RawPath, u.RawQuery = "", r.URL.RawQuery
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// Preserve custom response-rule inputs while removing credentials and proxy metadata.
	req.Header = forwardedHeaders(r.Header)
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("X-Mikan-Client-IP", p.clientIP(r))
	return req, nil
}

// fetch is what relay needs to know of a request: its path past the prefix, the key of its
// saved profile ("" for no profile) and the generation its fetch began in, and whether the
// answer may enter the assets' cache.
type fetch struct {
	rel, key   string
	generation uint64
	cacheable  bool
}

// relayProfile is relay of a profile: the breaker paces the fetches of profiles, and a saved
// copy answers in place of a panel that does not.
func (p *Proxy) relayProfile(w http.ResponseWriter, r *http.Request, req *http.Request, f fetch) {
	permit := p.beginProbe()
	if !permit.allowed {
		p.stats.skipped.Add(1)
		if p.offline(w, r, f.key) {
			return
		}
		w.Header().Set("Retry-After", "1")
		http.Error(w, "subscription service unavailable", 503)
		return
	}
	failed := false
	defer func() { p.finishProbe(permit, failed, r.Context().Err() != nil) }()
	p.stats.upstream.Add(1)
	var release func()
	f.generation, release = p.beginFetch(f.rel)
	defer release()
	failed = p.relay(w, r, req, f)
}

// relay sends req to the panel and its answer to the client, or a saved profile when the
// panel does not answer; failed says the panel failed it, for the breaker.
func (p *Proxy) relay(w http.ResponseWriter, r *http.Request, req *http.Request, f fetch) (failed bool) {
	resp, err := p.client.Do(req)
	if err != nil {
		p.stats.failures.Add(1)
		p.warnUpstreamUnavailable()
		if !p.offline(w, r, f.key) {
			http.Error(w, "subscription service unavailable", 502)
		}
		return true
	}
	defer resp.Body.Close()
	stripHopHeaders(resp.Header)
	authenticated, cacheAuthorized := p.relayAuth(resp.Header, f.rel)
	// 502, 503 and 504: the panel is down or out of reach, and the breaker counts them. A 500
	// is the panel failing this one request (one subscription's profile, say): the saved copy
	// answers it all the same, but the breaker leaves it out, or one broken profile would
	// shut the panel off for everybody.
	outage := resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504
	counted := false
	if outage || resp.StatusCode == http.StatusInternalServerError {
		failed, counted = outage, true
		p.stats.failures.Add(1)
		if p.offline(w, r, f.key) {
			return failed
		}
	}
	p.noteUnauthenticated(r, f.rel, resp.StatusCode, authenticated, cacheAuthorized)
	// Buffer before sending status so truncated/oversized upstream bodies become a 502.
	body, err := io.ReadAll(io.LimitReader(resp.Body, (8<<20)+1))
	if err != nil || len(body) > 8<<20 {
		if !counted {
			p.stats.failures.Add(1)
		}
		if !p.offline(w, r, f.key) {
			http.Error(w, "subscription service unavailable", 502)
		}
		return true
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		http.Error(w, "unexpected upstream redirect", 502)
		return failed
	}
	if r.Method == http.MethodPost && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// Read-only Mini App POSTs must not flush everybody's offline cache.
		if subscriber.MatchString(f.rel) {
			p.forget(f.rel, false)
		}
	}
	p.answer(w, resp, body, f, authenticated, cacheAuthorized)
	return failed
}

// relayAuth reads the panel's word on the relay's key from the headers of its answer: whether
// the panel knew the key (authenticated) and gave the proof that lets a profile be saved
// (cacheAuthorized). It drops what the panel says to drop, and aborts the request when the
// panel asks it to.
func (p *Proxy) relayAuth(h http.Header, rel string) (authenticated, cacheAuthorized bool) {
	authenticated = h.Get(RelayAuthHeader) == "1"
	proof := h.Get(RelayProofHeader)
	cacheAuthorized = authenticated && proof != "" && len(proof) <= 128
	if cacheAuthorized {
		p.mu.Lock()
		p.relayProof = proof
		p.mu.Unlock()
	}
	if !authenticated {
		return authenticated, cacheAuthorized
	}
	if h.Get(RelayActionHeader) == "drop" {
		p.forget(rel, false)
		panic(http.ErrAbortHandler)
	}
	for _, path := range strings.Split(h.Get(RelayInvalidateHeader), ",") {
		if profilePath(path) != "" {
			p.forget(path, false)
		}
	}
	return authenticated, cacheAuthorized
}

// noteUnauthenticated warns of an answer that came without the relay's authentication, and
// forgets the saved copies it makes stale: all of them when the key itself was rejected.
func (p *Proxy) noteUnauthenticated(r *http.Request, rel string, status int, authenticated, cacheAuthorized bool) {
	answered := status >= 200 && status < 300 || status >= 400 && status < 500
	if (!authenticated || !cacheAuthorized) && answered {
		p.authWarning.Do(func() {
			slog.Warn("subscription upstream omitted relay authentication metadata; check the key and proxy routing")
		})
	}
	if !authenticated && answered && p.credentialsRejected(r.Context()) {
		p.revokedWarning.Do(func() { slog.Warn("subscription relay credential rejected; check the dedicated key") })
		p.forget(rel, true)
	} else if status >= 400 && status < 500 || !authenticated && status >= 200 && status < 300 {
		p.forget(rel, false)
	}
}

// answer sends the panel's answer on to the client, and keeps it: a profile as its saved copy
// when the panel proved the relay's key (cacheAuthorized), an asset in the cache when the
// panel knew the key (authenticated).
func (p *Proxy) answer(w http.ResponseWriter, resp *http.Response, body []byte, f fetch, authenticated, cacheAuthorized bool) {
	h := resp.Header.Clone()
	for _, name := range []string{"Set-Cookie", "Server", RelayAuthHeader, RelayProofHeader, RelayNonceHeader, RelayActionHeader, RelayInvalidateHeader, "X-Mikan-Relay-Error"} {
		h.Del(name)
	}
	e := entry{body: body, header: h, until: p.now().Add(5 * time.Minute)}
	if f.key != "" && resp.StatusCode == 200 && cacheAuthorized {
		p.remember(f.key, f.rel, e, f.generation)
	}
	if f.cacheable && authenticated && resp.StatusCode == 200 && len(body) <= 1<<20 {
		p.mu.Lock()
		if len(p.cache) >= 128 {
			clear(p.cache)
		}
		p.cache[f.rel] = e
		p.mu.Unlock()
	}
	for name, values := range h {
		w.Header()[name] = values
	}
	// CDN caches must not store a profile, even when the upstream forgot the header.
	if !Static(f.rel) {
		w.Header().Set("Cache-Control", "private, no-store")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, bytes.NewReader(body))
}

func write(w http.ResponseWriter, e entry) {
	for name, values := range e.header {
		w.Header()[name] = values
	}
	_, _ = w.Write(e.body)
}

// readBody reads a request's body, at most 1 MiB and within bodyWait; when it cannot, it
// answers the client itself and says false.
func (p *Proxy) readBody(w http.ResponseWriter, body io.ReadCloser) ([]byte, bool) {
	// A client that sent its body slowly would hold its slot until the server's ReadTimeout
	// and keep the others' unbind or app state out. A writer with no deadlines (a test's
	// recorder) leaves that to the server.
	err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(p.bodyWait))
	if err != nil && !errors.Is(err, http.ErrNotSupported) {
		slog.Debug("subscription relay: request body deadline", "err", err)
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, body, 1<<20))
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		return raw, true
	case errors.As(err, &tooLarge):
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
	case errors.Is(err, os.ErrDeadlineExceeded):
		http.Error(w, "request timeout", http.StatusRequestTimeout)
	default:
		http.Error(w, "bad request", 400)
	}
	return nil, false
}

// busy turns a request away for want of a slot; retry says in how many seconds to come again.
func (p *Proxy) busy(w http.ResponseWriter, retry string) {
	p.stats.rejected.Add(1)
	w.Header().Set("Retry-After", retry)
	http.Error(w, "subscription service busy", 503)
}

// Outage traffic must not turn stderr into an unbounded per-request work queue.
func (p *Proxy) warnUpstreamUnavailable() {
	now := p.now()
	p.mu.Lock()
	emit := p.lastUpstreamWarning.IsZero() || now.Sub(p.lastUpstreamWarning) >= time.Minute || now.Before(p.lastUpstreamWarning)
	if emit {
		p.lastUpstreamWarning = now
	}
	p.mu.Unlock()
	if emit {
		slog.Warn("subscription upstream unavailable", "status", 502)
	}
}
