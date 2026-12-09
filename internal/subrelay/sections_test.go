package subrelay

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// mikan's apps ask the panel for the sections of their servers (#347) through the edge: the
// word in X-Mikan-Features reaches the panel, X-Mikan-Sections of its answer reaches the app,
// and the saved copy keeps it, so the app still shows its sections while the panel is out.
func TestSectionsHeaderThroughTheEdge(t *testing.T) {
	sections := "base64:" + base64.StdEncoding.EncodeToString([]byte(`{"v":1,"main":"VPN","sections":[{"id":3,"name":"Быстрые","group":"Быстрые","proxies":["🇳🇱 Vision"]}]}`))
	p, _ := New("https://panel.example/sub/relay", "key", "sub")
	p.SetCircuitBreaker(0, 0)
	fail := false
	var features string
	p.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if fail {
			return nil, errors.New("panel unreachable")
		}
		features = r.Header.Get("X-Mikan-Features")
		resp := profileResponse(http.StatusOK)
		resp.Header.Set("X-Mikan-Sections", sections)
		return resp, nil
	})}
	fetch := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "https://sub.example/sub"+tokenPath, nil)
		r.Header.Set("X-Mikan-App", "mikan/1.6.0")
		r.Header.Set("X-Mikan-Features", "groups, conn, sections")
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	if w := fetch(); w.Code != http.StatusOK || w.Header().Get("X-Mikan-Sections") != sections || features != "groups, conn, sections" {
		t.Fatalf("online: %d %v, the panel heard %q", w.Code, w.Header(), features)
	}
	fail = true
	if w := fetch(); w.Code != http.StatusOK || w.Header().Get("X-Mikan-Offline") != "true" || w.Header().Get("X-Mikan-Sections") != sections {
		t.Fatalf("offline: %d %v", w.Code, w.Header())
	}
}
