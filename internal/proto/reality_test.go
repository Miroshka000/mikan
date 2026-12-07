package proto

import (
	"reflect"
	"testing"
)

// A reality-config read and written back is the same: the keys mikan reads and every other
// one, the empty short ID the core takes included.
func TestRealityConfigRoundTrip(t *testing.T) {
	priv, _ := realityKey(t)
	src := "type: vless\nreality-config:\n  dest: www.example.com:443\n  private-key: " + priv + "\n" +
		"  server-names: [www.example.com, cdn.example.com]\n  short-id: ['', a1b2]\n" +
		"  require-x25519mlkem768: true\n  max-time-difference: 60000\n  limit-fallback-upload: {after-bytes: 1024}\n"
	tpl := mustParse(t, src)
	r, ok := RealityOf(tpl)
	if !ok {
		t.Fatal("no reality-config read")
	}
	want := RealityConfig{Dest: "www.example.com:443", PrivateKey: priv, ServerNames: []string{"www.example.com", "cdn.example.com"},
		ShortIDs: []string{"", "a1b2"}, RequireMLKEM: true,
		Extra: map[string]any{"max-time-difference": 60000, "limit-fallback-upload": map[string]any{"after-bytes": 1024}}}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("read:\n%#v\nwant\n%#v", r, want)
	}
	if got := r.Section(); !reflect.DeepEqual(got, tpl.section("reality-config")) {
		t.Fatalf("written back:\n%#v\nread from\n%#v", got, tpl.section("reality-config"))
	}
	if r.ClientShortID() != "a1b2" || !reflect.DeepEqual(r.Names(), want.ServerNames) {
		t.Fatalf("what the clients send: %q %v", r.ClientShortID(), r.Names())
	}
	// The section read is a copy: a change to it does not reach the template.
	r.Extra["limit-fallback-upload"].(map[string]any)["after-bytes"] = 1
	if !reflect.DeepEqual(mustParse(t, src), tpl) {
		t.Fatal("the template changed with the section read from it")
	}
}

// The lists are read as the core takes them: one string alone is a list of one. A value of
// another form, a number among them, is kept as it is, its field left empty for the checks to
// refuse.
func TestRealityConfigForms(t *testing.T) {
	read := func(sec map[string]any) RealityConfig {
		r, ok := RealityOf(Template{"type": "vless", "reality-config": sec})
		if !ok {
			t.Fatal("no reality-config read")
		}
		return r
	}
	r := read(map[string]any{"server-names": "www.example.com", "short-id": "a1b2"})
	if !reflect.DeepEqual(r.ServerNames, []string{"www.example.com"}) || !reflect.DeepEqual(r.ShortIDs, []string{"a1b2"}) {
		t.Fatalf("lists: %v %v", r.ServerNames, r.ShortIDs)
	}
	if got := r.Section()["server-names"]; !reflect.DeepEqual(got, []any{"www.example.com"}) {
		t.Fatalf("one name goes back as a list: %#v", got)
	}
	for _, odd := range []map[string]any{
		{"dest": 443, "short-id": []any{"a1b2", map[string]any{}}, "require-x25519mlkem768": "yes"},
		{"server-names": 1234, "short-id": []any{"a1b2", 1234}},
		{"server-names": []any{1234.0}, "short-id": 1234},
	} {
		r = read(odd)
		if r.Dest != "" || r.ServerNames != nil || r.ShortIDs != nil || r.RequireMLKEM || !reflect.DeepEqual(r.Extra, odd) || !reflect.DeepEqual(r.Section(), odd) {
			t.Errorf("values of another form %v: %#v", odd, r)
		}
	}
	if _, ok := RealityOf(Template{"type": "vless", "reality-config": "on"}); ok {
		t.Fatal("a reality-config that is no mapping was read")
	}
}

// A short ID or a server name written as a YAML number is refused, as before 0.5.2.1: the core
// would take digits YAML may have changed (0012 reads as 10), and earlier nodes refuse it.
func TestRealityNumbersAreRefused(t *testing.T) {
	priv, _ := realityKey(t)
	for lists, want := range map[string]string{
		"server-names: [www.example.com]\n  short-id: [1234]":       "reality_sid",
		"server-names: [www.example.com]\n  short-id: [0012]":       "reality_sid",
		"server-names: [www.example.com]\n  short-id: 1234":         "reality_sid",
		"server-names: [www.example.com]\n  short-id: [a1b2, 1234]": "reality_sid",
		"server-names: [1234]\n  short-id: [a1b2]":                  "reality_sni",
		"server-names: 1234\n  short-id: [a1b2]":                    "reality_sni",
		"server-names: [www.example.com]\n  short-id: ['0012']":     "",
	} {
		tpl := mustParse(t, "type: vless\nreality-config:\n  dest: www.example.com:443\n  private-key: "+priv+"\n  "+lists+"\n")
		if got := code(Validate(tpl, Options{})); got != want {
			t.Errorf("%q: %q, want %q", lists, got, want)
		}
	}
}

// Every reader of a REALITY template reads it as the checks do: the names of a template that
// names one without a list are its target's names too.
func TestRealityReadersAgree(t *testing.T) {
	priv, _ := realityKey(t)
	tpl := mustParse(t, "type: vless\nreality-config:\n  dest: www.example.com:443\n  private-key: "+priv+"\n  server-names: www.example.com\n  short-id: [a1b2]\n")
	if err := Validate(tpl, Options{}); err != nil {
		t.Fatalf("the core's form refused: %v", err)
	}
	if dest, names := RealityDest(tpl); dest != "www.example.com:443" || !reflect.DeepEqual(names, []string{"www.example.com"}) {
		t.Fatalf("target: %q %v", dest, names)
	}
	if names := SNINames(tpl, "node.example.com"); !reflect.DeepEqual(names, []string{"www.example.com"}) {
		t.Fatalf("router names: %v", names)
	}
}

// The inbound form changes the fields it sends and keeps the rest of the section: the keys it
// has no field for and the empty short ID the core takes.
func TestRealityFormKeepsTheRest(t *testing.T) {
	priv, _ := realityKey(t)
	tpl := mustParse(t, "type: vless\nreality-config:\n  dest: www.example.com:443\n  private-key: "+priv+"\n"+
		"  server-names: [www.example.com]\n  short-id: ['', a1b2]\n  limit-fallback-upload: {after-bytes: 1024}\n")
	if err := ApplySchemaFields(tpl, map[string]any{"transport": "tcp", "security": "reality",
		"reality-config": map[string]any{"dest": "www.example.org:443", "server-names": []any{"www.example.org"}}}, false); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"dest": "www.example.org:443", "private-key": priv, "server-names": []any{"www.example.org"},
		"short-id": []any{"", "a1b2"}, "limit-fallback-upload": map[string]any{"after-bytes": 1024}}
	if got := tpl.section("reality-config"); !reflect.DeepEqual(got, want) {
		t.Fatalf("section:\n%#v\nwant\n%#v", got, want)
	}
}
