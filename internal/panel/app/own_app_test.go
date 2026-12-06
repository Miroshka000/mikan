package app

import (
	"context"
	"maps"
	"net/http"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/sub/apps"
)

// A build of mikan's own apps that sends X-Mikan-App runs Citrus, and is served as Citrus is:
// Kabosu ("kabosu://", no core) and MikanApp with a bare "mihomo Mikan/x" get Hysteria2 with
// Gecko, VLESS over XHTTP uploading with GET and Sudoku, which an app whose core is unknown
// never gets. Without the header, or with a value that is no own app's, they get what the
// User-Agent alone gets them, as before; a newer core the app names keeps what it has.
func TestOwnAppServedAsCitrus(t *testing.T) {
	k := newKeyHarness(t)
	ctx := context.Background()
	for _, preset := range []string{presets.PresetGecko, "sudoku"} {
		if resp, body := k.do(http.MethodPost, k.api+"/inbounds", map[string]any{"preset": preset}, k.csrf); resp.StatusCode != http.StatusCreated {
			t.Fatalf("%s: %d %s", preset, resp.StatusCode, body)
		}
	}
	ins, err := k.st.Q.ListInbounds(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range ins {
		if in.Name != "vless-xhttp" {
			continue
		}
		get := map[string]any{"xhttp": map[string]any{"mode": "packet-up", "uplink_http_method": "GET"}}
		if resp, body := k.do(http.MethodPatch, k.api+"/inbounds/"+idOf(in.ID), get, k.csrf); resp.StatusCode != http.StatusOK {
			t.Fatalf("GET uplink: %d %s", resp.StatusCode, body)
		}
	}
	tariffs, err := k.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return k.now }
	u, err := domain.NewUsers(k.st, domain.NewPool(k.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}

	// kinds are the servers of the three kinds the Clash profile of the request holds.
	kinds := func(ua, own string) map[string]bool {
		t.Helper()
		hd := map[string]string{"User-Agent": ua}
		if own != "" {
			hd[apps.OwnHeader] = own
		}
		resp, body := k.do(http.MethodGet, "/"+subPath+"/"+u.SubToken, nil, hd)
		var prof struct {
			Proxies []map[string]any `json:"proxies"`
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", ua, resp.StatusCode, body)
		}
		if err := unmarshalProfile(body, &prof); err != nil || len(prof.Proxies) == 0 {
			t.Fatalf("%s: %v\n%s", ua, err, body)
		}
		out := map[string]bool{}
		for _, p := range prof.Proxies {
			opts, _ := p["xhttp-opts"].(map[string]any)
			switch {
			case p["type"] == "hysteria2" && p["obfs"] == "gecko":
				out["gecko"] = true
			case p["type"] == "vless" && opts["uplink-http-method"] == "GET":
				out["get"] = true
			case p["type"] == "sudoku":
				out["sudoku"] = true
			}
		}
		return out
	}
	all, none := map[string]bool{"gecko": true, "get": true, "sudoku": true}, map[string]bool{}
	for _, c := range []struct {
		ua, own string
		want    map[string]bool
	}{
		{"kabosu://", "kabosu/0.3.0", all},
		{"mihomo Mikan/1.5.0", "mikan/1.5.0", all},
		{"mihomo/1.19.34 Mikan/1.5.0", "Mikan/1.5.0", all},
		{"kabosu://", "", none},
		{"mihomo Mikan/1.5.0", "", none},
		{"mihomo Mikan/1.5.0", "happ/1.0.0", none},
		{"mihomo Mikan/1.5.0", "mikan", none},
	} {
		if got := kinds(c.ua, c.own); !maps.Equal(got, c.want) {
			t.Errorf("%q with %q: %v, want %v", c.ua, c.own, got, c.want)
		}
	}
}
