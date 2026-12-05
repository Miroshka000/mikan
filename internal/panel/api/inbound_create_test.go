package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
)

// A new inbound goes behind the node's SNI router by itself when it can, on a port of its own
// that is not 443; the admin may say otherwise, name the site by address with its name, and
// send its traffic out another way from the start. 443 behind the router is refused.
func TestCreateInboundPlacement(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds = domain.NewInbounds(d.Store, nil, d.Now)
		d.Nodes = nil
	})
	if code, body := f.send(http.MethodPatch, hostRemote, `{"sni_router": true}`); code != http.StatusOK {
		t.Fatalf("router on: %d %s", code, body)
	}
	create := func(body string) (int, InboundView, string) {
		t.Helper()
		code, raw := f.send(http.MethodPost, "/api/v1/inbounds", body)
		var v InboundView
		if code == http.StatusCreated {
			if err := json.Unmarshal([]byte(raw), &v); err != nil {
				t.Fatal(err)
			}
		}
		return code, v, raw
	}
	if code, v, raw := create(`{"preset": "vless_reality_xhttp", "node_id": 2}`); code != http.StatusCreated || !v.SNI443 || v.Port == "443" {
		t.Fatalf("by itself behind the router: %d %s", code, raw)
	}
	// A port named stays where clients reach the inbound, as before the router took inbounds.
	if code, v, raw := create(`{"preset": "vless_reality_grpc", "node_id": 2, "port": "8444"}`); code != http.StatusCreated || v.SNI443 || v.Port != "8444" {
		t.Fatalf("the admin's own port: %d %s", code, raw)
	}
	code, _, raw := create(`{"preset": "vless_reality_vision", "node_id": 2, "sni443": true, "port": "443"}`)
	if code != http.StatusUnprocessableEntity || !strings.Contains(raw, "sni443_port_443") || !strings.Contains(raw, "body.port") {
		t.Fatalf("443 behind the router: %d %s", code, raw)
	}
	// TCP 443 is the router's: a protocol on a port of its own does not take it.
	code, _, raw = create(`{"preset": "vless_reality_vision", "node_id": 2, "sni443": false, "port": "443"}`)
	if code != http.StatusConflict || !strings.Contains(raw, "port_sni_router") || !strings.Contains(raw, "body.port") {
		t.Fatalf("443 off the router: %d %s", code, raw)
	}
	code, v, raw := create(`{"preset": "trojan_reality", "node_id": 2, "dest": "198.51.100.7:443", "server_name": "shop.example.net", "sni443": false, "outbound": "warp"}`)
	if code != http.StatusCreated || v.SNI443 || v.Dest != "198.51.100.7:443" || len(v.ServerNames) != 1 || v.ServerNames[0] != "shop.example.net" || v.Outbound != "warp" {
		t.Fatalf("the admin's way: %d %s", code, raw)
	}
	if code, _, raw = create(`{"preset": "anytls", "node_id": 2, "outbound": "node", "exit_node_id": 2}`); code != http.StatusUnprocessableEntity || !strings.Contains(raw, "exit_self") {
		t.Fatalf("itself as the exit: %d %s", code, raw)
	}
}

// The presets say which may go behind the router.
func TestPresetsSaySNI443(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	code, raw := f.do(http.MethodGet, "/api/v1/presets", "")
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, raw)
	}
	var list []presets.Info
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, p := range list {
		got[p.ID] = p.SNI443Possible
	}
	if !got["vless_reality_xhttp"] || !got["anytls"] || got["hysteria2"] || got[presets.Custom] {
		t.Fatalf("sni443_possible: %v", got)
	}
}
