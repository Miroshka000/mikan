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

// The lists are read as the core reads them: one value alone is a list of one, a whole
// number is its digits; a value the core does not read is kept as it is, its field left
// empty for the checks to refuse.
func TestRealityConfigForms(t *testing.T) {
	read := func(sec map[string]any) RealityConfig {
		r, ok := RealityOf(Template{"type": "vless", "reality-config": sec})
		if !ok {
			t.Fatal("no reality-config read")
		}
		return r
	}
	r := read(map[string]any{"server-names": "www.example.com", "short-id": []any{"a1b2", 1234}})
	if !reflect.DeepEqual(r.ServerNames, []string{"www.example.com"}) || !reflect.DeepEqual(r.ShortIDs, []string{"a1b2", "1234"}) {
		t.Fatalf("lists: %v %v", r.ServerNames, r.ShortIDs)
	}
	if got := r.Section()["server-names"]; !reflect.DeepEqual(got, []any{"www.example.com"}) {
		t.Fatalf("one name goes back as a list: %#v", got)
	}
	odd := map[string]any{"dest": 443, "short-id": []any{"a1b2", map[string]any{}}, "require-x25519mlkem768": "yes"}
	r = read(odd)
	if r.Dest != "" || r.ShortIDs != nil || r.RequireMLKEM || !reflect.DeepEqual(r.Extra, odd) || !reflect.DeepEqual(r.Section(), odd) {
		t.Fatalf("values of another form: %#v", r)
	}
	if _, ok := RealityOf(Template{"type": "vless", "reality-config": "on"}); ok {
		t.Fatal("a reality-config that is no mapping was read")
	}
}

// Every reader of a REALITY template reads it as the checks do: the names of a template that
// names one without a list are its target's names too, and a short ID written as a number
// counts as the core counts it.
func TestRealityReadersAgree(t *testing.T) {
	priv, _ := realityKey(t)
	tpl := mustParse(t, "type: vless\nreality-config:\n  dest: www.example.com:443\n  private-key: "+priv+"\n  server-names: www.example.com\n  short-id: [1234]\n")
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
