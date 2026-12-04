package build_test

import (
	"testing"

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
	if clash["tfo"] != true || (clash["idle-session-check-interval"] != float64(30) && clash["idle-session-check-interval"] != 30) {
		t.Fatalf("clash raw format override missing: %+v", clash)
	}
	uri := xray.Link(p)
	want := "anytls://sec123@203.0.113.10:443?sni=edge.example.com&custom=1#CustomAnyTLS"
	if uri != want {
		t.Fatalf("custom URI = %q, want %q", uri, want)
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
