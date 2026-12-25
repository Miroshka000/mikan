package nodeapi

import (
	"strings"
	"testing"
)

// Nothing that could end a rule's value or open another one passes: a comma, a bracket, a
// slash of a list, a space or a line break.
func TestRoutingValuesCannotInjectRules(t *testing.T) {
	bad := []string{"a,b", "a(b", "a)b", "a b", "a\tb", "a\nb", "a\rb", "a/b", "a\x00b", ",", "", "  "}
	for _, s := range bad {
		if _, ok := CanonKeyword(s); ok {
			t.Errorf("keyword %q passed", s)
		}
		if _, ok := CanonGeosite(s); ok {
			t.Errorf("geosite %q passed", s)
		}
		if _, ok := CanonGeoIP(s); ok {
			t.Errorf("geoip %q passed", s)
		}
		if _, ok := CanonExactDomain(s); ok {
			t.Errorf("domain %q passed", s)
		}
		if _, ok := CanonCIDR(s); ok {
			t.Errorf("cidr %q passed", s)
		}
		if _, ok := CanonPorts(s); ok {
			t.Errorf("port %q passed", s)
		}
	}
	for _, s := range []string{"google", "category-ads-all", "geolocation-!cn", "google@cn", "Tld-CN"} {
		if _, ok := CanonGeosite(s); !ok {
			t.Errorf("geosite %q refused", s)
		}
	}
	for _, s := range []string{"!cn", "@cn", "google@", strings.Repeat("a", 65)} {
		if _, ok := CanonGeosite(s); ok {
			t.Errorf("geosite %q passed", s)
		}
	}
	for _, s := range []string{"ru", "private", "telegram", "CN"} {
		if c, ok := CanonGeoIP(s); !ok || c != strings.ToLower(s) {
			t.Errorf("geoip %q: %q %v", s, c, ok)
		}
	}
	for _, s := range []string{"*.example.com", ".example.com", "127.0.0.1"} {
		if _, ok := CanonExactDomain(s); ok {
			t.Errorf("exact domain %q passed", s)
		}
	}
	if d, ok := CanonExactDomain(" Example.COM "); !ok || d != "example.com" {
		t.Errorf("exact domain: %q %v", d, ok)
	}
	if c, ok := CanonCIDR("10.1.2.3/8"); !ok || c != "10.0.0.0/8" {
		t.Errorf("cidr: %q %v", c, ok)
	}
}

func TestRouteNames(t *testing.T) {
	for _, s := range []string{"NODE-1", "EXT-12", "GRP-9007199254740991"} {
		if !ValidTarget(s) {
			t.Errorf("%s refused", s)
		}
	}
	for _, s := range []string{"NODE-0", "EXT--1", "GRP-01", "GRP-1,DIRECT", "EXT-1 ", "node-1", "PROXY", "MATCH", ""} {
		if ValidTarget(s) {
			t.Errorf("%q passed", s)
		}
	}
	if p, id, ok := RouteName(GroupName(7)); !ok || p != PrefixGroup || id != 7 {
		t.Errorf("group name: %q %d %v", p, id, ok)
	}
	if p, id, ok := RouteName(ExtName(3)); !ok || p != PrefixExt || id != 3 {
		t.Errorf("ext name: %q %d %v", p, id, ok)
	}
}

func TestTestURLLeadsNowhereLocal(t *testing.T) {
	good := map[string]string{
		"https://www.gstatic.com/generate_204":    "https://www.gstatic.com/generate_204",
		"HTTP://Example.com:8080/x?y=1":           "http://example.com:8080/x?y=1",
		"https://1.1.1.1/":                        "https://1.1.1.1/",
		"https://[2606:4700:4700::1111]/cdn-cgi/": "https://[2606:4700:4700::1111]/cdn-cgi/",
	}
	for in, want := range good {
		if got, ok := CanonTestURL(in); !ok || got != want {
			t.Errorf("%s: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, s := range []string{"http://127.0.0.1/", "http://localhost/", "http://10.0.0.1/", "http://169.254.169.254/latest/meta-data",
		"http://[::1]/", "http://[fd00::1]/", "http://100.64.0.1/", "ftp://example.com/", "http://user@example.com/", "http://intranet/",
		"http://example.com:0/", "http://example.com:99999/", "https://example.com/a b", "javascript:alert(1)", "http://foo.localhost/"} {
		if got, ok := CanonTestURL(s); ok {
			t.Errorf("%s passed as %s", s, got)
		}
	}
}

func TestExternalProxies(t *testing.T) {
	ok := []ExtOutbound{
		{Type: ExtSOCKS5, Server: "proxy.example.com", Port: 1080},
		{Type: ExtSOCKS5, Server: "203.0.113.5", Port: 1080, Secret: "pw", ExtSettings: ExtSettings{Username: "me", UDP: true}},
		{Type: ExtHTTP, Server: "proxy.example.com", Port: 443, ExtSettings: ExtSettings{TLS: true, SNI: "proxy.example.com"}},
		{Type: ExtShadowsocks, Server: "ss.example.com", Port: 8388, Secret: "secret", ExtSettings: ExtSettings{Cipher: "aes-256-gcm"}},
		{Type: ExtShadowsocks, Server: "ss.example.com", Port: 8388, Secret: "AAAAAAAAAAAAAAAAAAAAAA==", ExtSettings: ExtSettings{Cipher: "2022-blake3-aes-128-gcm"}},
		{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "B1C2D3E4-0000-4000-8000-000000000001",
			ExtSettings: ExtSettings{Flow: "xtls-rprx-vision", RealityPublicKey: strings.Repeat("A", 43), RealityShortID: "AB12", SNI: "www.example.com", Fingerprint: "chrome"}},
		{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001",
			ExtSettings: ExtSettings{Network: "ws", TLS: true, Path: "/ws", Host: "cdn.example.com"}},
		{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001",
			ExtSettings: ExtSettings{Network: "xhttp", RealityPublicKey: strings.Repeat("A", 43), SNI: "www.example.com", Path: "/xh", Host: "www.example.com"}},
		{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001",
			ExtSettings: ExtSettings{Network: "xhttp", TLS: true, ALPN: []string{"h3"}, Mode: "stream-up"}},
		{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001",
			ExtSettings: ExtSettings{Network: "xhttp", TLS: true, ALPN: []string{"http/1.1"}}},
		{Type: ExtVLESS, Server: "v.example.com", Port: 80, Secret: "b1c2d3e4-0000-4000-8000-000000000001",
			ExtSettings: ExtSettings{Network: "xhttp", Mode: "stream-one"}},
	}
	for i, e := range ok {
		if f := CheckExt(NormalizeExt(e), false); f != "" {
			t.Errorf("%d (%s): %s refused", i, e.Type, f)
		}
	}
	bad := []struct {
		e     ExtOutbound
		field string
	}{
		{ExtOutbound{Type: ExtSOCKS5, Server: "127.0.0.1", Port: 1080}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "localhost", Port: 1080}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "169.254.169.254", Port: 80}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "10.0.0.1", Port: 1080}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "fd00::1", Port: 1080}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "intranet", Port: 1080}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "a,b.example.com", Port: 1080}, "server"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "proxy.example.com", Port: 0}, "port"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "proxy.example.com", Port: 1080, IPVersion: "ipv5"}, "ip_version"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "proxy.example.com", Port: 1080, Secret: "pw"}, "secret"},
		{ExtOutbound{Type: ExtSOCKS5, Server: "proxy.example.com", Port: 1080, Secret: "p\nw", ExtSettings: ExtSettings{Username: "me"}}, "secret"},
		{ExtOutbound{Type: ExtShadowsocks, Server: "ss.example.com", Port: 8388, Secret: "x", ExtSettings: ExtSettings{Cipher: "rc4-md5"}}, "config.cipher"},
		{ExtOutbound{Type: ExtShadowsocks, Server: "ss.example.com", Port: 8388, Secret: "short", ExtSettings: ExtSettings{Cipher: "2022-blake3-aes-256-gcm"}}, "secret"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "not-a-uuid"}, "secret"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{RealityPublicKey: "short"}}, "config.reality_public_key"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Flow: "xtls-rprx-vision"}}, "config.flow"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "grpc", TLS: true}}, "config.service_name"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "httpupgrade", TLS: true}}, "config.network"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "xhttp", Mode: "auto"}}, "config.mode"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "xhttp", Path: "xh"}}, "config.path"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "xhttp", Flow: "xtls-rprx-vision", TLS: true}}, "config.flow"},
		// Over HTTP/1.1 only packet-up carries data both ways; with REALITY the core's choice is stream-one.
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "xhttp", TLS: true, ALPN: []string{"http/1.1"}, Mode: "stream-one"}}, "config.mode"},
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "xhttp", RealityPublicKey: strings.Repeat("A", 43), ALPN: []string{"http/1.1"}}}, "config.mode"},
		// HTTP/3 takes TLS, not REALITY.
		{ExtOutbound{Type: ExtVLESS, Server: "v.example.com", Port: 443, Secret: "b1c2d3e4-0000-4000-8000-000000000001", ExtSettings: ExtSettings{Network: "xhttp", RealityPublicKey: strings.Repeat("A", 43), ALPN: []string{"h3"}}}, "config.alpn"},
		{ExtOutbound{Type: "wireguard", Server: "v.example.com", Port: 443}, "type"},
	}
	for _, c := range bad {
		if f := CheckExt(NormalizeExt(c.e), false); f != c.field {
			t.Errorf("%+v: %q, want %q", c.e, f, c.field)
		}
	}
	// A test bench's node lets a private proxy through; the panel never does.
	private := ExtOutbound{Type: ExtSOCKS5, Server: "10.0.0.1", Port: 1080}
	if f := CheckExt(private, true); f != "" {
		t.Errorf("allowPrivate: %s", f)
	}
	// NormalizeExt keeps only what the type takes.
	n := NormalizeExt(ExtOutbound{Type: ExtSOCKS5, Server: "P.Example.com.", Port: 1, ExtSettings: ExtSettings{Username: "u", Cipher: "aes-256-gcm", Flow: "xtls-rprx-vision", UDP: true}})
	if n.Server != "p.example.com" || n.Cipher != "" || n.Flow != "" || n.Username != "u" || !n.UDP {
		t.Errorf("normalized: %+v", n)
	}
	// A mode is XHTTP's alone, and the path and the Host go with WebSocket and XHTTP.
	x := ExtSettings{Network: "xhttp", Path: "/xh", Host: "CDN.example.com", Mode: "packet-up", ServiceName: "svc"}
	if n := NormalizeExt(ExtOutbound{Type: ExtVLESS, ExtSettings: x}); n.Path != "/xh" || n.Host != "cdn.example.com" || n.Mode != "packet-up" || n.ServiceName != "" {
		t.Errorf("xhttp normalized: %+v", n.ExtSettings)
	}
	x.Network = "ws"
	if n := NormalizeExt(ExtOutbound{Type: ExtVLESS, ExtSettings: x}); n.Path != "/xh" || n.Mode != "" {
		t.Errorf("ws normalized: %+v", n.ExtSettings)
	}
}
