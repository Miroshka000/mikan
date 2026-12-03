package subrelay

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// reachPath is where the mikan apps of the subscription at tokenPath report their servers.
const reachPath = tokenPath + "/app/reach"

// reachResponse is the panel's answer to a report, as the relay gets it.
func reachResponse(code int) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": []string{"application/json"}, RelayAuthHeader: []string{"1"}, RelayProofHeader: []string{"test-issued-proof"}},
		Body: io.NopCloser(strings.NewReader(`{"accepted":1,"stale":0,"ignored":0,"counted":true,"next":912}`))}
}

// The edge forwards the apps' reports as a POST alone, at the canonical path of a token.
func TestAppReachAllowed(t *testing.T) {
	if !Allowed(http.MethodPost, reachPath) {
		t.Fatal("a report is not forwarded")
	}
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodDelete} {
		if Allowed(method, reachPath) {
			t.Errorf("%s is forwarded", method)
		}
	}
	for _, p := range []string{
		tokenPath[:24] + "/app/reach", // a token of 23 characters
		tokenPath + "x/app/reach",     // and of 25
		"/" + strings.Repeat("a", 23) + "-/app/reach",
		tokenPath + "/app/other",
		tokenPath + "/app",
		tokenPath + "/app/reach/",
		tokenPath + "/app/reach/x",
		tokenPath + "/app/%72each",
		tokenPath + "%2fapp/reach",
		tokenPath + "/app/../app/reach",
		tokenPath + "/./app/reach",
		"/tg/app/reach",
	} {
		if Allowed(http.MethodPost, p) {
			t.Errorf("%s is forwarded", p)
		}
	}
}

// A report reaches the panel with its body and the app's own header; the edge puts its own
// word on the client's address, and the other X-Mikan-* headers a client sends stay behind.
func TestAppReachProxy(t *testing.T) {
	p, _ := New("https://panel.example/sub/relay", "key", "sub")
	p.SetCircuitBreaker(0, 0)
	var got *http.Request
	var body string
	p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, err := io.ReadAll(r.Body)
		got, body = r, string(b)
		return reachResponse(http.StatusOK), err
	})}
	const report = `{"results":[{"proxy":"VLESS XHTTP","server":"vpn.example.com","port":443,"result":"ok"}]}`
	r := httptest.NewRequest(http.MethodPost, "https://sub.example/sub"+reachPath, strings.NewReader(report))
	r.RemoteAddr = "192.0.2.7:1234"
	for k, v := range map[string]string{"Content-Type": "application/json", "X-Mikan-App": "mikan/1.4.2", "X-Mikan-Features": "groups",
		"X-Mikan-Foo": "bar", "X-Mikan-Client-IP": "203.0.113.9", "X-Hwid": "phone-0123456789"} {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"next":912`) || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("answer: %d %v %s", w.Code, w.Header(), w.Body)
	}
	if got == nil || got.Method != http.MethodPost || got.URL.Path != "/sub/relay"+reachPath || body != report {
		t.Fatalf("the panel got %v, %q", got, body)
	}
	for k, want := range map[string]string{"X-Mikan-App": "mikan/1.4.2", "X-Mikan-Features": "groups", "X-Mikan-Foo": "", "X-Mikan-Client-IP": "192.0.2.7",
		"X-Hwid": "phone-0123456789", "Content-Type": "application/json", "Authorization": "Bearer key"} {
		if v := got.Header.Get(k); v != want {
			t.Errorf("%s: %q, want %q", k, v, want)
		}
	}
}

// The apps' reports take slots of their own: past them a report is turned away with when to
// come again, a minute later, and a profile fetch goes on. A report holds none of the slots
// the fetches, payments and the Mini App share, its body's included.
func TestAppReachSlotsOfTheirOwn(t *testing.T) {
	p, _ := New("https://panel.example/sub/relay", "key", "sub")
	p.SetCircuitBreaker(0, 0)
	arrived, release := make(chan struct{}, reportSlots), make(chan struct{})
	p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPost {
			arrived <- struct{}{}
			<-release
			return reachResponse(http.StatusOK), nil
		}
		return profileResponse(http.StatusOK), nil
	})}
	report := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "https://sub.example/sub"+reachPath, strings.NewReader(`{"results":[]}`))
		r.Header.Set("X-Mikan-App", "mikan/1.4.2")
		p.ServeHTTP(w, r)
		return w
	}
	var wg sync.WaitGroup
	for range reportSlots {
		wg.Go(func() {
			if w := report(); w.Code != http.StatusOK {
				t.Errorf("a report in a slot: %d %s", w.Code, w.Body)
			}
		})
	}
	for range reportSlots {
		<-arrived
	}
	if len(p.inflight) != 0 || len(p.uploads) != 0 {
		t.Errorf("the reports hold %d of the shared slots and %d of the uploads'", len(p.inflight), len(p.uploads))
	}
	if w := report(); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") != "60" {
		t.Errorf("a report past the slots: %d %v", w.Code, w.Header())
	}
	if w := edgeFetch(p, http.MethodGet, tokenPath); w.Code != http.StatusOK {
		t.Errorf("a profile fetch while the reports' slots are taken: %d %s", w.Code, w.Body)
	}
	close(release)
	wg.Wait()
	if w := report(); w.Code != http.StatusOK {
		t.Errorf("a report once the slots are free: %d %s", w.Code, w.Body)
	}
}

// The answer to a report, taken or refused, leaves the subscription's saved profile alone:
// the edge keeps it to serve while the panel is out of reach. A device renamed from the
// subscription's page, the control, does drop it.
func TestAppReachKeepsTheSavedProfile(t *testing.T) {
	for _, c := range []struct {
		path   string
		status int
		kept   bool
	}{{reachPath, http.StatusOK, true}, {reachPath, http.StatusTooManyRequests, true}, {tokenPath + "/devices/1/name", http.StatusOK, false}} {
		t.Run(fmt.Sprint(c.path, " ", c.status), func(t *testing.T) {
			p, _ := New("https://panel.example/sub/relay", "key", "sub")
			p.SetCircuitBreaker(0, 0)
			offline := false
			p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if offline {
					return nil, errors.New("outage")
				}
				if r.Method == http.MethodPost {
					return reachResponse(c.status), nil
				}
				return profileResponse(http.StatusOK), nil
			})}
			if w := edgeFetch(p, http.MethodGet, tokenPath); w.Code != http.StatusOK || len(p.profiles) != 1 {
				t.Fatalf("the profile was not saved: %d", w.Code)
			}
			if w := edgeFetch(p, http.MethodPost, c.path); w.Code != c.status {
				t.Fatalf("the POST: %d %s", w.Code, w.Body)
			}
			offline = true
			w := edgeFetch(p, http.MethodGet, tokenPath)
			if kept := w.Header().Get("X-Mikan-Offline") == "true" && w.Body.String() == "validated profile"; kept != c.kept {
				t.Errorf("kept %v: %d %v %s", kept, w.Code, w.Header(), w.Body)
			}
		})
	}
}
