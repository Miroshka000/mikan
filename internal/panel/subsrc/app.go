package subsrc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"sync/atomic"
	"time"

	"mikan/internal/panel/auth"
	"mikan/internal/panel/server"
	"mikan/internal/panel/store/db"
	"mikan/internal/sub/apps"
)

// The endpoints of mikan's own apps, MikanApp and Kabosu, under the subscription's link:
// "/<token>/app/<name>". The token is the bearer, as it is for the page. An app is no browser:
// in place of the page's same-site check every request carries X-Mikan-App (apps.OwnHeader),
// which a browser sends from another site only after asking the panel, and the panel never lets
// it. A request without it, one a browser marks as another site's, an unknown token, method or
// name: the ordinary 404, the same as for any path the panel does not serve. The device that asks
// is X-Hwid, as for device binding (serve.Device). Every answer is not to be kept, and is JSON
// but for a 204.
//
//	GET  state                  the subscription as the app shows it (app_state.go)
//	GET  changes                whether the app's servers changed since a version (app_changes.go)
//	POST devices/<id>/unbind    unbinds a device by the page's rules (app_unbind.go)
//	POST report                 a problem report: the subscriber's words and the app's logs (app_report.go)
//	POST reach                  how the servers of the device's profile answer it (app_reach.go)

// appCall is one request of mikan's own app, past the checks every one of them passes.
type appCall struct {
	u db.User // the subscription the link's token names
	// conn is the count of the changes of what u may connect to of its own (sub_conn_users), read
	// with u in one statement: the version of u's servers is made of it (connVersionOf).
	conn int64
	own  apps.Own // the app, as X-Mikan-App names it
	hwid string   // X-Hwid: the device that asks; "" when the app sends none
	// device is the device the path names (devices/<id>/unbind); 0 for the other endpoints.
	device int64
}

// The requests one subscription may make in a minute, its devices together, past which they are
// answered 429 with Retry-After. A report has limits of its own (app_report.go).
const (
	appStatePerMinute   = 20
	appChangesPerMinute = 30
)

// appSide is what the endpoints of the apps keep between requests.
type appSide struct {
	stateLimit, changesLimit *auth.Limiter // by subscription
	// reportTries are the reports of a subscription read in the last hour, and reportSlots the
	// reports read at one time, all subscriptions together (app_report.go).
	reportTries *auth.Limiter
	reportSlots chan struct{}
	// changesSlots are the profiles made at one time for the questions of changes
	// (app_changes.go).
	changesSlots chan struct{}
	sweep        atomic.Int64 // when the limiters are swept next, unix seconds
	// watch is the connections' version the held requests of changes wait on (app_changes.go).
	watch *connWatch
	// notice tells the admin of a problem report (SetReportNotice); nil: nobody is told.
	notice func(ctx context.Context, u db.User, r db.AppReport)
}

func newAppSide() *appSide {
	return &appSide{
		stateLimit:   auth.NewLimiter(appStatePerMinute, time.Minute, time.Minute, time.Minute),
		changesLimit: auth.NewLimiter(appChangesPerMinute, time.Minute, time.Minute, time.Minute),
		reportTries:  auth.NewLimiter(reportTriesPerHour, time.Hour, time.Hour, time.Hour),
		reportSlots:  make(chan struct{}, reportsAtOnce),
		changesSlots: make(chan struct{}, changesAtOnce),
		watch:        newConnWatch(),
	}
}

// RunAppWatch keeps the connections' version the held requests of changes wait on, until ctx is
// done, and moves it when a node's certificate pin changes. Without it a held request finds a
// change at the end of its wait.
func (h *Handler) RunAppWatch(ctx context.Context) {
	h.ownApps.watch.run(ctx, h.st.Q, h.cfg, h.log)
}

var appDevicePath = regexp.MustCompile(`^devices/([0-9]{1,18})/unbind$`)

// appRoute is an endpoint of the apps.
type appRoute func(h *Handler, w http.ResponseWriter, r *http.Request, c appCall)

// appRouteOf is the endpoint of method and name, and the device a devices/<id>/unbind names;
// nil: no endpoint.
func appRouteOf(method, name string) (appRoute, int64) {
	switch {
	case method == http.MethodGet && name == "state":
		return (*Handler).appState, 0
	case method == http.MethodGet && name == "changes":
		return (*Handler).appChanges, 0
	case method == http.MethodPost && name == "report":
		return (*Handler).appReport, 0
	case method == http.MethodPost && name == "reach":
		return (*Handler).appReach, 0
	case method == http.MethodPost:
		if m := appDevicePath.FindStringSubmatch(name); m != nil {
			id, err := strconv.ParseInt(m[1], 10, 64)
			if err == nil && id > 0 {
				return (*Handler).appUnbind, id
			}
		}
	}
	return nil, 0
}

// serveApp answers "/<token>/app/<name>": the checks every request of the apps passes, then its
// endpoint.
func (h *Handler) serveApp(w http.ResponseWriter, r *http.Request, token, name string) {
	route, device := appRouteOf(r.Method, name)
	own, ok := apps.ParseOwn(r.Header.Get(apps.OwnHeader))
	if route == nil || !ok || len(token) != 24 || server.FetchSite(r.Header, r.Host) == server.SiteCross {
		server.NotFound(w)
		return
	}
	row, err := h.st.Q.GetSubConnUser(r.Context(), token)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		server.NotFound(w)
		return
	case err != nil:
		internalError(w)
		return
	}
	h.sweepAppLimits()
	w.Header().Set("Cache-Control", "no-store")
	route(h, w, r, appCall{u: row.User, conn: row.Conn, own: own, hwid: r.Header.Get("X-Hwid"), device: device})
}

// sweepAppLimits drops the limiters' idle entries, once a minute.
func (h *Handler) sweepAppLimits() {
	now := h.now()
	if next := h.ownApps.sweep.Load(); now.Unix() >= next && h.ownApps.sweep.CompareAndSwap(next, now.Unix()+60) {
		h.ownApps.stateLimit.Sweep(now)
		h.ownApps.changesLimit.Sweep(now)
		h.ownApps.reportTries.Sweep(now)
	}
}

// appLimited counts the request against l, by its subscription: false lets it through; true has
// answered 429 too_many_requests with Retry-After.
func (h *Handler) appLimited(w http.ResponseWriter, l *auth.Limiter, c appCall) bool {
	ok, wait, _ := l.Reserve("user:"+strconv.FormatInt(c.u.ID, 10), h.now())
	if ok {
		return false
	}
	w.Header().Set("Retry-After", strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10))
	appFail(w, http.StatusTooManyRequests, "too_many_requests")
	return true
}

// appJSON answers v as JSON with the status.
func appJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// appFail answers {"code": code} with the status: why the app is refused. The codes are the
// apps' to read, not the web's: they are passed here, never as a Code field (TestErrorCodesHaveTexts
// asks a text of every one of those).
func appFail(w http.ResponseWriter, status int, code string) {
	appJSON(w, status, map[string]string{"code": code})
}

// readAppBody reads a request's JSON body into in, at most limit bytes. false has answered: 413
// too_large past the limit, 400 bad_request for a body that is not JSON.
func readAppBody(w http.ResponseWriter, r *http.Request, limit int64, in any) bool {
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" {
		appFail(w, http.StatusBadRequest, "bad_request")
		return false
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(in)
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		appFail(w, http.StatusRequestEntityTooLarge, "too_large")
		return false
	case err != nil:
		appFail(w, http.StatusBadRequest, "bad_request")
		return false
	}
	return true
}
