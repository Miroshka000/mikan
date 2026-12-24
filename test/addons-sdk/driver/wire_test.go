//go:build linux && addonssdk

package driver

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

const (
	pathSession = "/api/v1/addon/session"

	// busyFor is the pause the wire asks for in the panel's place, longer than the first ones of the SDKs own.
	busyFor = 3 * time.Second
	// clockGrain: the timers of the three languages may be early by as much.
	clockGrain = 20 * time.Millisecond
)

// exchange is a request of an addon and what came back.
type exchange struct {
	method, path, key string
	sent, answered    time.Time
	status            int           // of the panel's answer, 0 without one
	wait              time.Duration // Retry-After
}

// wire stands between an addon and the panel, and passes on what each says. It keeps who said what and when,
// and can lose an answer of the panel or tell the addon in its place that it is busy.
type wire struct {
	panel  string // its address
	server *httptest.Server
	proxy  *httputil.ReverseProxy

	mu    sync.Mutex
	seen  []*exchange
	hello []byte // the body of the last handshake
	loses func(*exchange) bool
	busy  func(*exchange) bool
}

type exchangeKey struct{}

var errLost = errors.New("the wire has lost the answer")

func newWire(t *testing.T, panel string) *wire {
	t.Helper()
	to, err := url.Parse(panel)
	if err != nil {
		t.Fatal(err)
	}
	w := &wire{panel: panel}
	w.proxy = &httputil.ReverseProxy{
		Rewrite:        func(r *httputil.ProxyRequest) { r.SetURL(to) },
		ModifyResponse: w.answers,
		// A panel that restarts is a connection that breaks, not an answer of somebody between.
		ErrorHandler: func(http.ResponseWriter, *http.Request, error) { panic(http.ErrAbortHandler) },
		ErrorLog:     log.New(io.Discard, "", 0),
	}
	w.server = httptest.NewServer(w)
	t.Cleanup(func() {
		w.server.CloseClientConnections() // of the polls, which wait longer than the test
		w.server.Close()
	})
	return w
}

func (w *wire) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	e := &exchange{method: r.Method, path: r.URL.Path, key: r.Header.Get("Idempotency-Key"), sent: time.Now()}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	w.mu.Lock()
	w.seen = append(w.seen, e)
	if e.path == pathSession {
		w.hello = body
	}
	busy := w.busy != nil && w.busy(e)
	if busy {
		e.status, e.wait, e.answered = http.StatusServiceUnavailable, busyFor, time.Now()
	}
	w.mu.Unlock()
	if busy {
		rw.Header().Set("Content-Type", "application/problem+json")
		rw.Header().Set("Retry-After", strconv.Itoa(int(busyFor/time.Second)))
		rw.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(rw, `{"status":503,"title":"Service Unavailable"}`)
		return
	}
	w.proxy.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), exchangeKey{}, e)))
}

func (w *wire) answers(r *http.Response) error {
	e := r.Request.Context().Value(exchangeKey{}).(*exchange)
	seconds, _ := strconv.Atoi(r.Header.Get("Retry-After")) // most answers ask for no pause
	w.mu.Lock()
	defer w.mu.Unlock()
	e.status, e.wait, e.answered = r.StatusCode, time.Duration(seconds)*time.Second, time.Now()
	if w.loses != nil && w.loses(e) {
		return errLost
	}
	return nil
}

// has does with the exchanges to come what the two say, each asked about one at a time; nil: nothing.
func (w *wire) has(loses, busy func(*exchange) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.loses, w.busy = loses, busy
}

// first takes the first n exchanges ok does.
func first(n int, ok func(*exchange) bool) func(*exchange) bool {
	return func(e *exchange) bool {
		if n == 0 || !ok(e) {
			return false
		}
		n--
		return true
	}
}

// since are the exchanges sent after a moment that ok takes, in their order.
func (w *wire) since(moment time.Time, ok func(exchange) bool) (found []exchange) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range w.seen {
		if e.sent.After(moment) && ok(*e) {
			found = append(found, *e)
		}
	}
	return found
}

func to(path string) func(exchange) bool { return func(e exchange) bool { return e.path == path } }

func (w *wire) lastHello() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.hello)
}

// wantPauses wants every refusal among calls, which are of one kind and one after another, to be followed
// by a call no sooner than it asks for, and by one at all. It gives how many there were.
func wantPauses(t *testing.T, calls []exchange, status int) (refused int) {
	t.Helper()
	for i, e := range calls {
		if e.status != status {
			continue
		}
		refused++
		if e.wait <= 0 {
			t.Errorf("a %d has no Retry-After", status)
		}
		if i+1 == len(calls) {
			t.Errorf("a call refused with %d does not go again", status)
		} else if pause := calls[i+1].sent.Sub(e.answered); pause < e.wait-clockGrain {
			t.Errorf("after a %d that asks for %v the next call goes in %v", status, e.wait, pause)
		}
	}
	return refused
}
