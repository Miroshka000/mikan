package node

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/node/coretest"
	"mikan/internal/nodeapi"
)

// Every key the node writes for an external proxy and its guarded way is one the core reads
// for its type: the core passes over any other without a word (coretest).
func TestExtProxyKeysAreTheCores(t *testing.T) {
	exts := routingState(t).ExtOutbounds
	exts = append(exts, nodeapi.ExtOutbound{Name: "EXT-8", Type: nodeapi.ExtVLESS, Server: "a.example.com", Port: 443,
		Secret: extUUID, IPVersion: nodeapi.IPVersion6, ExtSettings: nodeapi.ExtSettings{TLS: true, SNI: "a.example.com", ALPN: []string{"h2"},
			Fingerprint: "firefox", Network: "ws", Path: "/x", Host: "a.example.com", UDP: true}})
	proxies := []map[string]any{guardedWayConfig(guardedWay(nodeapi.IPVersion6))}
	for _, e := range exts {
		proxies = append(proxies, extProxy(nodeapi.NormalizeExt(e), guardedPrefix))
	}
	for _, p := range proxies {
		if keys, err := coretest.UnknownKeys(p); err != nil || len(keys) > 0 {
			t.Errorf("%v: the core reads no %v (%v)", p["name"], keys, err)
		}
	}
}

// What the check of an external proxy names for the errors its test against Xray does not
// bring about on the loopback (TestExtProxiesAgainstXray), and a step out of time names no field.
func TestExtCause(t *testing.T) {
	x := nodeapi.ExtOutbound{Type: nodeapi.ExtVLESS, ExtSettings: nodeapi.ExtSettings{TLS: true, SNI: "a.example.com"}}
	trace := `Get "https://www.cloudflare.com/cdn-cgi/trace": `
	for msg, want := range map[string]string{
		"a.example.com:443 connect error: dns resolve failed: couldn't find ip":              causeProxyDNS,
		"a.example.com:443 connect error: lookup a.example.com: no such host":                causeProxyDNS,
		"a.example.com:443 connect error: x509: certificate has expired or is not yet valid": causeTLSCert,
		trace + "read tcp 10.0.0.1:1->10.0.0.2:443: read: connection reset by peer":          causeProxyClosed,
		trace + "write tcp 10.0.0.1:1->10.0.0.2:443: write: broken pipe":                     causeProxyClosed,
		// The proxy's server does not find the trace page's name: no field of the proxy's.
		trace + "dns resolve failed: couldn't find ip": "",
		"boom": "",
	} {
		if got := extCause(x, errors.New(msg)); got != want {
			t.Errorf("%s: %q, want %q", msg, got, want)
		}
	}
	// A closed pipe is what a write of XHTTP or gRPC meets when the server ends the request first:
	// one of XHTTP is refused by its path or Host, gRPC refuses a service it does not have at once.
	for _, c := range []struct{ network, msg, want string }{
		{"grpc", trace + "io: read/write on closed pipe", causeProxyClosed},
		{"xhttp", trace + "io: read/write on closed pipe", causeTransport},
		{"", trace + "io: read/write on closed pipe", ""},
		{"ws", trace + "ws closed: 1000 ", causeProxyClosed},
	} {
		over := x
		over.Network = c.network
		if got := extCause(over, errors.New(c.msg)); got != c.want {
			t.Errorf("%s over %q: %q, want %q", c.msg, c.network, got, c.want)
		}
	}
	pt := probeTarget{cause: func(error) string { return causeProxyClosed }}
	if code, _ := pt.classify(context.DeadlineExceeded, true); code != "https_timeout" {
		t.Errorf("a step out of time: %s", code)
	}
}
