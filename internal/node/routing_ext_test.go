package node

import (
	"testing"

	"mikan/internal/node/coretest"
	"mikan/internal/nodeapi"
)

// Every key the node writes for an external proxy and its guarded way is one the core reads
// for its type: the core passes over any other without a word (coretest).
func TestExtProxyKeysAreTheCores(t *testing.T) {
	exts := append(routingState(t).ExtOutbounds, nodeapi.ExtOutbound{Name: "EXT-7", Type: nodeapi.ExtVLESS, Server: "a.example.com", Port: 443,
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
