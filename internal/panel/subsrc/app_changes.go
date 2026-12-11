package subsrc

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/store/db"
	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/serve"
	"mikan/internal/subrelay"
)

// GET changes?since=<version>&wait=<seconds>&format=<format> tells the app whether the servers
// of its profile changed since the version it holds (serve.ConnVersion: X-Mikan-Conn of its
// last fetch), so that it fetches the subscription again at once, not at its next update:
//
//	{"changed": true, "version": "1796256000123004.0f9e8d7c6b5a4932", "next": 0}
//
// The version is made of the connections' counter, which the database moves with every change of
// what all clients connect to (migration 0090; connWatch for the nodes' certificate pins), of the
// count of the changes of what this client may connect to of its own (migration 0100;
// connVersionOf), and of the fingerprint of the servers this app's fetch would hold: a move that
// changed nothing of them is no change. While the counters stay the app's, the answer is theirs
// alone; past them the profile is made as for a preview. version is what the app holds from then
// on. A request that reached the panel itself may be held up to ?wait= seconds for a change of
// the connections' counter, and is answered by the count its client had when it came: a change
// of the client's own is told at the app's next question, which comes at once after a hold. One
// through mikan-sub is answered at once, its edge has few upstream slots. next is the seconds the
// app waits before it asks again: 0 when it was held or something changed.
const (
	changesMaxWait = 20 // seconds a request is held at most
	changesNext    = 30 // seconds an app waits after an answer that was not held
	// When the version moves, every held request looks again, each at its own moment within a
	// spread that grows with how many are held, changesSpreadEach for each, from changesSpread up
	// to changesSpreadMax. Past the counter a look makes the app's profile, and changesAtOnce
	// of those are made at one time: a move must not take up the database's connections, which
	// every fetch, the page, the bot and the admin share.
	changesSpread     = time.Second
	changesSpreadEach = 5 * time.Millisecond
	changesSpreadMax  = 10 * time.Second
	changesAtOnce     = 4
	connWatchTick     = 2 * time.Second // how often the watcher reads the version
	connWatchWarn     = time.Minute     // a version that cannot be read is logged at most this often
	// connOwnSpan: the version of a client's servers is the connections' counter times
	// connOwnSpan, with the count of the client's own changes after it, modulo connOwnSpan
	// (connVersionOf). The counter goes first: once it moves, for a change of what all clients
	// connect to or once after a restore (store's installRoutines), the version passes every one
	// handed out before, whatever count the restore brought back. The count tells the client's
	// own changes apart unless connOwnSpan of them come between two questions of its app.
	connOwnSpan = 1000
)

// connVersionOf is the version of the servers of a client whose own changes number own
// (db.GetSubConnUserRow.Conn) at the connections' counter version.
func connVersionOf(version, own int64) int64 { return version*connOwnSpan + own%connOwnSpan }

// changesAnswer is the answer of GET changes.
type changesAnswer struct {
	Changed bool   `json:"changed"`
	Version string `json:"version"`
	Next    int    `json:"next"`
}

// errConnPreview: the profile of the app's fetch could not be made, for a reason the preview
// keeps to itself (serve answers it a bare 500).
var errConnPreview = errors.New("the profile of the fetch was not made")

// appChanges answers GET changes: whether the servers of the app's profile changed since the
// version it holds (?since=), held up to ?wait= seconds for a change.
func (h *Handler) appChanges(w http.ResponseWriter, r *http.Request, c appCall) {
	if h.appLimited(w, h.ownApps.changesLimit, c) {
		return
	}
	q := r.URL.Query()
	ask := connAsk{h: h, r: r, u: c.u, conn: c.conn, format: q.Get("format")}
	wait := changesWait(q.Get("wait"))
	hold := wait > 0 && !subrelay.IsRelay(r.Context())
	moved := h.ownApps.watch.next() // taken first: a move while it is looked at wakes the hold
	version, changed, err := ask.now(q.Get("since"))
	if err == nil && hold && !changed {
		version, changed, err = ask.hold(version, wait, moved)
	}
	switch {
	case r.Context().Err() != nil:
		return // the app hung up
	case err != nil:
		h.log.Warn("subs: the changes of an app's servers are not worked out", "user", c.u.ID, "err", err)
		appFail(w, http.StatusInternalServerError, "internal")
		return
	}
	next := changesNext
	if hold || changed {
		next = 0
	}
	appJSON(w, http.StatusOK, changesAnswer{Changed: changed, Version: version, Next: next})
}

// changesWait is how long a request may be held, of ?wait=: whole seconds, changesMaxWait at
// most; anything else (none, a fraction, a negative number) is 0.
func changesWait(s string) time.Duration {
	n, err := strconv.Atoi(s)
	if errors.Is(err, strconv.ErrRange) && n > 0 {
		err = nil // too big for an int is past the most too
	}
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(min(n, changesMaxWait)) * time.Second
}

// connAsk is an app's question of GET changes: its request, its subscription with the count of
// its own changes (appCall.conn) and the format of its fetch (?format=, "" for the one its
// User-Agent asks).
type connAsk struct {
	h      *Handler
	r      *http.Request
	u      db.User
	conn   int64
	format string
}

// now is the version of the app's servers now, and whether it differs from since's; a since
// that is no version (none, a bad one) is a change. While since's version is the client's at the
// config's counter (the panel's cache rebuilds it once the counter moved) the servers are taken
// to be the same; past it they are made (served).
func (a connAsk) now(since string) (string, bool, error) {
	cfg, err := a.h.cfg(a.r.Context())
	if err != nil {
		return "", false, err
	}
	version := connVersionOf(cfg.ConnVersion, a.conn)
	held, fingerprint, ok := serve.ParseConnVersion(since)
	if ok && held == version {
		return since, false, nil
	}
	ps, err := a.served(cfg)
	if err != nil {
		return "", false, err
	}
	return serve.ConnVersion(version, ps), !ok || serve.ConnFingerprint(ps) != fingerprint, nil
}

// served are the servers the app's fetch would hold now (serve.Preview.Served; none for a stub
// or a refusal). It is made as the admin's preview of a user is (PreviewUser): no device takes a
// place, the client is placed in no balance group, nothing is recorded. The fetch is the app's
// own: its headers (X-Mikan-App and X-Hwid among them), host, address and format. It waits for
// one of changesAtOnce places first.
func (a connAsk) served(cfg Config) ([]submodel.Proxy, error) {
	ctx, slots := a.r.Context(), a.h.ownApps.changesSlots
	select {
	case slots <- struct{}{}:
		defer func() { <-slots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	sub, err := a.h.subscriptionOf(ctx, a.u, cfg)
	if err != nil {
		return nil, err
	}
	sub.dry = true
	target := "/" + a.u.SubToken
	if a.format != "" {
		target += "?format=" + url.QueryEscape(a.format)
	}
	fetch, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	fetch.Header, fetch.Host, fetch.RemoteAddr = a.r.Header.Clone(), a.r.Host, a.r.RemoteAddr
	p := a.h.profiles.Preview(sub, fetch)
	if p.Status == http.StatusInternalServerError {
		return nil, errConnPreview
	}
	return p.Served, nil
}

// hold waits up to wait for the app's servers to change from since's: the watcher wakes it when
// the version moves. It answers as now does: at once on a change, otherwise when the wait is
// over or the server shuts down; an error once the app hung up.
func (a connAsk) hold(since string, wait time.Duration, moved <-chan struct{}) (string, bool, error) {
	ctx, watch, end := a.r.Context(), a.h.ownApps.watch, time.Now().Add(wait)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	stop := watch.stopOf(a.r)
	watch.held.Add(1)
	defer watch.held.Add(-1)
	for {
		select {
		case <-ctx.Done():
			return "", false, ctx.Err()
		case <-timer.C:
			return a.now(since)
		case <-stop:
			return a.now(since)
		case <-moved:
		}
		if !pace.Sleep(ctx, min(pace.Jitter(changesSpreadOf(watch.held.Load())), time.Until(end))) {
			return "", false, ctx.Err()
		}
		moved = watch.next()
		version, changed, err := a.now(since)
		if err != nil || changed {
			return version, changed, err
		}
		since = version
	}
}

// changesSpreadOf is the time within which the held requests look again once the version moved,
// with held of them waiting.
func changesSpreadOf(held int64) time.Duration {
	return min(max(time.Duration(held)*changesSpreadEach, changesSpread), changesSpreadMax)
}

// connWatch is the connections' version (sub_conn_version) as last read, for the held requests
// of changes to wait on: moved is closed, and a new one made, whenever it moves.
type connWatch struct {
	mu      sync.Mutex
	version int64
	moved   chan struct{}
	// held is how many requests are held now.
	held atomic.Int64
	// stops end the held requests of a server that shuts down, by *http.Server: Shutdown waits
	// for every request it serves, and would wait out the holds.
	stops sync.Map
}

func newConnWatch() *connWatch { return &connWatch{moved: make(chan struct{})} }

// next is closed once the version moves from the one last read.
func (cw *connWatch) next() <-chan struct{} {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	return cw.moved
}

// see takes a version read, and wakes the requests that wait when it moved.
func (cw *connWatch) see(version int64) {
	cw.mu.Lock()
	defer cw.mu.Unlock()
	if version == cw.version {
		return
	}
	cw.version = version
	close(cw.moved)
	cw.moved = make(chan struct{})
}

// run reads the version now and then every connWatchTick until ctx is done, and wakes the
// requests that wait when it moved. The certificate pins of the nodes' links are in no row of the
// database (NodeTLS picks them from files, and a node's syncer says which one it serves): when one
// of them changed in the subscriptions' config, run moves the version itself. A failing read is
// logged once a minute at most.
func (cw *connWatch) run(ctx context.Context, q *db.Queries, config func(context.Context) (Config, error), log *slog.Logger) {
	var (
		warned time.Time
		pins   map[int64]string // as the last config had them; nil before the first one
	)
	warn := func(ctx context.Context, msg string, err error) {
		if ctx.Err() == nil && time.Since(warned) >= connWatchWarn {
			warned = time.Now()
			log.Warn(msg, "err", err)
		}
	}
	look := func(ctx context.Context) {
		version, err := q.GetSubConnVersion(ctx)
		if err != nil {
			warn(ctx, "subs: the connections' version is not read", err)
			return
		}
		cw.see(version)
		cfg, err := config(ctx)
		if err != nil {
			warn(ctx, "subs: the nodes' certificate pins are not read", err)
			return
		}
		now := connPins(cfg)
		if pins != nil && connPinsMoved(pins, now) {
			if version, err = q.BumpSubConnVersion(ctx); err != nil {
				// The pins seen before stay: the next look moves it.
				warn(ctx, "subs: the connections' version is not moved for a node's certificate", err)
				return
			}
			cw.see(version)
		}
		pins = now
	}
	look(ctx)
	pace.Tick(ctx, connWatchTick, look)
}

// connPins are the certificate pins the nodes' links carry, by node ("" for none).
func connPins(cfg Config) map[int64]string {
	pins := make(map[int64]string, len(cfg.Nodes))
	for _, n := range cfg.Nodes {
		pins[n.ID] = n.Endpoint.PinSHA256
	}
	return pins
}

// connPinsMoved: a node of both carries another pin now. A node that came or went moved the
// version already (its row, or its switch).
func connPinsMoved(was, now map[int64]string) bool {
	for id, pin := range now {
		if old, ok := was[id]; ok && old != pin {
			return true
		}
	}
	return false
}

// stopOf is closed once the server r came through begins to shut down; nil for a request no
// server brought (a test's).
func (cw *connWatch) stopOf(r *http.Request) <-chan struct{} {
	srv, _ := r.Context().Value(http.ServerContextKey).(*http.Server)
	if srv == nil {
		return nil
	}
	if stop, ok := cw.stops.Load(srv); ok {
		return stop.(chan struct{})
	}
	fresh := make(chan struct{})
	stop, loaded := cw.stops.LoadOrStore(srv, fresh)
	if !loaded {
		// Once: a second Shutdown of the server calls its hooks again.
		srv.RegisterOnShutdown(sync.OnceFunc(func() { close(fresh) }))
	}
	return stop.(chan struct{})
}
