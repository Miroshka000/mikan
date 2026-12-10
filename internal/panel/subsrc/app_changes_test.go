package subsrc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	submodel "mikan/internal/sub/model"
	"mikan/internal/sub/serve"
)

// ?wait= is whole seconds, 20 at most; anything else holds nothing.
func TestAppChangesWait(t *testing.T) {
	for s, want := range map[string]time.Duration{
		"": 0, "0": 0, "-1": 0, "1.5": 0, "x": 0, " 5": 0, "-99999999999999999999": 0,
		"1": time.Second, "+5": 5 * time.Second, "007": 7 * time.Second, "20": 20 * time.Second,
		"21": 20 * time.Second, "3600": 20 * time.Second, "99999999999999999999": 20 * time.Second,
	} {
		if got := changesWait(s); got != want {
			t.Errorf("%q: %v, want %v", s, got, want)
		}
	}
}

// A failure of the panel's own is 500 {"code":"internal"} to the app, and a log line with the
// user's id, never the link's token.
func TestAppChangesFailure(t *testing.T) {
	st := openStore(t)
	u := newUser(t, st, 1)
	h := NewHandler(st, func(context.Context) (Config, error) { return Config{}, errors.New("db is gone") }, nil, time.Now, nil, false)
	var logged bytes.Buffer
	h.SetLogger(slog.New(slog.NewTextHandler(&logged, nil)))
	r := httptest.NewRequest(http.MethodGet, "/"+u.SubToken+"/app/changes?wait=5", nil)
	r.Header.Set("X-Mikan-App", "kabosu/0.3.0")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusInternalServerError || strings.TrimSpace(w.Body.String()) != `{"code":"internal"}` || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	if line := logged.String(); !strings.Contains(line, "user="+strconv.FormatInt(u.ID, 10)) || !strings.Contains(line, "db is gone") || strings.Contains(line, u.SubToken) {
		t.Fatalf("logged %q", line)
	}
}

// A request waits on the channel next gives: it is closed once the version moves, and only then.
func TestConnWatchWakesOnAMove(t *testing.T) {
	cw := newConnWatch()
	closed := func(ch <-chan struct{}) bool {
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
	first := cw.next()
	cw.see(7)
	if !closed(first) {
		t.Fatal("the first version read is a move")
	}
	held := cw.next()
	cw.see(7)
	if closed(held) || cw.next() != held {
		t.Fatal("a version that stays wakes nobody")
	}
	cw.see(8)
	if !closed(held) || closed(cw.next()) {
		t.Fatal("a move wakes the requests that wait, and the next ones wait again")
	}
}

// The watcher reads the version now and every two seconds, whoever moves it.
func TestConnWatchReadsTheVersion(t *testing.T) {
	st := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	cw := newConnWatch()
	go func() {
		defer close(done)
		cw.run(ctx, st.Q, func(context.Context) (Config, error) { return Config{}, nil }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	read := func() int64 {
		cw.mu.Lock()
		defer cw.mu.Unlock()
		return cw.version
	}
	start, err := st.Q.GetSubConnVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Second); read() != start; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the version is not read at once: %d, want %d", read(), start)
		}
	}
	held := cw.next()
	if _, err := st.DB.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('public_host','\"203.0.113.99\"') ON CONFLICT (key) DO UPDATE SET value = excluded.value"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("a move is not seen")
	}
	if read() <= start {
		t.Fatalf("version %d after %d", read(), start)
	}
}

// A held request ends once its server shuts down: Shutdown waits for the requests it serves.
// One channel per server, however many requests ask; none for a request no server brought.
func TestConnWatchStopsWithTheServer(t *testing.T) {
	cw := newConnWatch()
	srv, other := &http.Server{}, &http.Server{}
	of := func(s *http.Server) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		return r.WithContext(context.WithValue(r.Context(), http.ServerContextKey, s))
	}
	if cw.stopOf(httptest.NewRequest(http.MethodGet, "/", nil)) != nil {
		t.Fatal("a request without a server has nothing to stop it")
	}
	stop, again, others := cw.stopOf(of(srv)), cw.stopOf(of(srv)), cw.stopOf(of(other))
	if stop != again || stop == others {
		t.Fatal("one channel per server")
	}
	for range 2 { // a second Shutdown calls the hooks again
		if err := srv.Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-stop:
	case <-time.After(5 * time.Second):
		t.Fatal("the shutdown did not end the hold")
	}
	select {
	case <-others:
		t.Fatal("another server's requests hold on")
	default:
	}
}

// The held requests look again within a time that grows with how many of them wait: a second for
// a few, ten at most.
func TestAppChangesSpread(t *testing.T) {
	for held, want := range map[int64]time.Duration{
		0: time.Second, 1: time.Second, 200: time.Second, 400: 2 * time.Second, 1000: 5 * time.Second, 2000: 10 * time.Second, 1_000_000: 10 * time.Second,
	} {
		if got := changesSpreadOf(held); got != want {
			t.Errorf("%d held: %v, want %v", held, got, want)
		}
	}
}

// A question past the counter makes the app's profile only in one of changesAtOnce places: while
// they are all taken it waits, and it is answered once one is free.
func TestAppChangesWaitForAPlace(t *testing.T) {
	st := openStore(t)
	u := newUser(t, st, 1)
	h := NewHandler(st, func(context.Context) (Config, error) { return Config{}, nil }, nil, time.Now, nil, false)
	for range changesAtOnce {
		h.ownApps.changesSlots <- struct{}{}
	}
	answered := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/"+u.SubToken+"/app/changes?since=garbage", nil)
		r.Header.Set("X-Mikan-App", "kabosu/0.3.0")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		answered <- w
	}()
	select {
	case w := <-answered:
		t.Fatalf("answered with every place taken: %d %s", w.Code, w.Body)
	case <-time.After(300 * time.Millisecond):
	}
	<-h.ownApps.changesSlots
	select {
	case w := <-answered:
		var a changesAnswer
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &a) != nil || !a.Changed {
			t.Fatalf("once a place is free: %d %s", w.Code, w.Body)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("not answered once a place is free")
	}
	if n := len(h.ownApps.changesSlots); n != changesAtOnce-1 {
		t.Fatalf("the question kept its place: %d taken", n)
	}
}

// The connections' counter goes first in a client's version: once it moves, the version passes
// every one before it, whatever count of the client's own changes a restore brought back. The
// count moves it on its own too, and counts connOwnSpan apart are one. An app can hold it while
// the counter is the clock's milliseconds, for centuries.
func TestConnVersionOf(t *testing.T) {
	if connVersionOf(1796942171739, 0) <= connVersionOf(1796942171738, connOwnSpan-1) {
		t.Error("a move of the counter does not pass the versions before it")
	}
	if connVersionOf(7, 1) == connVersionOf(7, 2) || connVersionOf(7, 3) != connVersionOf(7, 3+connOwnSpan) {
		t.Error("the count does not tell the client's changes apart")
	}
	far := connVersionOf(time.Date(2200, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), connOwnSpan-1)
	if n, _, ok := serve.ParseConnVersion(serve.ConnVersion(far, nil)); !ok || n != far {
		t.Errorf("the version of 2200 is %d: %v", far, ok)
	}
}

// A node of both configs with another pin is a move; one that came or went is not (its row moved
// the version).
func TestConnPinsMoved(t *testing.T) {
	was := map[int64]string{1: "aa11", 2: ""}
	for _, c := range []struct {
		now   map[int64]string
		moved bool
	}{
		{map[int64]string{1: "aa11", 2: ""}, false},
		{map[int64]string{1: "aa11"}, false},
		{map[int64]string{1: "aa11", 2: "", 3: "cc33"}, false},
		{map[int64]string{}, false},
		{map[int64]string{1: ""}, true},
		{map[int64]string{1: "aa11", 2: "bb22"}, true},
		{map[int64]string{1: "AA11", 2: ""}, true},
	} {
		if got := connPinsMoved(was, c.now); got != c.moved {
			t.Errorf("%v → %v: moved %v, want %v", was, c.now, got, c.moved)
		}
	}
	cfg := Config{Config: serve.Config{Nodes: []submodel.Node{{ID: 1, Endpoint: submodel.Endpoint{PinSHA256: "aa11"}}, {ID: 2}}}}
	if got := connPins(cfg); !maps.Equal(got, was) {
		t.Errorf("pins %v, want %v", got, was)
	}
}

// A node's certificate pin is in no row of the database: once the config's pin of a node changes
// (the node serves another certificate), the watcher moves the version itself and wakes the held
// requests. The first config it reads moves nothing.
func TestConnWatchMovesWithTheCertificatePins(t *testing.T) {
	st := openStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	var (
		mu    sync.Mutex
		pin   = "aa11"
		once  sync.Once
		first = make(chan struct{}) // closed once the watcher took its first config
	)
	config := func(context.Context) (Config, error) {
		mu.Lock()
		defer mu.Unlock()
		defer once.Do(func() { close(first) })
		return Config{Config: serve.Config{Nodes: []submodel.Node{{ID: 1, Endpoint: submodel.Endpoint{PinSHA256: pin}}}}}, nil
	}
	start, err := st.Q.GetSubConnVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cw := newConnWatch()
	done := make(chan struct{})
	go func() {
		defer close(done)
		cw.run(ctx, st.Q, config, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	select {
	case <-first:
	case <-time.After(5 * time.Second):
		t.Fatal("the config is not read at once")
	}
	held := cw.next()
	if now, err := st.Q.GetSubConnVersion(ctx); err != nil || now != start {
		t.Fatalf("the first config moved the version: %d → %d %v", start, now, err)
	}
	mu.Lock()
	pin = "" // a public certificate now: the links pin none
	mu.Unlock()
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("a new pin wakes nobody")
	}
	if now, err := st.Q.GetSubConnVersion(ctx); err != nil || now <= start {
		t.Fatalf("a new pin did not move the version: %d → %d %v", start, now, err)
	}
}
