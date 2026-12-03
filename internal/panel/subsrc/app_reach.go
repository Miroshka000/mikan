package subsrc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"mikan/internal/panel/auth"
	"mikan/internal/panel/devreport"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/server"
	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"
)

// Reports takes what the mikan apps report of their servers (devreport.Book).
type Reports interface {
	// On says whether the panel takes the reports at all (settings.DeviceReports).
	On(ctx context.Context) (bool, error)
	// Check says, counting nothing, whether a report of the device from n would count now.
	Check(user int64, hwid string, n devreport.Network) devreport.Ticket
	// Record counts a report mapped to the panel's inbounds.
	Record(ctx context.Context, r devreport.Report) (devreport.Ticket, error)
}

// The reports a subscription may send: reachLimit in reachWindow, its devices together;
// past them it waits reachWindow, longer each time again, up to an hour.
const (
	reachLimit  = 30
	reachWindow = 10 * time.Minute
)

const (
	reachSweepEvery = time.Minute // how often the limiter forgets the subscriptions gone quiet
	reachMaxBody    = 64 << 10    // the most bytes a report's body may take
	reachMaxName    = 256         // the longest server name a report may give, in bytes
	reachMaxMs      = 60_000      // the longest latency a check that got through may tell
	// reachSkew is how far past the panel's clock a profile's time may be: the app's own
	// clock where the answer had no Date.
	reachSkew = 10 * time.Minute
)

// appReports is what the handler keeps for POST /<token>/app/reach.
type appReports struct {
	book  Reports       // nil: the path is not served
	limit *auth.Limiter // by user id
	sweep atomic.Int64  // unix seconds of the limiter's next sweep
}

// SetReports takes the mikan apps' reports of their servers (POST /<token>/app/reach);
// without it the path is answered as an unknown one.
func (h *Handler) SetReports(r Reports) {
	h.reports.book = r
	h.reports.limit = auth.NewLimiter(reachLimit, reachWindow, reachWindow, time.Hour)
}

// reachRequest is a report as the app sends it: where the device is, when it got the profile
// it checked, and how each server of that profile answered it.
type reachRequest struct {
	Network devreport.RawNetwork `json:"network"`
	// ProfileAt is when the app got its profile, unix seconds: the Date of the answer that
	// brought it, the panel's clock. A server changed after it may be dialed another way now
	// at the same address, port and name: other keys, another path.
	ProfileAt float64       `json:"profile_at"`
	Results   []reachResult `json:"results"`
}

// reachResult is one server of the app's profile as the app checked it.
type reachResult struct {
	Proxy  string `json:"proxy"`  // the server's name in the profile
	Server string `json:"server"` // the address the app dialed, as the profile gives it
	Port   int    `json:"port"`
	SNI    string `json:"sni"`    // the TLS name the app sent; required where the profile gives one
	Result string `json:"result"` // a devreport.Outcome; a word the panel does not know is other
	// Ms is how long a check that got through took, in milliseconds; a timer's fraction is
	// rounded.
	Ms float64 `json:"ms"`
}

// reachAnswer is what the panel answers a report it read.
type reachAnswer struct {
	Accepted int `json:"accepted"` // results mapped to the panel's servers
	// Stale are results of a server the profile gives another way now: the app should fetch
	// the subscription again.
	Stale   int   `json:"stale"`
	Ignored int   `json:"ignored"` // results of no server of the profile, or not readable
	Counted bool  `json:"counted"` // the report went into the sums (devreport.Ticket)
	Next    int64 `json:"next"`    // seconds until the next report
}

// appReach answers POST /<token>/app/reach: one device's checks of the servers of its
// profile, mapped to the panel's inbounds through the profile its subscription gives it
// now. Without the reports (SetReports) or with their switch off the path is the plain 404
// of one the panel does not serve. Nothing of the request is logged: no token, device or
// network; a fault that stands is logged once an hour.
func (h *Handler) appReach(w http.ResponseWriter, r *http.Request, c appCall) {
	if h.reports.book == nil {
		reachNotServed(w)
		return
	}
	on, err := h.reports.book.On(r.Context())
	if err != nil {
		h.warn("device_reports/switch", "subs: the device reports switch was not read", "err", err)
		appFail(w, http.StatusInternalServerError, "internal")
		return
	}
	if !on {
		reachNotServed(w)
		return
	}
	if !h.reachAllowed(w, c.u.ID) {
		return
	}
	body, ok := reachRead(w, r, h.now())
	if !ok {
		return
	}
	h.reachReport(w, r, c, body)
}

// reachNotServed is the plain 404 of a path the panel does not serve, without the headers
// serveApp gives the answers of the apps' endpoints.
func reachNotServed(w http.ResponseWriter) {
	w.Header().Del("Cache-Control")
	server.NotFound(w)
}

// reachAllowed counts a report of the user's subscription against its allowance; false once
// it answered one past it with 429 and when to come back.
func (h *Handler) reachAllowed(w http.ResponseWriter, user int64) bool {
	now := h.now()
	sweep := &h.reports.sweep
	if next := sweep.Load(); now.Unix() >= next && sweep.CompareAndSwap(next, now.Add(reachSweepEvery).Unix()) {
		h.reports.limit.Sweep(now)
	}
	ok, wait, _ := h.reports.limit.Reserve(strconv.FormatInt(user, 10), now)
	if !ok {
		w.Header().Set("Retry-After", strconv.FormatInt(reachSeconds(wait), 10))
		appFail(w, http.StatusTooManyRequests, "too_many_requests")
	}
	return ok
}

// reachRead reads a report's body; false once it answered one it cannot take: not JSON, too
// large, with no results or too many, or without the time of its profile, or with one past
// now (a clock's milliseconds, say). Fields it does not know are left alone.
func reachRead(w http.ResponseWriter, r *http.Request, now time.Time) (reachRequest, bool) {
	var body reachRequest
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		appFail(w, http.StatusBadRequest, "bad_request")
		return body, false
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, reachMaxBody))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		appFail(w, http.StatusRequestEntityTooLarge, "too_large")
		return body, false
	}
	if err == nil {
		err = json.Unmarshal(raw, &body)
	}
	if err != nil || len(body.Results) == 0 || len(body.Results) > devreport.MaxResults ||
		body.ProfileAt < 1 || body.ProfileAt > float64(now.Add(reachSkew).Unix()) {
		appFail(w, http.StatusBadRequest, "bad_request")
		return body, false
	}
	return body, true
}

// reachReport takes the report of the device that asks: the book says first whether it
// would count, so that one that will not costs no profile; one that would is mapped to the
// panel's inbounds and recorded.
func (h *Handler) reachReport(w http.ResponseWriter, r *http.Request, c appCall, body reachRequest) {
	ctx := r.Context()
	u, hwid := c.u, c.hwid
	if !domain.ValidHWID(hwid) {
		hwid = ""
	}
	n := devreport.NormalizeNetwork(body.Network)
	t := h.reports.book.Check(u.ID, hwid, n)
	if !t.Counted {
		appJSON(w, http.StatusOK, reachAnswer{Next: reachSeconds(t.Next)})
		return
	}
	served, ins, err := h.reachServed(ctx, r, u)
	if err != nil {
		h.warn("device_reports/map", "subs: device report not mapped", "user", u.ID, "err", err)
		appFail(w, http.StatusInternalServerError, "internal")
		return
	}
	accepted, out := reachMap(body.Results, served, ins, int64(body.ProfileAt))
	if len(accepted) > 0 {
		if t, err = h.reports.book.Record(ctx, devreport.Report{User: u.ID, HWID: hwid, Network: n, Results: accepted}); err != nil {
			h.warn("device_reports/record", "subs: device report not recorded", "user", u.ID, "err", err)
			appFail(w, http.StatusInternalServerError, "internal")
			return
		}
		out.Counted = t.Counted
	}
	out.Next = reachSeconds(t.Next)
	appJSON(w, http.StatusOK, out)
}

// reachServed are the panel's servers of the profile the reporting device would get now, by
// their names, and the panel's inbounds by id: the answer to its fetch made by the code that
// answers one (serve.Handler.Preview), which binds no device and records nothing. None when
// that answer holds no server of the panel (a response rule or a stub answered), and none
// for a subscription that cannot connect: its nodes turn its devices away whatever the way.
// An error when the panel failed to make the answer, as the fetch itself would fail.
func (h *Handler) reachServed(ctx context.Context, r *http.Request, u db.User) (map[string]submodel.Proxy, map[int64]db.Inbound, error) {
	cfg, err := h.cfg(ctx)
	if err != nil {
		return nil, nil, err
	}
	sub, err := h.subscriptionOf(ctx, u, cfg)
	if err != nil {
		return nil, nil, err
	}
	sub.dry = true
	p := h.profiles.Preview(sub, reachFetch(r, u.SubToken))
	if p.Status == http.StatusInternalServerError {
		return nil, nil, errors.New("the profile was not made")
	}
	if !domain.CanConnect(domain.State(u, sub.grants.Main(u.ID), h.now())) {
		return nil, nil, nil
	}
	ins := make(map[int64]db.Inbound, len(sub.reach.all))
	for _, in := range sub.reach.all {
		ins[in.ID] = in
	}
	served := map[string]submodel.Proxy{}
	for _, px := range p.Served {
		if _, dup := served[px.Name]; px.Inbound != 0 && !dup {
			served[px.Name] = px
		}
	}
	return served, ins, nil
}

// reachFetch is the fetch of the subscription of token that r stands for: the same
// device's headers, address and host, without the report's body and what describes it.
func reachFetch(r *http.Request, token string) *http.Request {
	get := r.Clone(r.Context())
	get.Method = http.MethodGet
	get.URL = &url.URL{Path: "/" + token}
	get.RequestURI = get.URL.Path
	get.Body, get.GetBody, get.ContentLength, get.TransferEncoding = http.NoBody, nil, 0, nil
	for _, name := range []string{"Accept", "Content-Type", "Content-Length"} {
		get.Header.Del(name)
	}
	return get
}

// reachMap maps a report's results to the panel's inbounds: served are the profile's servers
// by name, ins the inbounds by id, profileAt when the app got the profile it checked (unix
// seconds). A result is ignored when it is not readable, names its server twice or names
// none of the profile, and stale when its server is dialed another way now; the rest are
// accepted, in the report's order.
func reachMap(results []reachResult, served map[string]submodel.Proxy, ins map[int64]db.Inbound, profileAt int64) ([]devreport.Result, reachAnswer) {
	var out []devreport.Result
	var a reachAnswer
	seen := map[string]bool{}
	transport := map[int64]string{} // by inbound: each inbound's template is read once
	for _, res := range results {
		outcome, ok := devreport.ParseOutcome(res.Result)
		p, known := served[res.Proxy]
		in, ours := ins[p.Inbound]
		repeated := seen[res.Proxy]
		seen[res.Proxy] = true
		switch {
		case !ok || res.Proxy == "" || len(res.Proxy) > reachMaxName || res.Server == "" || res.Port == 0 || repeated || !known || !ours:
			a.Ignored++
		case res.SNI == "" && reachSNI(p) != "":
			a.Ignored++ // which name the app sent is not told: the check may be of an older one
		case reachStale(res, p, in, profileAt):
			a.Stale++
		default:
			if _, read := transport[in.ID]; !read {
				transport[in.ID] = domain.InboundNetwork(in)
			}
			a.Accepted++
			out = append(out, devreport.Result{Inbound: p.Inbound, Node: p.Node, Transport: transport[in.ID], Outcome: outcome, Ms: reachMs(outcome, res.Ms)})
		}
	}
	return out, a
}

// reachStale: the result is of a server the profile dials another way now: its inbound
// changed after the app got its profile (profileAt, unix seconds), or it is at another
// address, at a port that is neither its own nor of its Hysteria2 range, or with another TLS
// name. An inbound's change may keep all three (new keys, another path): the app that checks
// the old way fails where the new way works, and its failure tells nothing of a block.
func reachStale(res reachResult, p submodel.Proxy, in db.Inbound, profileAt int64) bool {
	if in.UpdatedAt > profileAt || !strings.EqualFold(res.Server, p.Server) || !reachPort(res.Port, p) {
		return true
	}
	sni := reachSNI(p)
	return sni != "" && !strings.EqualFold(res.SNI, sni)
}

// reachSNI is the TLS name the profile gives p; "" for none.
func reachSNI(p submodel.Proxy) string {
	if p.TLS == nil {
		return ""
	}
	return p.TLS.SNI
}

// reachPort: the server is dialed at port, its own or one of its Hysteria2 range.
func reachPort(port int, p submodel.Proxy) bool {
	if port == p.Port {
		return true
	}
	lo, hi, ok := domain.ParsePort(p.Ports)
	return ok && lo <= port && port <= hi
}

// reachMs is the latency of a check that got through, in whole milliseconds, when it reads
// as one; 0 otherwise.
func reachMs(o devreport.Outcome, ms float64) int {
	n := math.Round(ms)
	if o != devreport.OK || n < 1 || n > reachMaxMs {
		return 0
	}
	return int(n)
}

// reachSeconds is d in whole seconds, rounded up: an app told to wait never comes back early.
func reachSeconds(d time.Duration) int64 { return int64((d + time.Second - 1) / time.Second) }
