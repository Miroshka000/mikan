package serve

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/proto"
	"mikan/internal/sub/apps"
	"mikan/internal/sub/model"
	"mikan/internal/sub/subtest"
)

// The fingerprint is of the servers as the app connects to them, in their order: their names,
// the user's keys and NoAuto do not count, so a preview made with keys of its own and the
// device's fetch come to the same; an address, a port, a TLS name, a REALITY key, a path, the
// TLS split and a Shadowsocks server's own key do.
func TestConnFingerprint(t *testing.T) {
	made := func(keys proto.Slot) []model.Proxy {
		u := subtest.EveryType()
		u.Build.Inbounds = append(u.Build.Inbounds, subtest.Inbounds(1, 100, true)...)
		u.Build.Keys = keys
		return u.Proxies()
	}
	find := func(ps []model.Proxy, ok func(model.Proxy) bool) *model.Proxy {
		t.Helper()
		for i := range ps {
			if ok(ps[i]) {
				return &ps[i]
			}
		}
		t.Fatal("no such server")
		return nil
	}
	ps := made(subtest.Keys)
	base := ConnFingerprint(ps)
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(base) {
		t.Fatalf("not 16 lowercase hex: %q", base)
	}
	if !reflect.DeepEqual(ps, made(subtest.Keys)) {
		t.Fatal("the servers were changed by their fingerprint")
	}
	if ConnFingerprint(nil) != ConnFingerprint([]model.Proxy{}) || ConnFingerprint(nil) == base {
		t.Fatal("nil and none are the same, and not some servers")
	}

	other := proto.Slot{Name: "s000002", UUID: "5f0c2d0e-1b7a-4c4e-9f4e-3a3c0b6f1d22", Secret: "0th3r+S3cr3t="}
	if got := ConnFingerprint(made(other)); got != base {
		t.Errorf("another device's keys: %s, want %s", got, base)
	}
	renamed := made(subtest.Keys)
	for i := range renamed {
		renamed[i].Name, renamed[i].NoAuto = "server "+strconv.Itoa(i), !renamed[i].NoAuto
	}
	if got := ConnFingerprint(renamed); got != base {
		t.Errorf("names and NoAuto: %s, want %s", got, base)
	}

	for name, change := range map[string]func([]model.Proxy) []model.Proxy{
		"server": func(ps []model.Proxy) []model.Proxy { ps[0].Server = "198.51.100.1"; return ps },
		"port":   func(ps []model.Proxy) []model.Proxy { ps[0].Port++; return ps },
		"sni": func(ps []model.Proxy) []model.Proxy {
			find(ps, func(p model.Proxy) bool { return p.TLS != nil && p.TLS.SNI != "" }).TLS.SNI = "other.example.com"
			return ps
		},
		"reality key": func(ps []model.Proxy) []model.Proxy {
			find(ps, func(p model.Proxy) bool { return p.TLS != nil && p.TLS.Reality != nil }).TLS.Reality.PublicKey = "other"
			return ps
		},
		"path": func(ps []model.Proxy) []model.Proxy {
			find(ps, func(p model.Proxy) bool { return p.Transport != nil && p.Transport.Path != "" }).Transport.Path = "/other"
			return ps
		},
		"fragment": func(ps []model.Proxy) []model.Proxy { ps[0].Fragment = model.FragmentTCP; return ps },
		"shadowsocks server key": func(ps []model.Proxy) []model.Proxy {
			ss := find(ps, func(p model.Proxy) bool { return p.Type == "shadowsocks" })
			_, user, _ := strings.Cut(ss.Password, ":")
			ss.Password = "EBESExQVFhcYGRobHB0eHw==:" + user
			return ps
		},
		"order":    func(ps []model.Proxy) []model.Proxy { ps[0], ps[1] = ps[1], ps[0]; return ps },
		"one less": func(ps []model.Proxy) []model.Proxy { return ps[1:] },
	} {
		if got := ConnFingerprint(change(made(subtest.Keys))); got == base {
			t.Errorf("%s does not change it", name)
		}
	}

	// A template's setting JSON cannot hold (a map whose keys are not strings): the server
	// still counts, by its type and address.
	odd := func(server string) []model.Proxy {
		return []model.Proxy{{Type: "sudoku", Server: server, Port: 3000, Sudoku: &model.Sudoku{HTTPMask: map[string]any{"x": map[any]any{1: "a"}}}}}
	}
	if a := ConnFingerprint(odd("203.0.113.7")); a != ConnFingerprint(odd("203.0.113.7")) || a == ConnFingerprint(odd("203.0.113.8")) || a == ConnFingerprint(nil) {
		t.Errorf("a setting JSON cannot hold: %s", a)
	}
}

// A version reads back only in the very form ConnVersion writes it.
func TestParseConnVersion(t *testing.T) {
	ps := subtest.Defaults("").Proxies()
	for _, version := range []int64{0, 1, 1043, 1<<63 - 1} {
		v := ConnVersion(version, ps)
		n, fp, ok := ParseConnVersion(v)
		if !ok || n != version || fp != ConnFingerprint(ps) || v != strconv.FormatInt(version, 10)+"."+fp {
			t.Errorf("%q: %d %q %v", v, n, fp, ok)
		}
	}
	for _, v := range []string{
		"", "1043", "1043.", ".0f9e8d7c6b5a4932", "1043.0F9E8D7C6B5A4932", "1043.0f9e8d7c6b5a493", "1043.0f9e8d7c6b5a49321",
		"1043.0f9e8d7c6b5a493g", "-1.0f9e8d7c6b5a4932", "+1.0f9e8d7c6b5a4932", "01.0f9e8d7c6b5a4932", " 1.0f9e8d7c6b5a4932",
		"1.0f9e8d7c6b5a4932 ", "1.2.0f9e8d7c6b5a4932", "1,0f9e8d7c6b5a4932", "9223372036854775808.0f9e8d7c6b5a4932",
		strings.Repeat("1", 64) + ".0f9e8d7c6b5a4932",
	} {
		if n, fp, ok := ParseConnVersion(v); ok {
			t.Errorf("%q read as %d %q", v, n, fp)
		}
	}
}

// The app that lists "conn" in X-Mikan-Features gets X-Mikan-Conn with its profile in every
// format: the version of the very servers the answer holds, which is what a preview of the same
// request holds too (GET app/changes); with a stub, the version of none. A HEAD gets none, and
// every other request is answered header for header as before.
func TestConnHeader(t *testing.T) {
	const ua = "mihomo/1.19.32 Mikan/1.5.0"
	for _, target := range []string{"/" + testToken, "/" + testToken + "?format=singbox", "/" + testToken + "?format=xray", "/" + testToken + "?format=uri"} {
		for _, stub := range []bool{false, true} {
			sub := newSub(t, apps.Policy{NoBuiltin: true})
			sub.cfg.ConnVersion = 1043
			if stub {
				sub.keysErr = ErrDeviceLimit
			}
			w := fetchAs(t, sub, http.MethodGet, target, ua, apps.FeaturesHeader, "groups, conn")
			r := httptest.NewRequest(http.MethodGet, target, nil)
			r.Header.Set("User-Agent", ua)
			p := handlerOf(sub).Preview(sub, r)
			got := w.Header().Get(ConnHeader)
			if w.Code != 200 || (len(p.Served) == 0) != stub || got != ConnVersion(1043, p.Served) {
				t.Errorf("%s, stub %v: %d %q, preview's %d servers", target, stub, w.Code, got, len(p.Served))
			}
			plain := fetchAs(t, sub, http.MethodGet, target, ua, apps.FeaturesHeader, "groups")
			want := w.Header().Clone()
			want.Del(ConnHeader)
			if !reflect.DeepEqual(plain.Header(), want) || plain.Body.String() != w.Body.String() {
				t.Errorf("%s, stub %v: the app that does not ask got another answer:\n%v\n%v", target, stub, plain.Header(), want)
			}
		}
	}
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	if w := fetchAs(t, sub, http.MethodHead, "/"+testToken, ua, apps.FeaturesHeader, "conn"); w.Code != 200 || w.Header().Get(ConnHeader) != "" {
		t.Errorf("HEAD: %d %q", w.Code, w.Header().Get(ConnHeader))
	}
	// The panel's own failure holds no servers: an app that kept its version would be told at once
	// that its servers changed, and fetch again while the failure lasts.
	failing := newSub(t, apps.Policy{NoBuiltin: true})
	failing.keysErr = errors.New("the database is down")
	if w := fetchAs(t, failing, http.MethodGet, "/"+testToken, ua, apps.FeaturesHeader, "conn"); w.Code != http.StatusInternalServerError || w.Header().Get(ConnHeader) != "" {
		t.Errorf("a failure: %d %q", w.Code, w.Header().Get(ConnHeader))
	}
	if w := fetch(t, sub, ua, apps.FeaturesHeader, "Conn"); !strings.HasPrefix(w.Header().Get(ConnHeader), "0.") {
		t.Errorf("a source that keeps no version: %q", w.Header().Get(ConnHeader))
	}
}

// The servers of a sing-box or Xray answer are the ones its core carries: the trace and
// X-Mikan-Conn hold the config's servers, not those the core left out (a mihomo app that asks
// for sing-box keeps its XHTTP server, which sing-box has no form of; Xray has no TUIC).
func TestServedAreWhatTheCoreCarries(t *testing.T) {
	const ua = "mihomo/1.19.32 Mikan/1.5.0"
	for format, gone := range map[string]string{FormatSingBox: "VLESS XHTTP", FormatXray: "TUIC"} {
		sub := newSub(t, apps.Policy{NoBuiltin: true})
		target := "/" + testToken + "?format=" + format
		r := httptest.NewRequest(http.MethodGet, target, nil)
		r.Header.Set("User-Agent", ua)
		p := handlerOf(sub).Preview(sub, r)
		named := func(x model.Proxy) bool { return x.Name == gone }
		if p.Format != format || len(p.Served) == 0 || !slices.ContainsFunc(p.Proxies, named) || slices.ContainsFunc(p.Served, named) {
			var served []string
			for _, x := range p.Served {
				served = append(served, x.Name)
			}
			t.Errorf("%s: served %q of %d servers", format, served, len(p.Proxies))
		}
		w := fetchAs(t, sub, http.MethodGet, target, ua, apps.FeaturesHeader, "conn")
		if got := w.Header().Get(ConnHeader); got != ConnVersion(0, p.Served) {
			t.Errorf("%s: %q, want the version of the servers carried", format, got)
		}
	}
}

// An own template that keeps a server's name for an outbound or a proxy of its own leaves
// that server out of the sing-box config, and so out of the servers the answer holds and its
// X-Mikan-Conn. Xray gives every server it carries a config of its own, of an own Clash
// profile too.
func TestServedLeaveOutWhatATemplateTakes(t *testing.T) {
	const ua = "mihomo/1.19.32 Mikan/1.5.0"
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	all := previewOf(sub, "/"+testToken+"?format=singbox", ua).Served
	if len(all) < 2 {
		t.Fatalf("served %d servers", len(all))
	}
	name, err := json.Marshal(all[0].Name)
	if err != nil {
		t.Fatal(err)
	}
	ownSingBox := `{"outbounds": [{"type": "direct", "tag": ` + string(name) + `}, {"type": "selector", "tag": "VPN", "outbounds": [], "mikan": {}}]}`
	ownClash := "proxies:\n  - {name: " + string(name) + ", type: socks5, server: 198.51.100.1, port: 1080}\n" +
		"proxy-groups:\n  - {name: VPN, type: select, include-all-proxies: true}\nrules:\n  - MATCH,VPN\n"
	for _, c := range []struct {
		core   model.Core
		format string
		body   string
		served bool
	}{
		{model.CoreSingBox, FormatSingBox, ownSingBox, false},
		{model.CoreMihomo, FormatSingBox, ownClash, false},
		{model.CoreMihomo, FormatXray, ownClash, true},
	} {
		sub.cfg.Templates = []model.Template{{ID: 5, Core: c.core, Default: true, Body: c.body}}
		target := "/" + testToken + "?format=" + c.format
		p := previewOf(sub, target, ua)
		served := slices.ContainsFunc(p.Served, func(x model.Proxy) bool { return x.Name == all[0].Name })
		if p.TemplateFailed || p.Template.ID != 5 || len(p.Served) == 0 || served != c.served {
			t.Errorf("%s of a %s template: failed %v, %s served: %v", c.format, c.core, p.TemplateFailed, all[0].Name, served)
		}
		w := fetchAs(t, sub, http.MethodGet, target, ua, apps.FeaturesHeader, "conn")
		if got := w.Header().Get(ConnHeader); got != ConnVersion(0, p.Served) {
			t.Errorf("%s of a %s template: %q, want the version of the servers served", c.format, c.core, got)
		}
	}
}
