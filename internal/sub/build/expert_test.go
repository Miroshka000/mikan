package build_test

import (
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"mikan/internal/proto"
	"mikan/internal/sub/build"
	"mikan/internal/sub/mihomo"
	"mikan/internal/sub/model"
	"mikan/internal/sub/xray"
)

func TestRawClientFormatsAndCustomCertPin(t *testing.T) {
	in := model.Inbound{
		ID:         10,
		Node:       1,
		Label:      "anytls",
		Name:       "CustomAnyTLS",
		Named:      true,
		Port:       443,
		PortSpec:   "443",
		CustomCert: true,
		PinSHA256:  "deadbeef",
		CertSNI:    "edge.example.com",
		Config: `
type: anytls
mikan:
  expert: true
  client_formats:
    clash:
      tfo: true
      idle-session-check-interval: 30
    uri: "anytls://{password}@{server}:{port}?sni={sni}&custom=1#{name}"
`,
	}
	n := model.Node{
		ID:       1,
		Name:     "EU",
		Endpoint: model.Endpoint{Host: "203.0.113.10", SNI: "", PinSHA256: "node-pin-ignored"},
	}
	ps := build.Proxies(build.Profile{
		Keys:     proto.Slot{Name: "u1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "sec123"},
		Inbounds: []model.Inbound{in},
		Nodes:    []model.Node{n},
	})
	if len(ps) != 1 {
		t.Fatalf("expected 1 proxy, got %d", len(ps))
	}
	p := ps[0]
	if p.TLS == nil || p.TLS.Pin != "deadbeef" || p.TLS.SNI != "edge.example.com" {
		t.Fatalf("custom cert TLS mismatch: %+v", p.TLS)
	}
	clash := mihomo.Proxy(p)
	if clash["tfo"] != true || clash["idle-session-check-interval"] != 30 {
		t.Fatalf("clash raw format override missing: %+v", clash)
	}
	uri := xray.Link(p)
	want := "anytls://sec123@203.0.113.10:443?sni=edge.example.com&custom=1#CustomAnyTLS"
	if uri != want {
		t.Fatalf("custom URI = %q, want %q", uri, want)
	}
}

// An expert's own Clash setting reaches the profile as written: an integer of a million and
// more went out as a float, 8388608 as 8.388608e+06.
func TestRawClientFormatsKeepTheirIntegers(t *testing.T) {
	in := model.Inbound{ID: 15, Node: 1, Label: "hy2", Name: "Hy2", Named: true, Port: 443, PortSpec: "443",
		Config: "type: hysteria2\nmikan:\n  expert: true\n  client_formats:\n    clash: {initial-stream-receive-window: 8388608}\n"}
	ps := build.Proxies(build.Profile{
		Keys:     proto.Slot{Name: "u1", UUID: "00000000-0000-4000-8000-000000000001", Secret: "sec123"},
		Inbounds: []model.Inbound{in},
		Nodes:    []model.Node{{ID: 1, Name: "EU", Endpoint: model.Endpoint{Host: "203.0.113.10"}}},
	})
	if len(ps) != 1 {
		t.Fatalf("expected 1 proxy, got %d", len(ps))
	}
	out, err := yaml.Marshal(mihomo.Proxy(ps[0]))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "initial-stream-receive-window: 8388608\n") {
		t.Fatalf("the window is not the integer:\n%s", out)
	}
}

func TestRawClientFormatsPreserveNamesAndCATrustedCertSNI(t *testing.T) {
	in := model.Inbound{
		ID:         11,
		Node:       1,
		Label:      "vless",
		Name:       "UniqueVLESS",
		Named:      true,
		Port:       443,
		PortSpec:   "443",
		CustomCert: true,
		PinSHA256:  "",
		CertSNI:    "edge.example.com",
		CertNames:  []string{"*.example.com"},
		Config: `
type: vless
mikan:
  tls: node
  expert: true
  client_formats:
    clash:
      name: hijacked
    singbox:
      tag: hijacked
      detour: upstream
    xray:
      tag: hijacked
      sendThrough: 0.0.0.0
`,
	}
	n := model.Node{
		ID:       1,
		Name:     "EU",
		Endpoint: model.Endpoint{Host: "203.0.113.10", SNI: "node.other.net"},
	}
	ps := build.Proxies(build.Profile{
		Keys:     proto.Slot{Name: "u1", UUID: "00000000-0000-4000-8000-000000000001"},
		Inbounds: []model.Inbound{in},
		Nodes:    []model.Node{n},
	})
	if len(ps) != 1 {
		t.Fatalf("expected 1 proxy, got %d", len(ps))
	}
	p := ps[0]
	if p.TLS == nil || p.TLS.SNI != "edge.example.com" {
		t.Fatalf("CA-trusted custom cert should override incompatible node SNI, got %+v", p.TLS)
	}
	clash := mihomo.Proxy(p)
	if clash["name"] != "UniqueVLESS" {
		t.Fatalf("clash name = %v, want UniqueVLESS", clash["name"])
	}
}

func TestCATrustedCertWildcardAndIPFallback(t *testing.T) {
	baseNode := model.Node{
		ID:       1,
		Name:     "EU",
		Endpoint: model.Endpoint{Host: "203.0.113.10", SNI: "node.other.net"},
	}
	// Wildcard + concrete SAN: uncovered node SNI must fall back to the concrete SAN, not *.example.com.
	ps := build.Proxies(build.Profile{
		Keys:  proto.Slot{Name: "u1", UUID: "00000000-0000-4000-8000-000000000001"},
		Nodes: []model.Node{baseNode},
		Inbounds: []model.Inbound{{
			ID: 12, Node: 1, Label: "vless", Name: "ConcreteFallback", Named: true, Port: 443, PortSpec: "443",
			CustomCert: true, PinSHA256: "", CertSNI: "vpn.other.example", CertNames: []string{"*.example.com", "vpn.other.example"},
			Config: "type: vless\nmikan:\n  tls: node\n",
		}},
	})
	if len(ps) != 1 || ps[0].TLS == nil || ps[0].TLS.SNI != "vpn.other.example" {
		t.Fatalf("expected concrete SAN fallback vpn.other.example, got %+v", ps)
	}

	// Wildcard-only cert with uncovered node SNI: never send literal wildcard as SNI.
	ps = build.Proxies(build.Profile{
		Keys:  proto.Slot{Name: "u1", UUID: "00000000-0000-4000-8000-000000000001"},
		Nodes: []model.Node{baseNode},
		Inbounds: []model.Inbound{{
			ID: 13, Node: 1, Label: "vless", Name: "WildcardOnly", Named: true, Port: 443, PortSpec: "443",
			CustomCert: true, PinSHA256: "", CertSNI: "", CertNames: []string{"*.example.com"},
			Config: "type: vless\nmikan:\n  tls: node\n",
		}},
	})
	if len(ps) != 1 || ps[0].TLS == nil || ps[0].TLS.SNI != "" {
		t.Fatalf("expected empty SNI for uncovered wildcard-only cert, got %+v", ps)
	}

	// IP-only trusted cert: clear incompatible node SNI so client verifies the dialed IP.
	ps = build.Proxies(build.Profile{
		Keys:  proto.Slot{Name: "u1", UUID: "00000000-0000-4000-8000-000000000001"},
		Nodes: []model.Node{baseNode},
		Inbounds: []model.Inbound{{
			ID: 14, Node: 1, Label: "vless", Name: "IPOnly", Named: true, Port: 443, PortSpec: "443",
			CustomCert: true, PinSHA256: "", CertSNI: "", CertNames: nil,
			Config: "type: vless\nmikan:\n  tls: node\n",
		}},
	})
	if len(ps) != 1 || ps[0].TLS == nil || ps[0].TLS.SNI != "" {
		t.Fatalf("expected empty SNI for IP-only trusted cert, got %+v", ps)
	}
}

func TestMihomoDefaultReuseNotMutatedAcrossProxies(t *testing.T) {
	p1 := model.Proxy{
		Name:   "XHTTP-1",
		Type:   "vless",
		Server: "203.0.113.10",
		Port:   443,
		UUID:   "00000000-0000-4000-8000-000000000001",
		Transport: &model.Transport{
			Network: "xhttp",
			Path:    "/one",
			XHTTP:   &model.XHTTP{},
		},
		RawFormats: &model.RawClientFormats{
			Clash: map[string]any{
				"xhttp-opts": map[string]any{
					"reuse-settings": map[string]any{"max-concurrency": "1-2"},
				},
			},
		},
	}
	p2 := model.Proxy{
		Name:   "XHTTP-2",
		Type:   "vless",
		Server: "203.0.113.10",
		Port:   8443,
		UUID:   "00000000-0000-4000-8000-000000000002",
		Transport: &model.Transport{
			Network: "xhttp",
			Path:    "/two",
			XHTTP:   &model.XHTTP{},
		},
	}
	y1 := mihomo.Proxy(p1)
	if r1 := y1["xhttp-opts"].(map[string]any)["reuse-settings"].(map[string]any); r1["max-concurrency"] != "1-2" {
		t.Fatalf("p1 reuse override = %+v", r1)
	}
	y2 := mihomo.Proxy(p2)
	if r2 := y2["xhttp-opts"].(map[string]any)["reuse-settings"].(map[string]any); r2["max-concurrency"] != "16-32" {
		t.Fatalf("defaultReuse mutated across proxies: got %+v", r2)
	}
}
