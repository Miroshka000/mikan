package model

import (
	"reflect"
	"testing"
)

// What every core's config says alike of a proxy: TUIC relays UDP packet by packet unless
// asked otherwise, and a WebSocket sends its Host among the other headers.
func TestProxyAlikeForEveryCore(t *testing.T) {
	if got := (Proxy{}).UDPRelayMode(); got != "native" {
		t.Fatalf("relay mode: %q", got)
	}
	if got := (Proxy{UDPRelay: "quic"}).UDPRelayMode(); got != "quic" {
		t.Fatalf("relay mode asked for: %q", got)
	}
	tr := &Transport{Network: "ws", Host: "cdn.example.com", Headers: map[string]string{"User-Agent": "app", "Host": "other"}}
	if got := tr.WSHeaders(); !reflect.DeepEqual(got, map[string]any{"User-Agent": "app", "Host": "cdn.example.com"}) {
		t.Fatalf("headers: %v", got)
	}
	if got := (&Transport{Network: "ws"}).WSHeaders(); len(got) != 0 {
		t.Fatalf("headers of none: %v", got)
	}
}
