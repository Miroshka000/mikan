package mihomo

import (
	"strings"
	"testing"

	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

// An address's own fields reach the profile as mihomo names them, and the core loads it.
func TestHostOptions(t *testing.T) {
	p := profileOf(subtest.WithHostOptions(subtest.EveryType()))
	raw, err := Render(p, subtest.EveryTypeVariant.Groups.WithDefaults("en"), routing.All)
	if err != nil {
		t.Fatal(err)
	}
	coreAccepts(t, raw)
	for _, want := range []string{"ip-version: ipv6-prefer", "protocol: h2mux", "- http/1.1"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("no %q in the profile:\n%s", want, raw)
		}
	}
}

// A split TLS hello reaches a Clash app as fragment-opts only where its core takes them
// (apps.App.Fragment): on TLS of the node's certificate and on REALITY, the records at once
// or 10 to 20 ms apart. Stock mihomo gets none, and loads the profile.
func TestHostFragmentOpts(t *testing.T) {
	for _, tc := range []struct {
		fragment string
		delay    any
	}{{model.FragmentRecord, 0}, {model.FragmentTCP, "10-20"}} {
		for _, u := range []subtest.User{subtest.EveryType(), subtest.Defaults("")} {
			p := profileOf(subtest.WithHostFragment(u, tc.fragment))
			raw, err := Render(p, model.GroupNames{}, routing.All)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "fragment-opts") {
				t.Fatalf("%s: fragment-opts for stock mihomo:\n%s", tc.fragment, raw)
			}
			coreAccepts(t, raw)
			p.App = apps.Detect("mihomo/1.19.34 ClashFest/1.4.2 (xdrive; fragment)", "")
			split := 0
			for _, x := range p.Proxies {
				y := proxy(p, x)
				f, ok := y["fragment-opts"].(map[string]any)
				if ok != (x.Fragment != "") {
					t.Errorf("%s %s: fragment-opts %v of a proxy split %q", tc.fragment, x.Name, y["fragment-opts"], x.Fragment)
				}
				if !ok {
					continue
				}
				if f["packets"] != "tlshello" || f["length"] != "100-200" || f["delay"] != tc.delay {
					t.Errorf("%s %s: %v", tc.fragment, x.Name, f)
				}
				split++
			}
			if split == 0 {
				t.Fatalf("%s: no proxy split", tc.fragment)
			}
		}
	}
}

// A VLESS XHTTP proxy made past build, without its XHTTP settings, is written with its path
// and the default reuse: a panic would fail the whole profile.
func TestXHTTPWithoutSettings(t *testing.T) {
	y := Proxy(model.Proxy{Name: "X", Type: "vless", Server: "203.0.113.10", Port: 443, UUID: subtest.Keys.UUID,
		Transport: &model.Transport{Network: "xhttp", Path: "/p"}})
	opts, _ := y["xhttp-opts"].(map[string]any)
	if y["network"] != "xhttp" || opts["path"] != "/p" || opts["mode"] != nil || opts["reuse-settings"] == nil {
		t.Fatalf("proxy: %v", y)
	}
}
