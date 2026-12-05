package presets

import (
	"slices"
	"testing"
)

// The presets that may go behind a node's SNI router are the TCP ones on TLS or REALITY of
// VLESS, Trojan and AnyTLS, as their templates say; QUIC, Shadowsocks and the like may not,
// and the custom one is not known before it is written.
func TestSNI443Possible(t *testing.T) {
	var got []string
	for _, p := range All {
		if p.SNI443Possible {
			got = append(got, p.ID)
		}
	}
	want := []string{"vless_reality_xhttp", "vless_reality_vision", "vless_reality_grpc", "trojan_reality", PresetTLSXHTTP, PresetTLSVision,
		PresetTLSWS, PresetCDNXHTTP, PresetCDNGet, "anytls", PresetPQ}
	if !slices.Equal(got, want) {
		t.Fatalf("behind the router:\n%v\nwant\n%v", got, want)
	}
}
