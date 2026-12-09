package mihomo

import (
	"maps"
	"slices"
	"testing"

	"mikan/internal/node/coretest"
	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/subtest"
)

// passedOver are the keys a Clash profile writes that the core reads nothing from for the
// type, kept as the profiles have always had them: Trojan and AnyTLS are TLS by their type,
// and Shadowquic and Sudoku carry UDP by themselves, as Hysteria2 and TUIC do.
var passedOver = map[string][]string{"trojan": {"tls"}, "anytls": {"tls"}, "shadowquic": {"udp"}, "sudoku": {"udp"}}

// Every other key a Clash profile writes for a proxy is one the core reads for its type: the
// core passes over any other without a word (coretest), so a misspelt key would leave a
// setting out of every app's profile. The proxies of every golden profile, and of every type
// with the TLS hello split, behind a CDN too.
func TestProxyKeysAreTheCores(t *testing.T) {
	var profiles []profile.Profile
	for _, v := range append(slices.Clip(subtest.Variants), subtest.EveryTypeVariant) {
		profiles = append(profiles, goldenProfile(v))
	}
	for _, fragment := range []string{model.FragmentRecord, model.FragmentTCP} {
		profiles = append(profiles, splitProfile(t, subtest.EveryType(), fragment), splitProfile(t, cdnUser(), fragment))
	}
	unknown := map[string]bool{}
	for _, p := range profiles {
		for _, x := range p.Proxies {
			y := proxy(p, x)
			typ, _ := y["type"].(string)
			keys, err := coretest.UnknownKeys(y)
			if err != nil {
				t.Fatalf("%s: %v", x.Name, err)
			}
			for _, k := range keys {
				if !slices.Contains(passedOver[typ], k) {
					unknown[typ+": "+k] = true
				}
			}
		}
	}
	if len(unknown) > 0 {
		t.Fatalf("the core reads none of %v", slices.Sorted(maps.Keys(unknown)))
	}
}
