package build

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/proto"
	"mikan/internal/sub/model"
)

// hostsNode is a node with a certificate of its own, so a protocol on it has a TLS name.
var hostsNode = model.Node{ID: 1, Name: "🇳🇱 Нидерланды", Endpoint: model.Endpoint{Host: "nl.example.com", SNI: "nl.example.com"}}

// tuicBehindCDN is a TUIC template whose mikan.client sends the apps through a CDN.
func tuicBehindCDN() string {
	return proto.Marshal(proto.Template{"type": "tuic", "alpn": []any{"h3"},
		"mikan": map[string]any{"client": map[string]any{"server": "cdn.example.com", "port": 8443, "sni": "cdn.example.com", "fingerprint": "firefox"}}})
}

// The default host is the template's mikan.client: an inbound that has only it, or no
// hosts at all, gives the very proxy it gave before it had hosts.
func TestDefaultHostIsTheTemplate(t *testing.T) {
	in := model.Inbound{ID: 1, Node: 1, Name: "TUIC", Port: 443, PortSpec: "443", Config: tuicBehindCDN()}
	bare := Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{in}, Nodes: []model.Node{hostsNode}})
	if len(bare) != 1 || bare[0].Server != "cdn.example.com" || bare[0].Port != 8443 || bare[0].TLS.SNI != "cdn.example.com" {
		t.Fatalf("without hosts: %+v", bare)
	}
	// A default host that drifted from the template (it never should) changes nothing.
	for _, hosts := range [][]model.Host{
		{{Address: "cdn.example.com", Port: 8443, SNI: "cdn.example.com"}},
		{{Address: "other.example.com"}},
	} {
		in.Hosts = hosts
		got := Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{in}, Nodes: []model.Node{hostsNode}})
		if !reflect.DeepEqual(got, bare) {
			t.Fatalf("with hosts %+v:\n%+v\nwant\n%+v", hosts, got, bare)
		}
	}
}

// Every other host is one more proxy right after the default one, named as the inbound
// with a number. Its fields are whole: one left empty is what the apps get without any,
// the node's address and certificate name, the inbound's port, not the template's
// mikan.client. QUIC sends no uTLS fingerprint at any of them.
func TestEveryHostIsAProxy(t *testing.T) {
	ins := []model.Inbound{
		{ID: 1, Node: 1, Name: "Fast", Named: true, Port: 443, PortSpec: "443", Config: tuicBehindCDN(), Hosts: []model.Host{
			{Address: "cdn.example.com", Port: 8443, SNI: "cdn.example.com"},
			{Address: "direct.example.com", Port: 2053, SNI: "direct.example.com"},
			{},
		}},
		{ID: 2, Node: 1, Name: "Fast", Named: true, Port: 8443, PortSpec: "8443", Config: tuicBehindCDN()},
	}
	type seen struct {
		Name, Server string
		Port         int
		SNI, Print   string
	}
	var got []seen
	for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: ins, Nodes: []model.Node{hostsNode}, Fingerprint: "edge"}) {
		got = append(got, seen{p.Name, p.Server, p.Port, p.TLS.SNI, p.TLS.Fingerprint})
	}
	want := []seen{
		{"Fast", "cdn.example.com", 8443, "cdn.example.com", ""},
		{"Fast 2", "direct.example.com", 2053, "direct.example.com", ""},
		{"Fast 3", "nl.example.com", 443, "nl.example.com", ""},
		{"Fast 4", "cdn.example.com", 8443, "cdn.example.com", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("proxies:\n%+v\nwant\n%+v", got, want)
	}
}

// A host of a REALITY inbound with no TLS name of its own keeps the inbound's first server
// name; a WebSocket host with no HTTP Host sends none, as the server's own. A host has no
// fingerprint of its own: every one sends the template's, and without it the panel's.
func TestHostOverTLSFallsBack(t *testing.T) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	priv := base64.RawURLEncoding.EncodeToString(k.Bytes())
	reality := "type: vless\nreality-config: {dest: www.microsoft.com:443, private-key: " + priv +
		", short-id: [ab], server-names: [www.microsoft.com, www.bing.com]}\nmikan: {client: {sni: www.bing.com, fingerprint: ios}}\n"
	ws := "type: vless\nws-path: /w\nmikan: {tls: node, client: {host: cdn.example.com, fingerprint: ios}}\n"
	plain := "type: vless\nws-path: /p\nmikan: {tls: node}\n"
	ins := []model.Inbound{
		{ID: 1, Node: 1, Name: "R", Named: true, Port: 443, PortSpec: "443", Config: reality, Hosts: []model.Host{{SNI: "www.bing.com"}, {Address: "r.example.com"}}},
		{ID: 2, Node: 1, Name: "W", Named: true, Port: 443, PortSpec: "443", Config: ws, Hosts: []model.Host{{Host: "cdn.example.com"}, {SNI: "w.example.com"}}},
		{ID: 3, Node: 1, Name: "P", Named: true, Port: 443, PortSpec: "443", Config: plain, Hosts: []model.Host{{}, {Address: "p.example.com"}}},
	}
	type seen struct{ Name, Server, SNI, Print, HTTPHost string }
	var got []seen
	for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: ins, Nodes: []model.Node{hostsNode}, Fingerprint: "edge"}) {
		s := seen{Name: p.Name, Server: p.Server, SNI: p.TLS.SNI, Print: p.TLS.Fingerprint}
		if p.Transport != nil {
			s.HTTPHost = p.Transport.Host
		}
		got = append(got, s)
	}
	want := []seen{
		{"R", "nl.example.com", "www.bing.com", "ios", ""},
		{"R 2", "r.example.com", "www.microsoft.com", "ios", ""},
		{"W", "nl.example.com", "nl.example.com", "ios", "cdn.example.com"},
		{"W 2", "nl.example.com", "w.example.com", "ios", ""},
		{"P", "nl.example.com", "nl.example.com", "edge", ""},
		{"P 2", "p.example.com", "nl.example.com", "edge", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("proxies:\n%+v\nwant\n%+v", got, want)
	}
}

// realityKey is a fresh X25519 private key as REALITY's config holds it.
func realityKey(t *testing.T) string {
	t.Helper()
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(k.Bytes())
}

// A Hysteria2 host that sets a port, the range's first one too, gets that port alone: the
// proxy in front of the node may forward no other. One with no port keeps the hopping.
func TestHostPortStopsHopping(t *testing.T) {
	hy2 := proto.Marshal(proto.Template{"type": "hysteria2", "alpn": []any{"h3"}})
	in := model.Inbound{ID: 1, Node: 1, Name: "H", Named: true, Port: 20000, PortSpec: "20000-20099", Config: hy2,
		Hosts: []model.Host{{}, {Address: "relay.example.com", Port: 20000}, {Address: "relay.example.com", Port: 30000}, {Address: "other.example.com"}}}
	var got []string
	for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{in}, Nodes: []model.Node{hostsNode}}) {
		got = append(got, p.Server+":"+strconv.Itoa(p.Port)+" "+p.Ports)
	}
	want := []string{"nl.example.com:20000 20000-20099", "relay.example.com:20000 ", "relay.example.com:30000 ", "other.example.com:20000 20000-20099"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("proxies:\n%q\nwant\n%q", got, want)
	}
}

// An address's own fields go on its proxy where the protocol carries them, and one the
// template no longer takes is left out rather than breaking the proxy. A CDN in front
// leaves the node's self-signed certificate unpinned. The TLS hello is split of TLS over
// TCP, on the node's certificate or REALITY's: not over QUIC.
func TestHostOptionsOnProxies(t *testing.T) {
	pinned := model.Node{ID: 1, Name: "n", Endpoint: model.Endpoint{Host: "198.51.100.1", PinSHA256: strings.Repeat("ab", 32)}}
	ws := "type: vless\nws-path: /w\nmikan: {tls: node}\n"
	grpc := "type: trojan\ngrpc-service-name: g\nmikan: {tls: node}\n"
	hy2 := proto.Marshal(proto.Template{"type": "hysteria2", "alpn": []any{"h3"}})
	vision := "type: vless\nmikan: {tls: node, flow: xtls-rprx-vision}\n"
	anytls := proto.Marshal(proto.Template{"type": "anytls"})
	reality := "type: vless\nreality-config: {dest: www.microsoft.com:443, private-key: " + realityKey(t) + ", short-id: [ab], server-names: [www.microsoft.com]}\n"
	all := Options{ALPN: []string{"http/1.1", "h2", "h3"}, IPVersion: "ipv4", Mux: true, MuxProtocol: "yamux", MuxPadding: true, Fragment: model.FragmentTCP}
	for _, c := range []struct {
		name, src string
		o         Options
		alpn      string
		mux       bool
		pin       bool
		fragment  string
	}{
		{"ws", ws, all, "http/1.1,h2", true, true, model.FragmentTCP},
		{"ws without http/1.1", ws, Options{ALPN: []string{"h2"}}, "", false, true, ""},
		{"grpc", grpc, all, "http/1.1,h2", true, true, model.FragmentTCP},
		{"hysteria2", hy2, all, "h3", false, true, ""},
		{"vision", vision, all, "http/1.1,h2", false, true, model.FragmentTCP},
		{"ws behind a CDN", ws, Options{CDN: true, Fragment: model.FragmentRecord}, "", false, false, model.FragmentRecord},
		{"anytls", anytls, Options{Fragment: model.FragmentRecord}, "", false, true, model.FragmentRecord},
		{"reality", reality, Options{Fragment: model.FragmentRecord}, "", false, false, model.FragmentRecord},
		{"an unknown way", ws, Options{Fragment: "fast"}, "", false, true, ""},
	} {
		tpl, err := proto.Parse(c.src)
		if err != nil {
			t.Fatal(err)
		}
		p, err := Proxy(tpl, Input{Name: "x", Host: pinned.Endpoint.Host, Port: 443, PortSpec: "443", PinSHA256: pinned.Endpoint.PinSHA256, Keys: testKeys, Options: c.o})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.Join(p.ALPN, ","); got != c.alpn {
			t.Errorf("%s: ALPN %q, want %q", c.name, got, c.alpn)
		}
		if (p.Smux != nil) != c.mux || c.mux && (p.Smux.Protocol != "yamux" || !p.Smux.Padding) {
			t.Errorf("%s: mux %+v, want %v", c.name, p.Smux, c.mux)
		}
		if (p.TLS.Pin != "") != c.pin {
			t.Errorf("%s: pin %q, want %v", c.name, p.TLS.Pin, c.pin)
		}
		if p.IPVersion != c.o.IPVersion {
			t.Errorf("%s: IP version %q", c.name, p.IPVersion)
		}
		if p.Fragment != c.fragment {
			t.Errorf("%s: fragment %q, want %q", c.name, p.Fragment, c.fragment)
		}
	}
}

// A host's own name is used as typed, with the user's values in place of the variables; a
// default host's too. One that fills to no name a proxy can have, blank or a policy of
// mihomo's, falls back to the inbound's; the marks no name has become spaces.
func TestHostNames(t *testing.T) {
	in := model.Inbound{ID: 1, Node: 1, Name: "Fast", Port: 443, PortSpec: "443", Config: tuicBehindCDN(), Hosts: []model.Host{
		{Name: "🇳🇱 NL · {days} дн."},
		{Name: "NL · осталось {left}"},
		{Name: "{name}"},
		{Name: "{name}"},
		{Name: "{brand}"},
		{},
		{Name: "{unknown} x"},
	}}
	other := model.Node{ID: 2, Name: "🇩🇪 DE"}
	vars := map[string]string{"days": "12", "left": "3.5 ГБ", "name": "a,\"b\"", "brand": "direct"}
	var got []string
	for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{in}, Nodes: []model.Node{hostsNode, other}, Vars: vars}) {
		got = append(got, p.Name)
	}
	want := []string{"🇳🇱 NL · 12 дн.", "NL · осталось 3.5 ГБ", "a  b", "a  b 2", "🇳🇱 Fast", "🇳🇱 Fast 2", "{unknown} x"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names:\n%q\nwant\n%q", got, want)
	}
	// A user's {name} that is a group's: numbered, as the apps refuse a proxy named so.
	groups := model.GroupNames{}.WithDefaults("")
	two := model.Inbound{ID: 2, Node: 1, Name: "Fast", Named: true, Port: 443, PortSpec: "443", Config: tuicBehindCDN(),
		Hosts: []model.Host{{Name: "{name}"}, {Name: "{name}"}, {Name: "proxy"}}}
	got = nil
	for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{two}, Nodes: []model.Node{hostsNode}, Vars: map[string]string{"name": "vpn"}, Groups: groups}) {
		got = append(got, p.Name)
	}
	if want := []string{"vpn 2", "vpn 3", "proxy 2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("names of groups:\n%q\nwant\n%q", got, want)
	}
	if got := HostNames([]model.Inbound{in}); len(got) != 6 {
		t.Fatalf("names with variables: %q", got)
	}
	long := fillName(strings.Repeat("я", 40)+"{name}", map[string]string{"name": strings.Repeat("ю", 40)})
	if n := len([]rune(long)); n != NameMax {
		t.Fatalf("a long name keeps %d letters", n)
	}
}

// A host with more addresses or TLS names gives each user one of them with its own, the
// same at every build, and users spread over them; the default host's too. Without a seed
// (the preview) it is the host's own.
func TestHostChoices(t *testing.T) {
	in := model.Inbound{ID: 1, Node: 1, Name: "Fast", Named: true, Port: 443, PortSpec: "443", Config: "type: vless\nws-path: /w\nmikan: {tls: node}\n",
		Hosts: []model.Host{
			{ID: 10, Addresses: []string{"a1.example.com", "a2.example.com"}},
			{ID: 11, Address: "b.example.com", Addresses: []string{"b1.example.com", "b2.example.com", "b3.example.com"}, SNI: "s.example.com", SNIs: []string{"s1.example.com"}},
		}}
	build := func(seed string) [][2]string {
		var out [][2]string
		for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{in}, Nodes: []model.Node{hostsNode}, Seed: seed}) {
			out = append(out, [2]string{p.Server, p.TLS.SNI})
		}
		return out
	}
	if got, want := build(""), [][2]string{{"nl.example.com", "nl.example.com"}, {"b.example.com", "s.example.com"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("without a seed: %q", got)
	}
	seen := map[string]bool{}
	for i := range 200 {
		seed := "token-" + strconv.Itoa(i)
		got := build(seed)
		if !reflect.DeepEqual(got, build(seed)) {
			t.Fatalf("seed %s picks differently", seed)
		}
		for j, p := range got {
			seen[strconv.Itoa(j)+" "+p[0]] = true
			seen[strconv.Itoa(j)+" sni "+p[1]] = true
		}
	}
	// The choice follows the host, not its place: one added before it changes nothing.
	moved := in
	moved.Hosts = []model.Host{in.Hosts[0], {ID: 5, Address: "x.example.com"}, in.Hosts[1]}
	for i := range 50 {
		seed := "token-" + strconv.Itoa(i)
		var got [][2]string
		for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{moved}, Nodes: []model.Node{hostsNode}, Seed: seed}) {
			got = append(got, [2]string{p.Server, p.TLS.SNI})
		}
		if want := build(seed)[1]; got[2] != want {
			t.Fatalf("seed %s: %q after a host before it, %q before", seed, got[2], want)
		}
	}
	// The address and the TLS name are picked apart: with one more of each, every pair comes.
	pair := in
	pair.Hosts = []model.Host{{ID: 7}, {ID: 8, Address: "p.example.com", Addresses: []string{"q.example.com"}, SNI: "p.example.com", SNIs: []string{"q.example.com"}}}
	pairs := map[[2]string]bool{}
	for i := range 100 {
		ps := Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{pair}, Nodes: []model.Node{hostsNode}, Seed: "token-" + strconv.Itoa(i)})
		pairs[[2]string{ps[1].Server, ps[1].TLS.SNI}] = true
	}
	if len(pairs) != 4 {
		t.Fatalf("pairs of address and SNI: %v", pairs)
	}
	// A template that takes no TLS name of clients' any more leaves the saved ones out.
	reality := in
	reality.Config = "type: vless\nreality-config: {dest: www.microsoft.com:443, private-key: " + realityKey(t) + ", short-id: [ab], server-names: [www.microsoft.com]}\n"
	for i := range 50 {
		for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{reality}, Nodes: []model.Node{hostsNode}, Seed: "token-" + strconv.Itoa(i)}) {
			if p.TLS.SNI == "s1.example.com" {
				t.Fatalf("REALITY got a saved SNI choice: %+v", p.TLS)
			}
		}
	}
	for _, k := range []string{"0 nl.example.com", "0 a1.example.com", "0 a2.example.com", "1 b.example.com", "1 b1.example.com", "1 b2.example.com", "1 b3.example.com",
		"1 sni s.example.com", "1 sni s1.example.com"} {
		if !seen[k] {
			t.Errorf("no user got %s: %v", k, seen)
		}
	}
}

// A host the user is not shown is left out, the default one too: the next one takes the
// inbound's name, and an inbound whose hosts are all hidden gives nothing. Its name's
// variables are not asked for.
func TestHiddenHosts(t *testing.T) {
	ins := []model.Inbound{
		{ID: 1, Node: 1, Name: "Fast", Named: true, Port: 443, PortSpec: "443", Config: tuicBehindCDN(), Hosts: []model.Host{
			{ID: 10, Address: "cdn.example.com", Hidden: true, Name: "{days}"},
			{ID: 11, Address: "direct.example.com"},
			{ID: 12, Address: "trial.example.com", Hidden: true},
			{ID: 13, Address: "last.example.com"},
		}},
		{ID: 2, Node: 1, Name: "Slow", Named: true, Port: 8443, PortSpec: "8443", Config: tuicBehindCDN(), Hosts: []model.Host{
			{ID: 20, Hidden: true},
			{ID: 21, Address: "x.example.com", Hidden: true},
		}},
	}
	type seen struct{ Name, Server string }
	var got []seen
	for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: ins, Nodes: []model.Node{hostsNode}}) {
		got = append(got, seen{p.Name, p.Server})
	}
	want := []seen{{"Fast", "direct.example.com"}, {"Fast 2", "last.example.com"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("proxies:\n%+v\nwant\n%+v", got, want)
	}
	if got := HostNames(ins); len(got) != 0 {
		t.Fatalf("names of hidden hosts asked for: %q", got)
	}
}

// The panel's way of splitting the TLS hello reaches the addresses that say nothing of
// their own, the default one of an inbound without hosts too; an address's own way goes
// over it, and its "off" keeps the hello whole.
func TestHostFragmentDefault(t *testing.T) {
	ws := "type: vless\nws-path: /w\nmikan: {tls: node}\n"
	bare := model.Inbound{ID: 1, Node: 1, Name: "Bare", Port: 443, PortSpec: "443", Config: ws}
	hosted := model.Inbound{ID: 2, Node: 1, Name: "Hosted", Port: 443, PortSpec: "443", Config: ws, Hosts: []model.Host{
		{}, {Address: "own.example.com", Fragment: model.FragmentTCP}, {Address: "off.example.com", Fragment: model.FragmentOff}}}
	for _, c := range []struct {
		def  string
		want []string
	}{
		{"", []string{"", "", "tcp", ""}},
		{model.FragmentRecord, []string{"record", "record", "tcp", ""}},
	} {
		var got []string
		for _, p := range Proxies(Profile{Keys: testKeys, Inbounds: []model.Inbound{bare, hosted}, Nodes: []model.Node{hostsNode}, Fragment: c.def}) {
			got = append(got, p.Fragment)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("default %q: %q, want %q", c.def, got, c.want)
		}
	}
}
