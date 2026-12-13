package serve

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/subtest"
)

// Subscription responses contain ShadowQUIC servers with custom ALPN only for
// apps that read it; the ordinary VLESS server is available to either app.
func TestSMProxyShadowQUICALPNResponse(t *testing.T) {
	for _, tc := range []struct {
		name string
		alpn []any
		want string
	}{
		{"implicit default", nil, ""},
		{"explicit default", []any{"h3"}, ""},
		{"custom", []any{"custom/1"}, "custom/1"},
		{"ordered list", []any{"custom/1", "h3"}, "custom/1,h3"},
	} {
		for _, app := range []struct {
			ua    string
			reads bool
		}{
			{"SMProxy/3.0.12/661-Android", false},
			{"SMProxy/3.0.13/662-Android", true},
		} {
			t.Run(tc.name+"/"+app.ua, func(t *testing.T) {
				sub := newSub(t, apps.Policy{})
				tmpl := proto.Template{"type": "shadowquic", "jls-upstream": map[string]any{"addr": "cover.example:443", "sni": "cover.example"}}
				if tc.alpn != nil {
					tmpl["alpn"] = tc.alpn
				}
				sub.inbounds = []model.Inbound{
					subtest.Inbounds(1, 1, false)[0],
					subtest.Inbound(2, 1, "ShadowQUIC", 4444, tmpl),
				}
				w := fetch(t, sub, app.ua)
				if w.Code != http.StatusOK {
					t.Fatalf("status %d: %s", w.Code, w.Body.String())
				}
				raw, err := base64.StdEncoding.DecodeString(w.Body.String())
				if err != nil {
					t.Fatal(err)
				}
				allowed := tc.want == "" || app.reads
				found := false
				for line := range strings.SplitSeq(string(raw), "\n") {
					if !strings.HasPrefix(line, "shadowquic://") {
						continue
					}
					found = true
					u, err := url.Parse(line)
					if err != nil {
						t.Fatal(err)
					}
					if u.Query().Get("alpn") != tc.want {
						t.Errorf("alpn %q, want %q", u.Query().Get("alpn"), tc.want)
					}
				}
				if found != allowed {
					t.Errorf("ShadowQUIC present %v, want %v: %s", found, allowed, raw)
				}
				if !strings.Contains(string(raw), "vless://") {
					t.Errorf("ordinary server lost: %s", raw)
				}
			})
		}
	}
}
