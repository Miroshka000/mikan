package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"mikan/internal/panel/domain"
)

// The subscription port taken by anything is refused with what holds it: an inbound by its
// name, the rest by the port. A node's API, its own site or another subscription port have
// no words of the subscription's own and keep the inbound's, with the port: never an
// inbound's refusal with no name.
func TestSubPortTakenSaysByWhat(t *testing.T) {
	want := map[string]struct {
		code  string
		value any
	}{
		domain.PortInbound:   {"sub_port_inbound", "vless-xhttp"},
		domain.PortPanel:     {"sub_port_panel", 2083},
		domain.PortRelay:     {"sub_port_relay", 2083},
		domain.PortSNIRouter: {"sub_port_sni_router", 2083},
		domain.PortSub:       {"port_sub", 2083},
		domain.PortNodeAPI:   {"port_node_api", 2083},
		domain.PortSelfSteal: {"port_self_steal", 2083},
	}
	for _, kind := range domain.PortKinds() {
		w, ok := want[kind]
		if !ok {
			t.Errorf("%s: no refusal of the subscription port named here", kind)
			continue
		}
		got := subPortTaken(domain.PortHolder{Kind: kind, Name: "vless-xhttp"}, 2083)
		if got.Location != "body.sub_port" || got.Message != w.code || got.Value != w.value {
			t.Errorf("%s: %+v, want %s %v", kind, got, w.code, w.value)
		}
	}
}

// Through the API: a port an inbound of the panel's own node holds names that inbound.
func TestSubPortTakenByAnInbound(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Nodes = nil
		d.SubPort = func(int) error { return nil }
	})
	code, body := f.send(http.MethodPatch, "/api/v1/settings", `{"sub_port": 8443}`)
	var p routingProblem
	_ = json.Unmarshal([]byte(body), &p)
	if code != http.StatusUnprocessableEntity || len(p.Errors) != 1 || p.Errors[0].Location != "body.sub_port" ||
		p.Errors[0].Message != "sub_port_inbound" || p.Errors[0].Value != "vless-vision" {
		t.Fatalf("%d %s", code, body)
	}
}
