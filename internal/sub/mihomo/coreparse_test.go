package mihomo

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	_ "github.com/metacubex/mihomo/hub/executor" // provides config's go:linkname temporaryUpdateGeneral
	"github.com/metacubex/mihomo/log"
	"go.yaml.in/yaml/v3"

	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/profile"
	"mikan/internal/sub/routing"
	"mikan/internal/sub/subtest"
)

// citrusUA is the User-Agent of an app on the first Citrus that takes fragment-opts.
const citrusUA = "clash.meta/v1.0.0-beta.4 citrus/v1.0.0-beta.4"

// splitProfile is u's profile in an app on Citrus 1.0.0-beta.4, every address asking for the
// TLS hello split the way fragment says.
func splitProfile(t *testing.T, u subtest.User, fragment string) profile.Profile {
	t.Helper()
	p := profileOf(subtest.WithHostFragment(u, fragment))
	if p.App = apps.Detect(citrusUA, ""); !p.App.Fragment {
		t.Fatalf("%s is not taken for a core with fragment-opts", citrusUA)
	}
	// Every inbound on a node of the user's is a proxy: none is dropped as broken.
	given := 0
	for _, in := range u.Build.Inbounds {
		for _, n := range u.Build.Nodes {
			if n.ID == in.Node {
				given++
			}
		}
	}
	if len(p.Proxies) != given {
		t.Fatalf("%d proxies of %d inbounds", len(p.Proxies), given)
	}
	return p
}

// cdnUser is a user of one node with inbounds behind a CDN: VLESS over WebSocket and XHTTP and
// Trojan over gRPC on the node's certificate, the apps sent to the CDN's domain.
func cdnUser() subtest.User {
	u := subtest.EveryType()
	cdn := func() map[string]any {
		return map[string]any{"tls": "node", "client": map[string]any{"server": "cdn.example.com", "port": 443, "sni": "cdn.example.com"}, "cdn": map[string]any{}}
	}
	u.Build.Inbounds = []model.Inbound{
		subtest.Inbound(1, 1, "VLESS CDN WS", 2053, proto.Template{"type": "vless", "ws-path": "/cdn-ws", "mikan": cdn()}),
		subtest.Inbound(2, 1, "VLESS CDN XHTTP", 2083, proto.Template{"type": "vless", "xhttp-config": map[string]any{"path": "/cdn-x", "mode": "packet-up"}, "mikan": cdn()}),
		subtest.Inbound(3, 1, "Trojan CDN gRPC", 2087, proto.Template{"type": "trojan", "grpc-service-name": "cdngrpc", "mikan": cdn()}),
	}
	return u
}

// A split TLS hello loads in Citrus, which since 1.0.0-beta.4 refuses a fragment-opts it
// cannot use (without TLS, over shadow-tls, restls or jls): every kind of proxy the panel
// gives, split both ways, on the node's certificate, on REALITY and behind a CDN. The QUIC
// protocols, Shadowsocks and the others without TLS over TCP get none.
func TestFragmentOptsLoadInCitrus(t *testing.T) {
	users := map[string]subtest.User{"every-type": subtest.EveryType(), "defaults": subtest.Defaults(""), "multi": subtest.Multi(), "cdn": cdnUser()}
	for _, fragment := range []string{model.FragmentRecord, model.FragmentTCP} {
		for name, u := range users {
			p := splitProfile(t, u, fragment)
			raw, err := Render(p, model.GroupNames{}, routing.All)
			if err != nil {
				t.Fatalf("%s %s: %v", fragment, name, err)
			}
			split := 0
			for _, x := range p.Proxies {
				_, has := proxy(p, x)["fragment-opts"]
				tlsTCP := x.TLS != nil && (x.Type == "vless" || x.Type == "trojan" || x.Type == "anytls")
				if has != tlsTCP {
					t.Errorf("%s %s: %s (%s) has fragment-opts %v", fragment, name, x.Name, x.Type, has)
				}
				if has {
					split++
				}
			}
			if split == 0 {
				t.Fatalf("%s %s: no proxy split", fragment, name)
			}
			coreAccepts(t, raw)
		}
	}
}

// The split proxies as hops of an admin's chains load in Citrus too: a hop past the first
// dials through the one before it, and the core leaves its hello whole there. A proxy of the
// admin's own on shadow-tls stays as the template has it, with no fragment-opts the core would
// refuse.
func TestFragmentOptsInChainsLoadInCitrus(t *testing.T) {
	for _, fragment := range []string{model.FragmentRecord, model.FragmentTCP} {
		p := splitProfile(t, subtest.Multi(), fragment)
		var hops []string
		for _, x := range p.Proxies {
			if x.Fragment != "" && len(hops) < 4 {
				hops = append(hops, x.Name)
			}
		}
		if len(hops) < 4 {
			t.Fatalf("%s: only %d split proxies: %v", fragment, len(hops), hops)
		}
		quote := func(s string) string { return strconv.Quote(s) }
		src := "proxies:\n  - {name: own-stls, type: trojan, server: own.example.com, port: 443, password: own-pw, sni: www.example.com, shadow-tls-opts: {password: stls-pw, version: 3}}\n" +
			subtest.Chains(quote(hops[0]), quote(hops[1]), quote(hops[2]), quote(hops[3]))
		raw, _, err := Template(p, src)
		if err != nil {
			t.Fatalf("%s: %v", fragment, err)
		}
		if !strings.Contains(string(raw), "fragment-opts") {
			t.Fatalf("%s: no proxy split:\n%s", fragment, raw)
		}
		coreAccepts(t, raw)
	}
}

// geoInLogic is a condition of geodata inside a logic rule's brackets, its value with it.
var geoInLogic = regexp.MustCompile(`\((GEOSITE|GEOIP|IP-ASN),[^,()]*`)

// The admin's logic rules and rules to servers load in Citrus as the panel writes them: AND,
// OR and NOT one in another with no-resolve and geodata inside, the groups of a node, an
// inbound and a protocol of the own rules and of the services, and a rule to a node the
// client has nothing of sent to the main group, which the preview tells of.
func TestLogicRulesLoadInCitrus(t *testing.T) {
	u := subtest.Multi()
	u.Rules = subtest.LogicRules
	u.Routes = routing.Routes{Services: map[string]string{"youtube": "inbound:101", "twitch": "proto:tuic"}}
	p := profileOf(u)
	p.App = apps.Detect(citrusUA, "")
	p.Rules = RulesFor(p.Rules, p.App)
	raw, err := Render(p, model.GroupNames{}, routing.RUDirect)
	if err != nil {
		t.Fatal(err)
	}
	coreAccepts(t, raw)
	var cfg struct {
		Rules  []string `json:"rules"`
		Groups []struct {
			Name    string   `json:"name"`
			Proxies []string `json:"proxies"`
		} `json:"proxy-groups"`
	}
	if err := unmarshalProfile(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	first := map[int64]string{}
	for _, x := range slices.Backward(p.Proxies) {
		first[x.Inbound] = x.Name
	}
	for _, want := range []string{
		"AND,((NETWORK,UDP),(DST-PORT,3478-3479)),📌 🇺🇸 США",
		"OR,((PROCESS-NAME,Telegram.exe),(GEOSITE,telegram)),📌 Hysteria2",
		"AND,((DOMAIN-SUFFIX,example.org),(NOT,((NETWORK,UDP)))),📌 " + first[100],
		"AND,((DOMAIN-KEYWORD,openai),(NETWORK,TCP)),VPN",
		"OR,((AND,((DOMAIN-SUFFIX,example.com),(NETWORK,TCP))),(IP-CIDR,198.18.0.0/15,no-resolve)),REJECT",
		"NOT,((OR,((NETWORK,TCP),(NETWORK,UDP)))),REJECT-DROP",
		"GEOSITE,youtube,📺 YouTube",
		"GEOSITE,twitch,📡 Twitch",
	} {
		if !slices.Contains(cfg.Rules, want) {
			t.Errorf("no rule %s in %q", want, cfg.Rules)
		}
	}
	groups := map[string][]string{}
	for _, g := range cfg.Groups {
		groups[g.Name] = g.Proxies
	}
	if us := groups["📌 🇺🇸 США"]; len(us) < 2 || us[len(us)-1] != "VPN" || groups["📺 YouTube"][0] != first[101] {
		t.Fatalf("groups: %v", groups)
	}
	want := []model.Note{{Core: "mihomo", Subject: "node:9", Code: routing.NoteTargetEmpty}}
	if got := Notes(p, model.GroupNames{}, routing.RUDirect, model.Template{}); !slices.Equal(got, want) {
		t.Fatalf("notes: %+v", got)
	}
}

// TestMain gives the core its process-wide home and log level once, before any test: the
// core's own goroutines (a proxy closed by its finalizer) read the log level while tests
// run, so setting it per test is a data race.
func TestMain(m *testing.M) {
	home, err := os.MkdirTemp("", "mikan-core-")
	if err != nil {
		panic(err)
	}
	C.SetHomeDir(home)
	log.SetLevel(log.SILENT)
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

// coreAccepts runs the profile through the core's own parser, the one an app loads it with:
// proxies, groups, rule-providers, rules and DNS are each built, so a missing field, a
// wrong type or a group, rule or policy naming nothing fails here. Geodata is a download,
// so a GEOSITE, GEOIP or IP-ASN rule is rewritten to a plain DOMAIN / IP-CIDR rule with the
// same target and flags, and a geosite: DNS policy to a plain domain; the core's home goes
// to a temporary directory (TestMain) and the geodata URLs to a closed port, so nothing the
// parser still reaches for leaves the test. Rule-providers are built, not fetched.
func coreAccepts(t *testing.T, raw []byte) {
	t.Helper()
	rc, err := config.UnmarshalRawConfig(raw)
	if err != nil {
		t.Fatalf("mihomo refuses the profile: %v\n%s", err, raw)
	}
	const nowhere = "http://127.0.0.1:1/"
	rc.GeoXUrl.GeoIp, rc.GeoXUrl.Mmdb, rc.GeoXUrl.ASN, rc.GeoXUrl.GeoSite = nowhere, nowhere, nowhere, nowhere
	for i, r := range rc.Rule {
		typ, rest, _ := strings.Cut(r, ",")
		_, rest, _ = strings.Cut(rest, ",")
		switch strings.ToUpper(typ) {
		case "GEOSITE":
			rc.Rule[i] = "DOMAIN,geo.invalid," + rest
		case "GEOIP", "IP-ASN":
			rc.Rule[i] = "IP-CIDR,192.0.2.0/24," + rest
		}
		// The conditions of a logic rule, in their brackets, the same way.
		rc.Rule[i] = geoInLogic.ReplaceAllStringFunc(rc.Rule[i], func(c string) string {
			if strings.HasPrefix(c, "(GEOSITE,") {
				return "(DOMAIN,geo.invalid"
			}
			return "(IP-CIDR,192.0.2.0/24"
		})
	}
	if p := rc.DNS.NameServerPolicy; p != nil {
		var geo []string
		for kv := p.Oldest(); kv != nil; kv = kv.Next() {
			if strings.HasPrefix(strings.ToLower(kv.Key), "geosite:") {
				geo = append(geo, kv.Key)
			}
		}
		for i, k := range geo {
			v, _ := p.Get(k)
			p.Delete(k)
			p.Set("+.geo"+strconv.Itoa(i)+".invalid", v)
		}
	}
	// A deliberate guard: a dns fallback would load geodata through these.
	rc.DNS.FallbackFilter.GeoIP, rc.DNS.FallbackFilter.GeoSite = false, nil
	if _, err := config.ParseRawConfig(rc); err != nil {
		t.Fatalf("mihomo refuses the profile: %v\n%s", err, raw)
	}
}

// A stub of several entries is a profile the core loads: every entry a proxy of its own, in
// the main group in order, a repeated line told apart by its invisible mark (stubNames).
func TestStubLoadsInCitrus(t *testing.T) {
	names := []string{"⛔ The subscription has ended —", "renew it in the bot", "———", "———\u200b"}
	raw := Stub(names, "VPN")
	coreAccepts(t, raw)
	var p struct {
		Proxies []struct {
			Name string `yaml:"name"`
		} `yaml:"proxies"`
		Groups []struct {
			Name    string   `yaml:"name"`
			Proxies []string `yaml:"proxies"`
		} `yaml:"proxy-groups"`
	}
	if err := yaml.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range p.Proxies {
		got = append(got, x.Name)
	}
	if !slices.Equal(got, names) || len(p.Groups) != 1 || p.Groups[0].Name != "VPN" || !slices.Equal(p.Groups[0].Proxies, names) {
		t.Errorf("proxies %q, groups %+v", got, p.Groups)
	}
}
