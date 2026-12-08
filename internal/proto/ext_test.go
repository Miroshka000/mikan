package proto

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// jsonExt is how Ext read the mikan section before: through JSON, into fields named as the
// keys are.
func jsonExt(t Template) Ext {
	var e struct {
		Flow   string `json:"flow"`
		TLS    string `json:"tls"`
		Expert bool   `json:"expert"`
		Client struct {
			Server      string `json:"server"`
			Port        int    `json:"port"`
			SNI         string `json:"sni"`
			Host        string `json:"host"`
			Fingerprint string `json:"fingerprint"`
		} `json:"client"`
		ClientFormats *ClientFormats `json:"client_formats"`
		CDN           *CDN           `json:"cdn"`
		SNI443        bool           `json:"sni443"`
	}
	if raw, ok := t[extKey]; ok {
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &e)
	}
	c := e.Client
	return Ext{Flow: e.Flow, TLS: e.TLS, Expert: e.Expert, ClientFormats: e.ClientFormats, CDN: e.CDN, SNI443: e.SNI443,
		Client: ClientOverrides{Server: c.Server, Port: c.Port, SNI: c.SNI, Host: c.Host, Fingerprint: c.Fingerprint}}
}

// asJSON is e with the client formats' values as JSON gives them, numbers as float64.
func asJSON(e Ext) Ext {
	f := e.ClientFormats
	if f == nil {
		return e
	}
	via := func(m map[string]any) map[string]any {
		if m == nil {
			return nil
		}
		b, _ := json.Marshal(m)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	e.ClientFormats = &ClientFormats{Clash: via(f.Clash), Singbox: via(f.Singbox), Xray: via(f.Xray), URI: f.URI}
	return e
}

// Ext reads the section as it did through JSON, values of the wrong type included: a field
// they do not fit stays empty, a client_formats or cdn set to anything but null is there.
func TestExtReadsAsJSONDid(t *testing.T) {
	sections := []string{
		"",
		"mikan: x\n",
		"mikan: [a]\n",
		"mikan: null\n",
		"mikan: {}\n",
		"mikan: {tls: node}\n",
		"mikan: {flow: xtls-rprx-vision, tls: node, expert: true, sni443: true,\n" +
			"  client: {server: cdn.example.com, port: 8443, sni: a.example.com, host: h.example.com, fingerprint: ios, xhttp: {session-table: hex}},\n" +
			"  client_formats: {clash: {tfo: true, ports: [1, 2], opts: {x: y}}, singbox: {tcp_fast_open: true}, xray: {mux: {enabled: true}}, uri: 'vless://x'},\n" +
			"  cdn: {header: CF-Connecting-IP, trusted: [cloudflare, 10.0.0.0/8]}}\n",
		"mikan: {flow: 5, tls: true, expert: yes-please, sni443: 1, zzz: [1]}\n",
		"mikan: {client: x}\n",
		"mikan: {client: [a]}\n",
		"mikan: {client: null}\n",
		"mikan: {client: {port: '443'}}\n",
		"mikan: {client: {port: 443.0}}\n",
		"mikan: {client: {port: 443.5}}\n",
		"mikan: {client: {port: -1}}\n",
		"mikan: {client: {port: 1e20}}\n",
		"mikan: {client: {port: 18446744073709551615}}\n",
		"mikan: {client: {server: 5, sni: [a], host: {}, fingerprint: null}}\n",
		"mikan: {client_formats: x}\n",
		"mikan: {client_formats: [a]}\n",
		"mikan: {client_formats: null}\n",
		"mikan: {client_formats: {}}\n",
		"mikan: {client_formats: {clash: x, singbox: [1], xray: null, uri: 5}}\n",
		"mikan: {client_formats: {clash: {}}}\n",
		"mikan: {cdn: x}\n",
		"mikan: {cdn: []}\n",
		"mikan: {cdn: null}\n",
		"mikan: {cdn: {}}\n",
		"mikan: {cdn: {header: 5, trusted: cloudflare}}\n",
		"mikan: {cdn: {trusted: [cloudflare, 5, null, [x]]}}\n",
		"mikan: {cdn: {trusted: []}}\n",
	}
	for _, sec := range sections {
		tpl := mustParse(t, "type: vless\n"+sec)
		if got, want := asJSON(tpl.Ext()), asJSON(jsonExt(tpl)); !reflect.DeepEqual(got, want) {
			t.Errorf("%q:\n got %#v\nwant %#v", sec, got, want)
		}
	}
	// The node gets the template as JSON (FromJSON): its numbers are float64 to begin with.
	raw := []byte(`{"type":"vless","mikan":{"tls":"node","client":{"port":8443},"client_formats":{"clash":{"up":100}}}}`)
	tpl, err := FromJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := asJSON(tpl.Ext()), asJSON(jsonExt(tpl)); !reflect.DeepEqual(got, want) {
		t.Errorf("from JSON:\n got %#v\nwant %#v", got, want)
	}
}

// An expert's own client config gives its whole numbers as integers: one went out to a Clash
// profile as a float, 8388608 written as 8.388608e+06, whether the template held it as the
// integer or, stored from the panel's API, as the float.
func TestExtKeepsTheNumbersOfClientFormats(t *testing.T) {
	stored := mustParse(t, "type: hysteria2\nmikan: {client_formats: {clash: {initial-stream-receive-window: 8.388608e+06, ratio: 1.5}}}\n")
	if cf := stored.Ext().ClientFormats; cf == nil || cf.Clash["initial-stream-receive-window"] != 8388608 || cf.Clash["ratio"] != 1.5 {
		t.Fatalf("stored as a float: %#v", cf)
	}
	tpl := mustParse(t, "type: hysteria2\nmikan: {client_formats: {clash: {initial-stream-receive-window: 8388608}}}\n")
	cf := tpl.Ext().ClientFormats
	if cf == nil {
		t.Fatal("no client formats")
	}
	if v := cf.Clash["initial-stream-receive-window"]; v != 8388608 {
		t.Fatalf("window = %#v, want the integer 8388608", v)
	}
	// The copy is the reader's own: changing it leaves the template as it was.
	cf.Clash["initial-stream-receive-window"] = 1
	if v := tpl.Ext().ClientFormats.Clash["initial-stream-receive-window"]; v != 8388608 {
		t.Fatalf("the template changed with the copy: %#v", v)
	}
}

// The panel's API takes an expert's own client config as JSON, whose numbers are float64: the
// template keeps the whole ones as integers, which YAML wrote from a million on as floats
// (8.388608e+06), and the others as they are.
func TestClientFormatsFromJSONKeepTheirIntegers(t *testing.T) {
	var cf ClientFormats
	if err := json.Unmarshal([]byte(`{"clash":{"initial-stream-receive-window":8388608,"ratio":1.5,"opts":{"list":[1,2.5]}}}`), &cf); err != nil {
		t.Fatal(err)
	}
	tpl := mustParse(t, "type: hysteria2\n")
	if err := SetClientFormats(tpl, &cf); err != nil {
		t.Fatal(err)
	}
	src := Marshal(tpl)
	if !strings.Contains(src, "initial-stream-receive-window: 8388608\n") {
		t.Fatalf("the window is not the integer:\n%s", src)
	}
	want := map[string]any{"initial-stream-receive-window": 8388608, "ratio": 1.5, "opts": map[string]any{"list": []any{1, 2.5}}}
	if got := mustParse(t, src).Ext().ClientFormats; got == nil || !reflect.DeepEqual(got.Clash, want) {
		t.Fatalf("stored %#v", got)
	}
	if cf.Clash["initial-stream-receive-window"] != float64(8388608) {
		t.Fatalf("the caller's config changed: %#v", cf.Clash)
	}
}

// A value JSON cannot hold (infinity) in one corner of the section blanked all of it: the
// template lost its tls: node with it.
func TestExtOfASectionJSONCannotHold(t *testing.T) {
	tpl := Template{"type": "vless", "mikan": map[string]any{"tls": "node",
		"client_formats": map[string]any{"clash": map[string]any{"weight": math.Inf(1)}}}}
	if e := tpl.Ext(); e.TLS != "node" || e.ClientFormats == nil || e.ClientFormats.Clash == nil {
		t.Fatalf("ext = %+v", e)
	}
}

// Ext reads the keys as they are spelled: one written in other letters is no key of it, as
// with every other section the panel reads.
func TestExtReadsExactKeys(t *testing.T) {
	tpl := mustParse(t, "type: vless\nmikan: {tls: node, client: {SNI: a.example.com, Server: cdn.example.com}}\n")
	if c := tpl.Ext().Client; c != (ClientOverrides{}) {
		t.Fatalf("client = %+v, want none", c)
	}
}

// What the setters write, Ext reads back the same from the YAML the panel stores.
func TestExtRoundTrip(t *testing.T) {
	tpl := mustParse(t, "type: vless\nws-path: /ws\nmikan: {tls: node}\n")
	cf := &ClientFormats{Clash: map[string]any{"tfo": true, "initial-stream-receive-window": 8388608},
		Singbox: map[string]any{"tcp_fast_open": true}, URI: "vless://{uuid}@{server}:{port}"}
	cdn := &CDN{Header: "CF-Connecting-IP", Trusted: []string{"cloudflare", "10.0.0.0/8"}}
	for _, err := range []error{
		SetClientEndpoint(tpl, "cdn.example.com", 8443, "", "h.example.com"),
		SetFingerprint(tpl, "ios"),
		SetCDN(tpl, cdn),
		SetClientFormats(tpl, cf),
		SetSNI443(tpl, true),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	SetExpert(tpl, true)
	want := Ext{TLS: "node", Expert: true, SNI443: true, ClientFormats: cf, CDN: cdn,
		Client: ClientOverrides{Server: "cdn.example.com", Port: 8443, Host: "h.example.com", Fingerprint: "ios"}}
	if got := tpl.Ext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("written:\n got %#v\nwant %#v", got, want)
	}
	back := mustParse(t, Marshal(tpl))
	if got := back.Ext(); !reflect.DeepEqual(got, want) {
		t.Fatalf("stored:\n got %#v\nwant %#v", got, want)
	}
	if !reflect.DeepEqual(back[extKey], tpl[extKey]) {
		t.Fatalf("the section changed on the way:\n%#v\n%#v", back[extKey], tpl[extKey])
	}
}

// Each setter of the mikan section writes what Ext reads back, and leaves the keys it does
// not write as they were: a key the panel does not know, a value of another type than its
// field's, the apps' XHTTP settings and the expert's client configs.
func TestExtSettersKeepTheRest(t *testing.T) {
	tpl := mustParse(t, "type: vless\nws-path: /ws\nmikan:\n  tls: node\n  flow: 5\n  zzz: [1]\n"+
		"  client: {port: '443', xhttp: {session-table: hex}}\n  client_formats: {clash: {tfo: true}}\n")
	was := tpl.Clone()[extKey].(map[string]any)
	steps := []struct {
		name  string
		set   func() error
		check func(Ext) bool
	}{
		{"fingerprint", func() error { return SetFingerprint(tpl, "ios") }, func(e Ext) bool { return e.Client.Fingerprint == "ios" }},
		{"sni443", func() error { return SetSNI443(tpl, true) }, func(e Ext) bool { return e.SNI443 }},
		{"cdn", func() error { return SetCDN(tpl, &CDN{}) }, func(e Ext) bool { return e.CDN != nil && e.CDN.Header == "" }},
		{"expert", func() error { SetExpert(tpl, true); return nil }, func(e Ext) bool { return e.Expert }},
		{"no sni443", func() error { return SetSNI443(tpl, false) }, func(e Ext) bool { return !e.SNI443 }},
		{"no cdn", func() error { return SetCDN(tpl, nil) }, func(e Ext) bool { return e.CDN == nil }},
		{"no expert", func() error { SetExpert(tpl, false); return nil }, func(e Ext) bool { return !e.Expert }},
		{"no fingerprint", func() error { return SetFingerprint(tpl, "") }, func(e Ext) bool { return e.Client.Fingerprint == "" }},
	}
	for _, s := range steps {
		if err := s.set(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if e := tpl.Ext(); !s.check(e) || e.TLS != "node" {
			t.Fatalf("%s: ext = %+v", s.name, e)
		}
		sec := tpl[extKey].(map[string]any)
		for _, k := range []string{extFlow, "zzz", extClientFormats} {
			if !reflect.DeepEqual(sec[k], was[k]) {
				t.Fatalf("%s: %s changed: %#v", s.name, k, sec[k])
			}
		}
		if client := sec[extClient].(map[string]any); client[clientPort] != "443" || client[clientXHTTP] == nil {
			t.Fatalf("%s: the client part lost a key: %#v", s.name, client)
		}
	}
	// Each set was taken back: the section is the one read.
	if !reflect.DeepEqual(tpl[extKey], was) {
		t.Fatalf("the section is not as it was: %#v", tpl[extKey])
	}
	// The endpoint owns the client's port; the apps' XHTTP settings stay with it.
	if err := SetClientEndpoint(tpl, "cdn.example.com", 8443, "", "h.example.com"); err != nil {
		t.Fatal(err)
	}
	if c := tpl.Ext().Client; c.Server != "cdn.example.com" || c.Port != 8443 || c.Host != "h.example.com" || xhttpClient(tpl) == nil {
		t.Fatalf("endpoint: %+v %#v", c, tpl[extKey])
	}
	if err := SetClientEndpoint(tpl, "", 0, "", ""); err != nil {
		t.Fatal(err)
	}
	if c := tpl.Ext().Client; c != (ClientOverrides{}) || xhttpClient(tpl) == nil {
		t.Fatalf("no endpoint: %+v %#v", c, tpl[extKey])
	}
	if err := SetClientFormats(tpl, nil); err != nil || tpl.Ext().ClientFormats != nil {
		t.Fatalf("formats left: %v %+v", err, tpl.Ext())
	}
	if sec := tpl[extKey].(map[string]any); sec["zzz"] == nil || sec[extFlow] != 5 {
		t.Fatalf("the keys the formats do not own went with them: %#v", sec)
	}
}

// A setter that takes out the last key of the section takes the section out, and the client
// part with its last key; one over a client part that is not a map leaves it to the checks.
func TestExtSettersTidyUp(t *testing.T) {
	tpl := mustParse(t, "type: vless\nws-path: /ws\nmikan: {tls: node}\n")
	if err := SetClientEndpoint(tpl, "cdn.example.com", 8443, "", ""); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{extTLS: "node", extClient: map[string]any{clientServer: "cdn.example.com", clientPort: 8443}}
	if !reflect.DeepEqual(tpl[extKey], want) {
		t.Fatalf("section = %#v", tpl[extKey])
	}
	if err := SetClientEndpoint(tpl, "", 0, "", ""); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tpl[extKey], map[string]any{extTLS: "node"}) {
		t.Fatalf("an empty client part stayed: %#v", tpl[extKey])
	}
	if err := ApplySchemaFields(tpl, map[string]any{"security": "reality"}, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := tpl[extKey]; ok {
		t.Fatalf("an empty section stayed: %#v", tpl)
	}
	SetExpert(tpl, false)
	if _, ok := tpl[extKey]; ok {
		t.Fatalf("taking out a key that is not there made a section: %#v", tpl)
	}
	odd := mustParse(t, "type: vless\nmikan: {client: x}\n")
	if err := SetFingerprint(odd, ""); err != nil || !reflect.DeepEqual(odd[extKey], map[string]any{extClient: "x"}) {
		t.Fatalf("taking out: %v %#v", err, odd)
	}
	if err := SetFingerprint(odd, "ios"); err != nil || odd.Ext().Client.Fingerprint != "ios" {
		t.Fatalf("writing: %v %#v", err, odd)
	}
}
