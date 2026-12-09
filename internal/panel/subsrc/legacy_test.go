package subsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"mikan/internal/panel/store/db"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/serve"
)

// The client types of the old panels' links are mikan's formats: the JSON ones are the xray
// JSON profile, a type mikan has no format for is left to the User-Agent.
func TestLegacyFormat(t *testing.T) {
	for typ, want := range map[string]string{
		"clash": serve.FormatClash, "Clash-Meta": serve.FormatClash, "v2ray": serve.FormatURI, "links": serve.FormatURI,
		"v2ray-json": serve.FormatXray, "xray-json": serve.FormatXray, "json": serve.FormatXray,
		"sing-box": "", "outline": "",
	} {
		if got := legacyFormat(typ); got != want {
			t.Errorf("legacyFormat(%q) = %q, want %q", typ, got, want)
		}
	}
}

// What follows an old link's token: its client type, and the endpoint of mikan's own apps the app
// puts after the link it holds, right after the token or after the type.
func TestLegacyRest(t *testing.T) {
	type split struct {
		clientType, app string
		isApp           bool
	}
	for rest, want := range map[string]split{
		"":                            {"", "", false},
		"info":                        {"info", "", false},
		"mihomo":                      {"mihomo", "", false},
		"app/state":                   {"", "state", true},
		"app/devices/41/unbind":       {"", "devices/41/unbind", true},
		"mihomo/app/changes":          {"mihomo", "changes", true},
		"clash/app/devices/41/unbind": {"clash", "devices/41/unbind", true},
		"a/b/app/state":               {"a/b/app/state", "", false},
		"apps/state":                  {"apps/state", "", false},
	} {
		var got split
		got.clientType, got.app, got.isApp = legacyRest(rest)
		if got != want {
			t.Errorf("%q: %+v, want %+v", rest, got, want)
		}
	}
}

// An old panel's link reaches the endpoints of mikan's own apps the app puts after it, POST ones
// too, past the link's client type as well: they answer as on the client's own link, never with
// the profile. Any other POST is still the ordinary 404.
func TestLegacyAppEndpoints(t *testing.T) {
	e := newReportEnv(t)
	ctx := context.Background()
	const old = "Abc123Def456Ghi7"
	if _, err := e.st.Q.AddLegacySubToken(ctx, db.AddLegacySubTokenParams{Token: old, UserID: e.u.ID, Source: "remnawave"}); err != nil {
		t.Fatal(err)
	}
	legacy := e.h.Legacy()
	do := func(method, path string, hdr map[string]string) *httptest.ResponseRecorder {
		r := e.request(reportBody("down", ""), hdr)
		r.Method, r.URL.Path = method, path
		w := httptest.NewRecorder()
		legacy.ServeHTTP(w, r)
		return w
	}
	for _, path := range []string{"/" + old + "/app/report", "/" + old + "/mihomo/app/report"} {
		row := e.stored(do(http.MethodPost, path, nil))
		if row.UserID != e.u.ID || row.App != "mikan/1.5.0" {
			t.Errorf("%s: %+v", path, row)
		}
	}
	for name, c := range map[string]struct {
		method, path string
		hdr          map[string]string
	}{
		"GET report":            {http.MethodGet, "/" + old + "/app/report", nil},
		"state without the app": {http.MethodGet, "/" + old + "/app/state", map[string]string{apps.OwnHeader: ""}},
		"another name":          {http.MethodPost, "/" + old + "/app/nothing", nil},
		"POST to the link":      {http.MethodPost, "/" + old + "/mihomo", nil},
		"an unknown old token":  {http.MethodPost, "/Abc123Def456Ghi8/app/report", nil},
		"two segments before":   {http.MethodPost, "/" + old + "/mihomo/extra/app/report", nil},
	} {
		if w := do(c.method, c.path, c.hdr); w.Code != http.StatusNotFound || w.Header().Get("Content-Type") == "application/json" {
			t.Errorf("%s: %d %v %.80s", name, w.Code, w.Header(), w.Body)
		}
	}
}
