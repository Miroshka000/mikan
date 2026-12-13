package xray

import (
	"encoding/base64"
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/subtest"
)

func links(t *testing.T, u subtest.User) []string {
	t.Helper()
	s, _, err := Links(u.Proxies(), apps.App{})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(s, "\n")
}

func TestURIs(t *testing.T) {
	lines := links(t, subtest.Defaults("ab12"))
	if len(lines) != 4 {
		t.Fatalf("got %d links", len(lines))
	}
	byName := map[string]*url.URL{}
	for _, l := range lines {
		u, err := url.Parse(l)
		if err != nil {
			t.Fatal(err)
		}
		byName[u.Fragment] = u
	}
	xhttp := byName["VLESS XHTTP"]
	if lines[0] != xhttp.String() || xhttp.Host != "203.0.113.7:443" ||
		xhttp.Query().Get("type") != "xhttp" || xhttp.Query().Get("mode") != "stream-one" || !strings.HasPrefix(xhttp.Query().Get("path"), "/") {
		t.Fatalf("xhttp must be the first link, on 443: %v", lines)
	}
	vision := byName["VLESS Vision"]
	q := vision.Query()
	if vision.Scheme != "vless" || vision.User.Username() != "0b4ddc4c-7c4f-4a36-9d62-6f1a44b8c4e1" || vision.Host != "203.0.113.7:8443" ||
		q.Get("flow") != "xtls-rprx-vision" || q.Get("security") != "reality" || q.Get("pbk") == "" || q.Get("sid") == "" || q.Get("sni") != "www.example.com" {
		t.Fatalf("vision link: %s", vision)
	}
	hy2 := byName["Hysteria2"]
	if hy2.Scheme != "hysteria2" || hy2.User.Username() != "S3cr3t+/=" || hy2.Query().Get("pinSHA256") != "ab12" || hy2.Query().Get("obfs") != "salamander" {
		t.Fatalf("hy2 link: %s", hy2)
	}
	tuic := byName["TUIC"]
	pw, _ := tuic.User.Password()
	if tuic.Scheme != "tuic" || pw != "S3cr3t+/=" || tuic.Query().Get("allow_insecure") != "1" || tuic.Query().Get("pinSHA256") != "ab12" {
		t.Fatalf("tuic link: %s", tuic)
	}
}

func TestURIsWithRealCertificateDoNotPin(t *testing.T) {
	all := strings.Join(links(t, subtest.Defaults("")), "\n")
	if strings.Contains(all, "insecure") || strings.Contains(all, "pinSHA256") {
		t.Fatalf("real certificate must be verified normally: %s", all)
	}
}

// A name the admin typed goes into the link as typed.
func TestCustomNames(t *testing.T) {
	u := subtest.Defaults("")
	u.Build.Inbounds[0].Name, u.Build.Inbounds[0].Named = "🇳🇱 Нидерланды", true
	first, _ := url.Parse(links(t, u)[0])
	if first.Fragment != "🇳🇱 Нидерланды" {
		t.Fatalf("link name: %q", first.Fragment)
	}
}

// The panel's default fingerprint reaches every uTLS link; an inbound's own one wins.
func TestDefaultFingerprint(t *testing.T) {
	u := subtest.Defaults("ab12")
	u.Build.Fingerprint = "firefox"
	for i, in := range u.Build.Inbounds {
		if in.Name == "VLESS Vision" {
			tpl, err := proto.Parse(in.Config)
			if err != nil || proto.SetFingerprint(tpl, "safari") != nil {
				t.Fatal(err)
			}
			u.Build.Inbounds[i].Config = proto.Marshal(tpl)
		}
	}
	want := map[string]string{"VLESS XHTTP": "firefox", "VLESS Vision": "safari"}
	for _, l := range links(t, u) {
		u, err := url.Parse(l)
		if err != nil {
			t.Fatal(err)
		}
		if fp := u.Query().Get("fp"); fp != want[u.Fragment] {
			t.Errorf("%s: fp=%q, want %q", u.Fragment, fp, want[u.Fragment])
		}
	}
}

// A REALITY server that lets in only the post-quantum key exchange gets chrome in its link in
// place of another fingerprint of the list, as in the Xray and sing-box configs: the apps that
// take links run those cores. An own fingerprint stays, and so does one without the exchange;
// the preview tells of what it replaced, not of an own link.
func TestRealityLinkPostQuantumFingerprint(t *testing.T) {
	reality := func(fp string, mlkem bool) model.Proxy {
		return model.Proxy{Name: fp, Type: "vless", Server: "203.0.113.7", Port: 443, UUID: subtest.Keys.UUID, Transport: &model.Transport{Network: "tcp"},
			TLS: &model.TLS{SNI: "www.example.com", Fingerprint: fp, Reality: &model.Reality{PublicKey: "pbk", ShortID: "a1b2", MLKEM: mlkem}}}
	}
	for _, c := range []struct {
		p    model.Proxy
		want string
	}{
		{reality("firefox", true), "chrome"},
		{reality("safari", true), "chrome"},
		{reality("chrome120", true), "chrome120"},
		{reality("firefox", false), "firefox"},
	} {
		u, err := url.Parse(linkFor(c.p, apps.App{}))
		if err != nil || u.Query().Get("fp") != c.want {
			t.Errorf("%s (MLKEM %v): %v %v, want fp=%s", c.p.Name, c.p.TLS.Reality.MLKEM, u, err, c.want)
		}
	}
	own := reality("ios", true)
	own.Name, own.RawFormats = "own", &model.RawClientFormats{URI: "vless://{uuid}@{server}:{port}?fp=ios#{name}"}
	notes := LinkNotes([]model.Proxy{reality("firefox", true), reality("chrome120", true), reality("safari", false), own})
	if want := []model.Note{{Core: "xray", Subject: "firefox", Code: "fingerprint_mlkem"}}; !slices.Equal(notes, want) {
		t.Fatalf("notes: %+v, want %+v", notes, want)
	}
}

// The mihomo-only protocols have no link: they stay out, and a subscription of nothing else
// has nothing to give.
func TestLinksOfWhatHasOne(t *testing.T) {
	ps := []model.Proxy{{Name: "tt", Type: "trusttunnel", Server: "vpn.example.com", Port: 443}, {Name: "ss", Type: "shadowsocks", Server: "vpn.example.com", Port: 6443, Cipher: "2022-blake3-aes-128-gcm", Password: "k"}}
	s, in, err := Links(ps, apps.App{})
	if err != nil || len(in) != 1 || in[0].Name != "ss" || strings.Count(s, "\n") != 0 || !strings.HasPrefix(s, "ss://") {
		t.Fatalf("links: %q %v %v", s, in, err)
	}
	if _, _, err := Links(ps[:1], apps.App{}); !errors.Is(err, model.ErrNoProxies) {
		t.Fatalf("no link at all: %v", err)
	}
	if _, _, err := Links(nil, apps.App{}); !errors.Is(err, model.ErrNoProxies) {
		t.Fatalf("no proxies: %v", err)
	}
}

// Mieru's link is its own simple one, as Mieru's client writes it (mierus://): the user and the
// password, the address without a port, the port and the transport in the query, and the
// profile named after the server, as the link's name is. An IPv6 address goes in brackets.
func TestMieruLink(t *testing.T) {
	p := model.Proxy{Name: "🇳🇱 Mieru", Type: "mieru", Server: "vpn.example.com", Port: 2999, Username: "s000001", Password: "S3cr3t+/=", UDP: true}
	const want = "mierus://s000001:S3cr3t+%2F=@vpn.example.com?port=2999&profile=%F0%9F%87%B3%F0%9F%87%B1+Mieru&protocol=TCP#%F0%9F%87%B3%F0%9F%87%B1%20Mieru"
	if got := linkFor(p, apps.App{}); got != want {
		t.Fatalf("link:\n%s\nwant\n%s", got, want)
	}
	u, err := url.Parse(want)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if pw, _ := u.User.Password(); u.Scheme != "mierus" || u.User.Username() != "s000001" || pw != "S3cr3t+/=" || u.Host != "vpn.example.com" || u.Fragment != p.Name {
		t.Errorf("read back: %+v", u)
	}
	if q.Get("port") != "2999" || q.Get("protocol") != "TCP" || q.Get("profile") != p.Name || len(q) != 3 {
		t.Errorf("query: %v", q)
	}
	p.Server = "2001:db8::1"
	if u, err := url.Parse(linkFor(p, apps.App{})); err != nil || u.Host != "[2001:db8::1]" || u.Hostname() != "2001:db8::1" || u.Port() != "" {
		t.Fatalf("IPv6: %s %v", linkFor(p, apps.App{}), err)
	}
}

// A subscription is base64 of the lines, a stub a placeholder a line, each named after the
// reason, in order.
func TestEncodeAndStub(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(string(Encode(Stub("⛔ Нет мест —", "откройте ссылку в браузере"))))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	for i, want := range []string{"⛔ Нет мест —", "откройте ссылку в браузере"} {
		if len(lines) != 2 {
			t.Fatalf("stub: %q", raw)
		}
		u, err := url.Parse(lines[i])
		if err != nil || u.Scheme != "vless" || u.Host != "127.0.0.1:1" || u.Fragment != want {
			t.Errorf("stub %d: %s %v", i, lines[i], err)
		}
	}
}

// An own share link's {server} is an authority: an IPv6 address goes in brackets, or the
// apps read part of it as the port.
func TestCustomURIBracketsIPv6(t *testing.T) {
	const tmpl = "vless://{uuid}@{server}:{port}#{name}"
	for server, want := range map[string]string{
		"2001:db8::1":      "vless://" + subtest.Keys.UUID + "@[2001:db8::1]:443#N",
		"203.0.113.10":     "vless://" + subtest.Keys.UUID + "@203.0.113.10:443#N",
		"node.example.com": "vless://" + subtest.Keys.UUID + "@node.example.com:443#N",
	} {
		p := model.Proxy{Name: "N", Type: "vless", Server: server, Port: 443, UUID: subtest.Keys.UUID, RawFormats: &model.RawClientFormats{URI: tmpl}}
		if got := linkFor(p, apps.App{}); got != want {
			t.Errorf("%s: %s, want %s", server, got, want)
		}
		u, err := url.Parse(linkFor(p, apps.App{}))
		if err != nil {
			t.Fatalf("%s: %v", server, err)
		}
		if u.Hostname() != server || u.Port() != "443" {
			t.Errorf("%s: parsed host %q port %q", server, u.Hostname(), u.Port())
		}
	}
}

// A proxy made past build, TUIC without an ALPN or XHTTP without its settings, still gets a
// link: a panic would fail the whole subscription.
func TestLinkOfAProxyWithoutOptionalParts(t *testing.T) {
	tuic := linkFor(model.Proxy{Name: "T", Type: "tuic", Server: "203.0.113.10", Port: 443, UUID: subtest.Keys.UUID, Password: "p", Congestion: "bbr"}, apps.App{})
	u, err := url.Parse(tuic)
	if err != nil || u.Scheme != "tuic" || u.Query().Has("alpn") {
		t.Fatalf("tuic: %s %v", tuic, err)
	}
	xhttp := linkFor(model.Proxy{Name: "X", Type: "vless", Server: "203.0.113.10", Port: 443, UUID: subtest.Keys.UUID,
		Transport: &model.Transport{Network: "xhttp", Path: "/p"}}, apps.App{})
	u, err = url.Parse(xhttp)
	if q := u.Query(); err != nil || q.Get("type") != "xhttp" || q.Get("path") != "/p" || q.Has("mode") || q.Has("extra") {
		t.Fatalf("xhttp: %s %v", xhttp, err)
	}
}

// A VLESS link takes VLESS Encryption in place of none, beside the flow; a Hysteria2 link the
// range the app hops its ports over (mport), beside the obfuscation.
func TestLinkEncryptionAndHoppingPorts(t *testing.T) {
	vless := model.Proxy{Name: "PQ", Type: "vless", Server: "203.0.113.10", Port: 443, UUID: subtest.Keys.UUID,
		Encryption: "mlkem768x25519plus.native.1rtt.pub", Flow: "xtls-rprx-vision"}
	if got, want := linkFor(vless, apps.App{}), "vless://"+subtest.Keys.UUID+"@203.0.113.10:443?encryption=mlkem768x25519plus.native.1rtt.pub&flow=xtls-rprx-vision#PQ"; got != want {
		t.Errorf("vless:\n%s\nwant\n%s", got, want)
	}
	hy2 := model.Proxy{Name: "H", Type: "hysteria2", Server: "203.0.113.10", Port: 443, Ports: "20000-30000", Password: "p",
		Obfs: &model.Obfs{Type: "salamander", Password: "o"}}
	if got, want := linkFor(hy2, apps.App{}), "hysteria2://p@203.0.113.10:443/?mport=20000-30000&obfs=salamander&obfs-password=o#H"; got != want {
		t.Errorf("hysteria2:\n%s\nwant\n%s", got, want)
	}
}

// An own share link's {raw_name} is the name on one line: a line break in a name written to
// the database past the panel adds no link of its own to the list.
func TestCustomURIRawNameStaysOnItsLine(t *testing.T) {
	p := model.Proxy{Name: "N\r\nvless://evil@198.51.100.1:443#x\x00", Type: "vless", Server: "203.0.113.10", Port: 443, UUID: subtest.Keys.UUID,
		RawFormats: &model.RawClientFormats{URI: "vless://{uuid}@{server}:{port}#{raw_name}"}}
	s, _, err := Links([]model.Proxy{p}, apps.App{})
	if want := "vless://" + subtest.Keys.UUID + "@203.0.113.10:443#Nvless://evil@198.51.100.1:443#x"; err != nil || s != want {
		t.Fatalf("links: %q %v, want %q", s, err, want)
	}
}

func TestRawClientFormatsPreserveTag(t *testing.T) {
	p := model.Proxy{
		Name:   "UniqueVLESS",
		Type:   "vless",
		Server: "203.0.113.10",
		Port:   443,
		UUID:   subtest.Keys.UUID,
		RawFormats: &model.RawClientFormats{
			Xray: map[string]any{"tag": "hijacked", "sendThrough": "0.0.0.0"},
		},
	}
	o, ok := outbound(p, "UniqueVLESS", false)
	if !ok || o["tag"] != "UniqueVLESS" || o["sendThrough"] != "0.0.0.0" {
		t.Fatalf("xray outbound = %+v (ok=%v), want tag UniqueVLESS", o, ok)
	}
}

// A custom ShadowQUIC ALPN is available only to apps that read the parameter.
func TestSMProxyShadowQUICALPN(t *testing.T) {
	p := model.Proxy{Name: "Custom", Type: "shadowquic", Server: "203.0.113.1", Port: 443, Username: "user", Password: "pw", ALPN: []string{"test-alpn", "h3"}, TLS: &model.TLS{SNI: "example.com"}}
	for _, tc := range []struct {
		ua    string
		reads bool
	}{
		{"SMProxy/3.0.12/661-Android", false},
		{"SMProxy/3.0.13/662-Android", true},
		{"SMProxy/3.0.12/661-AndroidTV", false},
		{"SMProxy/3.0.13/662-AndroidTV", true},
		{"SMProxy/3.0.78/512-iOS", false},
		{"SMProxy/3.0.78/513-iOS", true},
		{"SMProxy/2.0.82/434-Windows", false},
		{"SMProxy/2.0.83/435-Windows", true},
		{"Shadowrocket/2592", false},
	} {
		t.Run(tc.ua, func(t *testing.T) {
			raw, kept, err := Links([]model.Proxy{p}, apps.DetectApp(tc.ua))
			if !tc.reads {
				if !errors.Is(err, model.ErrNoProxies) || raw != "" || len(kept) != 0 {
					t.Errorf("app without custom ALPN received %q: %v", raw, err)
				}
				return
			}
			if err != nil || len(kept) != 1 {
				t.Fatalf("links: %v", err)
			}
			u, err := url.Parse(raw)
			if err != nil || u.Query().Get("alpn") != "test-alpn,h3" || u.Query().Get("sni") != "example.com" {
				t.Errorf("wrong link %s (%v)", raw, err)
			}
		})
	}
}

// A default ShadowQUIC link has sni but no alpn, with implicit or explicit h3.
func TestSMProxyShadowQUICDefaultALPN(t *testing.T) {
	for _, tc := range []struct {
		name string
		alpn []string
	}{
		{"implicit", nil},
		{"explicit", []string{"h3"}},
	} {
		for _, ua := range []string{
			"SMProxy/3.0.12/661-Android",
			"SMProxy/3.0.13/662-Android",
			"SMProxy/3.0.78/512-iOS",
			"SMProxy/3.0.78/513-iOS",
			"SMProxy/2.0.82/434-Windows",
			"SMProxy/2.0.83/435-Windows",
		} {
			t.Run(tc.name+"/"+ua, func(t *testing.T) {
				p := model.Proxy{Name: "Default", Type: "shadowquic", Server: "203.0.113.1", Port: 443, Username: "user", Password: "pw", ALPN: tc.alpn, TLS: &model.TLS{SNI: "example.com"}}
				const want = "shadowquic://user:pw@203.0.113.1:443?sni=example.com#Default"
				raw, kept, err := Links([]model.Proxy{p}, apps.DetectApp(ua))
				if err != nil || len(kept) != 1 || raw != want {
					t.Errorf("got %q (%v), want %q", raw, err, want)
				}
			})
		}
	}
}
