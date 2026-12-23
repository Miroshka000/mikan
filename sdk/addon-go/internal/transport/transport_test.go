package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

type fixedSession struct{ limits Limits }

func (fixedSession) Token(context.Context) (redact.Secret, error) {
	return redact.NewSecret("mat_test"), nil
}
func (fixedSession) Renew(context.Context, redact.Secret) error { return nil }
func (fixedSession) Refused(*Problem)                           {}
func (s fixedSession) Limits() Limits                           { return s.limits }

// The panel is reached straight, whatever proxy the environment names, and no failure tells its
// address or follows it elsewhere with the token.
func TestPanelIsReachedStraight(t *testing.T) {
	var proxied, elsewhere atomic.Int64
	count := func(n *atomic.Int64) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { n.Add(1) }))
		t.Cleanup(s.Close)
		return s
	}
	proxy, other := count(&proxied), count(&elsewhere)
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	panel := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/moved":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "/cut":
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"a":`))
		case "/large":
			_, _ = w.Write(make([]byte, answerMax+1))
		}
	}))
	// No proxy is ever asked for a loopback address, so the panel goes by a name of its own.
	const name = "panel.test:9443"
	h, err := NewHTTP(name, nil)
	if err != nil {
		t.Fatal(err)
	}
	network, ok := h.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("the network is %T", h.client.Transport)
	}
	dial := network.DialContext
	network.DialContext = func(ctx context.Context, kind, address string) (net.Conn, error) {
		if address == name {
			address = panel.Listener.Addr().String()
		}
		return dial(ctx, kind, address)
	}
	send := func(path string) error {
		_, err := h.Send(t.Context(), &Call{Method: http.MethodGet, Path: path}, schemeBearer, redact.NewSecret("mat_test"))
		return err
	}
	if err := send("/"); err != nil {
		t.Error(err)
	}
	var p *Problem
	var b *Broken
	if err := send("/moved"); !errors.As(err, &p) {
		t.Errorf("a redirect: %v", err)
	}
	if err := send("/cut"); !errors.As(err, &b) || b.Unsent {
		t.Errorf("a cut answer: %v", err)
	}
	if err := send("/large"); !errors.Is(err, errTooLarge) {
		t.Errorf("a large answer: %v", err)
	}
	panel.Close()
	err = send("/")
	if !errors.As(err, &b) || !b.Unsent || strings.Contains(err.Error(), "127.0.0.1") || strings.Contains(err.Error(), "panel.test") {
		t.Errorf("no panel: %v", err)
	}
	if proxied.Load()+elsewhere.Load() != 0 {
		t.Errorf("%d requests to the proxy, %d after the redirect", proxied.Load(), elsewhere.Load())
	}
}

// A conditional write is not repeated: it would refuse what it wrote itself.
func TestConditionalWritesGoOnce(t *testing.T) {
	put := func(h http.Header, q url.Values) bool { return Harmless(http.MethodPut, "", false, h, q) }
	if !put(nil, nil) || put(http.Header{"If-Match": {"3"}}, nil) || put(nil, url.Values{"if_absent": {"1"}}) {
		t.Error("the condition of a write is not looked at")
	}
}

func TestAddressOfThePanel(t *testing.T) {
	for _, address := range []string{"", "ftp://x", "http://", "::"} {
		if _, err := NewHTTP(address, nil); err == nil {
			t.Errorf("%q is taken", address)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(f func(*http.Request)) *HTTP {
	h, err := NewHTTP("panel:1", roundTrip(func(r *http.Request) (*http.Response, error) {
		f(r)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody}, nil
	}))
	if err != nil {
		panic(err)
	}
	return h
}

// A poll does not wait behind the author's calls, and a full budget of changes holds up no read.
func TestProtocolGoesFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := New(respond(func(*http.Request) {}), fixedSession{Limits{RPS: 10, Mutations: 2}})
		began := time.Now()
		for i := range 60 {
			c := &Call{Method: http.MethodGet, Path: "/"}
			if i%2 == 0 {
				c.Method = http.MethodPost
			}
			go func() { _, _ = tr.Do(t.Context(), c) }()
		}
		synctest.Wait()
		if _, err := tr.Do(t.Context(), &Call{Method: http.MethodPost, Path: "/", Rate: RateProtocol}); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(began); waited > time.Second {
			t.Errorf("the poll waited %v", waited)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := tr.Do(ctx, &Call{Method: http.MethodPost, Path: "/"}); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a change past its deadline: %v", err)
		}
		time.Sleep(time.Minute)
	})
}

// A flood of items, each with its poll and its answer, stops no call of the author's.
func TestFloodOfTheProtocolStopsNoCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tr := New(respond(func(*http.Request) {}), fixedSession{Limits{RPS: 10}})
		began := time.Now()
		for range 60 {
			go func() {
				_, _ = tr.Do(t.Context(), &Call{Method: http.MethodPost, Path: "/", Rate: RateProtocol})
			}()
		}
		synctest.Wait()
		if _, err := tr.Do(t.Context(), &Call{Method: http.MethodGet, Path: "/"}); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(began); waited > time.Second {
			t.Errorf("the call waited %v", waited)
		}
		time.Sleep(time.Minute)
	})
}

func TestNetFetchesAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var now, most atomic.Int64
		tr := New(respond(func(*http.Request) {
			most.Store(max(most.Load(), now.Add(1)))
			time.Sleep(time.Second)
			now.Add(-1)
		}), fixedSession{})
		for range 20 {
			go func() {
				_, _ = tr.Do(t.Context(), &Call{Op: fetchOperation, Method: http.MethodPost, Path: "/", Rate: RateRead})
			}()
		}
		time.Sleep(time.Minute)
		if most.Load() != 8 {
			t.Errorf("%d at once", most.Load())
		}
	})
}
