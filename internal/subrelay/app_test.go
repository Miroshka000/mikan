package subrelay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The endpoints of mikan's own apps pass the edge with their own methods only: nothing else under
// /app/, and no escaped or non-canonical spelling of them.
func TestAppPathsAllowed(t *testing.T) {
	app := tokenPath + "/app/"
	for _, c := range [][2]string{
		{"GET", app + "state"}, {"GET", app + "changes"}, {"POST", app + "report"}, {"POST", app + "devices/41/unbind"},
		{"POST", app + "devices/123456789012345678/unbind"},
	} {
		if !Allowed(c[0], c[1]) {
			t.Errorf("refused %s %s", c[0], c[1])
		}
	}
	for _, c := range [][2]string{
		{"GET", app + "report"}, {"POST", app + "state"}, {"POST", app + "changes"}, {"HEAD", app + "state"}, {"HEAD", app + "changes"},
		{"GET", app + "devices/1/unbind"}, {"PUT", app + "state"}, {"DELETE", app + "devices/1/unbind"}, {"OPTIONS", app + "report"},
		{"GET", app + "other"}, {"GET", app + "state/x"}, {"GET", app + "State"}, {"GET", app}, {"GET", tokenPath + "/app"},
		{"POST", app + "devices/x/unbind"}, {"POST", app + "devices/1234567890123456789/unbind"}, {"POST", app + "devices/1/name"},
		{"POST", app + "devices//unbind"}, {"POST", app + "devices/1"},
		{"GET", app + "%73tate"}, {"GET", app + "./state"}, {"GET", tokenPath + "/app//state"}, {"GET", tokenPath + "/x/../app/state"},
		{"GET", app + "state/"}, {"GET", app + "state\\"}, {"GET", "/abcdefghijklmnopqrstuvw/app/state"}, {"GET", "/app/state"},
	} {
		if Allowed(c[0], c[1]) {
			t.Errorf("allowed %s %s", c[0], c[1])
		}
	}
}

// X-Mikan-App reaches the panel, as X-Mikan-Features does: the apps' endpoints refuse a request
// without it. Every other X-Mikan-* stays at the edge.
func TestAppPathsForwardTheAppsName(t *testing.T) {
	in := http.Header{}
	in.Set("X-Mikan-App", "mikan/1.5.0")
	in.Set("X-Mikan-Features", "groups, conn")
	in.Set("X-Hwid", "phone-0123456789")
	dropped := []string{"X-Mikan-Client-IP", RelayAuthHeader, RelayInvalidateHeader, "X-Mikan-Conn", "X-Mikan-Other"}
	for _, name := range dropped {
		in.Set(name, "spoof")
	}
	out := forwardedHeaders(in)
	if out.Get("X-Mikan-App") != "mikan/1.5.0" || out.Get("X-Mikan-Features") != "groups, conn" || out.Get("X-Hwid") != "phone-0123456789" {
		t.Fatalf("the app's own headers: %v", out)
	}
	for _, name := range dropped {
		if out.Get(name) != "" {
			t.Errorf("forwarded %s", name)
		}
	}
}

// The apps' requests cross the edge to the panel's relay as they came, method, path, body and the
// app's headers, and their answers come back unkept. An unbind the panel answers naming the
// subscription makes the edge forget the profiles it keeps of it, and of it alone.
func TestAppPathsThroughTheEdge(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(RelayAuthHeader, "1")
		w.Header().Set(RelayProofHeader, "proof")
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer edge-key" || r.Header.Get("X-Mikan-Other") != "" {
			t.Errorf("%s: the edge's key or a header of its own: %v", r.URL.Path, r.Header)
		}
		mu.Lock()
		seen = append(seen, strings.Join([]string{r.Method, r.URL.Path, r.Header.Get("X-Mikan-App"), r.Header.Get("X-Hwid"), string(body)}, " "))
		mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/unbind"):
			w.Header().Set(RelayInvalidateHeader, tokenPath)
			w.WriteHeader(http.StatusNoContent)
		case strings.HasSuffix(r.URL.Path, "/report"):
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":1}`)
		case strings.HasSuffix(r.URL.Path, "/state"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"state":"active"}`)
		default:
			_, _ = io.WriteString(w, "profile")
		}
	}))
	t.Cleanup(upstream.Close)
	p, err := New(upstream.URL, "edge-key", "sub")
	if err != nil {
		t.Fatal(err)
	}
	p.client = upstream.Client()
	ask := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "https://sub.example/sub"+path, strings.NewReader(body))
		r.Header.Set("X-Mikan-App", "kabosu/0.3.0")
		r.Header.Set("X-Mikan-Other", "spoof")
		r.Header.Set("X-Hwid", "laptop-0123456789")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	for _, token := range []string{tokenPath, otherToken} {
		if w := ask(http.MethodGet, token, ""); w.Code != http.StatusOK {
			t.Fatalf("profile %s: %d", token, w.Code)
		}
	}
	if len(p.profiles) != 2 {
		t.Fatalf("saved profiles: %d", len(p.profiles))
	}
	if w := ask(http.MethodGet, tokenPath+"/app/state", ""); w.Code != http.StatusOK || w.Body.String() != `{"state":"active"}` || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("state: %d %v %q", w.Code, w.Header(), w.Body)
	}
	if w := ask(http.MethodPost, tokenPath+"/app/report", `{"text":"slow"}`); w.Code != http.StatusCreated || w.Body.String() != `{"id":1}` || len(p.profiles) != 2 {
		t.Fatalf("report: %d %q, saved profiles %d", w.Code, w.Body, len(p.profiles))
	}
	w := ask(http.MethodPost, tokenPath+"/app/devices/41/unbind", "")
	if w.Code != http.StatusNoContent || w.Header().Get(RelayInvalidateHeader) != "" || w.Header().Get(RelayAuthHeader) != "" {
		t.Fatalf("unbind: %d %v", w.Code, w.Header())
	}
	if len(p.profiles) != 1 {
		t.Fatalf("the edge kept the unbound subscription's profiles, or forgot another's: %d left", len(p.profiles))
	}
	if w := ask(http.MethodHead, tokenPath+"/app/state", ""); w.Code != http.StatusNotFound {
		t.Fatalf("HEAD state: %d", w.Code)
	}
	want := []string{
		"GET /sub/relay" + tokenPath + " kabosu/0.3.0 laptop-0123456789 ",
		"GET /sub/relay" + otherToken + " kabosu/0.3.0 laptop-0123456789 ",
		"GET /sub/relay" + tokenPath + "/app/state kabosu/0.3.0 laptop-0123456789 ",
		"POST /sub/relay" + tokenPath + `/app/report kabosu/0.3.0 laptop-0123456789 {"text":"slow"}`,
		"POST /sub/relay" + tokenPath + "/app/devices/41/unbind kabosu/0.3.0 laptop-0123456789 ",
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(seen, "\n") != strings.Join(want, "\n") {
		t.Fatalf("the panel saw:\n%s\nwant:\n%s", strings.Join(seen, "\n"), strings.Join(want, "\n"))
	}
}
