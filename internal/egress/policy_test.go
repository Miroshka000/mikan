package egress

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFile puts raw where Load reads it.
func writeFile(t *testing.T, raw string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// What the panel writes the proxy reads: the same answers, but for the installations without an
// address on the bridge, which are net/fetch's alone.
func TestPolicyFile(t *testing.T) {
	p := mustPolicy(t, testDoc)
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := p.Write(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path, testSubnet)
	if err != nil {
		t.Fatal(err)
	}
	if got.Seq() != testDoc.Seq {
		t.Errorf("seq %d", got.Seq())
	}
	if _, code := got.Allow("crm", "b.example.com", 443); code != CodeOK {
		t.Errorf("crm to b.example.com: %s", code)
	}
	if _, code := got.Allow("crm", "sub.example.net", 443); code != CodePanel {
		t.Errorf("crm to the panel: %s", code)
	}
	if _, code := got.Allow("bot", "api.acme.dev", 443); code != CodeHost {
		t.Errorf("an external installation is in the file: %s", code)
	}
	in, ok := got.Source(netip.MustParseAddr("::ffff:172.30.0.7"))
	if !ok || in.IID != "crm" || in.Budget.Limit != 1<<28 {
		t.Errorf("source: %+v %v", in, ok)
	}
	for _, addr := range []string{"172.30.0.9", "172.30.0.1", "127.0.0.1", "::1"} {
		if in, ok := got.Source(netip.MustParseAddr(addr)); ok {
			t.Errorf("%s is %s", addr, in.IID)
		}
	}
	if in, ok := p.Source(netip.Addr{}); ok {
		t.Errorf("no address is %s", in.IID)
	}
	if in, ok := (*Policy)(nil).Source(netip.MustParseAddr("172.30.0.7")); ok {
		t.Errorf("no policy, and the source is %s", in.IID)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("left beside the file: %v %v", entries, err)
	}
}

// PanelNames are what Local resolves: the panel's names, not the nodes'.
func TestPolicyPanelNames(t *testing.T) {
	want := []string{"panel.example.net", "sub.example.net", "old.example.net"}
	if got := mustPolicy(t, testDoc).PanelNames(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := (*Policy)(nil).PanelNames(); len(got) != 0 {
		t.Errorf("no policy: %v", got)
	}
}

// A file that is not wholly right lets no one out: nothing of it is taken.
func TestLoadRefuses(t *testing.T) {
	const install = `{"iid":"crm","addr":"172.30.0.7","rules":[{"host":"api.acme.dev","ports":[443]}],"budget":{"day":0,"limit":1,"fetched":0,"metered":0}}`
	doc := func(installs string) string {
		return `{"format":1,"seq":1,"closed":{"panel":["panel.example.net"]},"installs":[` + installs + `]}`
	}
	if _, err := Load(writeFile(t, doc(install)), testSubnet); err != nil {
		t.Fatalf("the document the cases are made of: %v", err)
	}
	for name, raw := range map[string]string{
		"empty":                     ``,
		"no object":                 `[]`,
		"cut short":                 doc(install)[:80],
		"text after":                doc(install) + "x",
		"another format":            strings.Replace(doc(install), `"format":1`, `"format":2`, 1),
		"no format":                 strings.Replace(doc(install), `"format":1,`, ``, 1),
		"no seq":                    strings.Replace(doc(install), `"seq":1`, `"seq":0`, 1),
		"unknown field":             strings.Replace(doc(install), `"seq":1`, `"seq":1,"sew":1`, 1),
		"unknown field of an entry": doc(strings.Replace(install, `"iid"`, `"extra":1,"iid"`, 1)),
		"a key in another case":     strings.Replace(doc(install), `"seq"`, `"Seq"`, 1),
		"a repeated key":            strings.Replace(doc(install), `"seq":1`, `"seq":1,"seq":1`, 1),
		"null for a list":           doc(strings.Replace(install, `[443]`, `null`, 1)),
		"no iid":                    doc(strings.Replace(install, `"iid":"crm"`, `"iid":""`, 1)),
		"a bad iid":                 doc(strings.Replace(install, `crm`, `../crm`, 1)),
		"a repeated iid":            doc(install + "," + strings.Replace(install, "172.30.0.7", "172.30.0.8", 1)),
		"a repeated address":        doc(install + "," + strings.Replace(install, "crm", "crm2", 1)),
		"no address":                doc(strings.Replace(install, "172.30.0.7", "", 1)),
		"an address off the subnet": doc(strings.Replace(install, "172.30.0.7", "172.30.1.7", 1)),
		"a loopback address":        doc(strings.Replace(install, "172.30.0.7", "127.0.0.1", 1)),
		"a mapped address":          doc(strings.Replace(install, "172.30.0.7", "::ffff:172.30.0.7", 1)),
		"an address with a port":    doc(strings.Replace(install, "172.30.0.7", "172.30.0.7:1", 1)),
		"an address for a host":     doc(strings.Replace(install, "api.acme.dev", "1.1.1.1", 1)),
		"a mask of all":             doc(strings.Replace(install, "api.acme.dev", "*", 1)),
		"a mask of a zone":          doc(strings.Replace(install, "api.acme.dev", "*.dev", 1)),
		"a mask inside":             doc(strings.Replace(install, "api.acme.dev", "a.*.acme.dev", 1)),
		"two masks":                 doc(strings.Replace(install, "api.acme.dev", "*.*.acme.dev", 1)),
		"port 0":                    doc(strings.Replace(install, "443", "0", 1)),
		"port 65536":                doc(strings.Replace(install, "443", "65536", 1)),
		"a negative budget":         doc(strings.Replace(install, `"limit":1`, `"limit":-1`, 1)),
		"a budget of no day":        doc(strings.Replace(install, `"day":0`, `"day":3600`, 1)),
		"a budget over all":         doc(strings.Replace(install, `"fetched":0`, `"fetched":9223372036854775807`, 1)),
		"a closed name of no form":  strings.Replace(doc(install), "panel.example.net", "panel", 1),
		"a closed address of none":  strings.Replace(doc(install), `"panel":["panel.example.net"]`, `"addrs":["panel.example.net"]`, 1),
		"over the limit":            doc(install) + strings.Repeat(" ", PolicyMaxBytes),
	} {
		if p, err := Load(writeFile(t, raw), testSubnet); err == nil || p != nil {
			t.Errorf("%s: %v %v, want a refusal", name, p, err)
		}
	}
	if _, err := Load(filepath.Join(t.TempDir(), "none.json"), testSubnet); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("no file: %v", err)
	}
	if _, err := Load(writeFile(t, doc(install)), netip.Prefix{}); err == nil {
		t.Error("a server without the bridge has an installation on it")
	}
}

// A policy the proxy would refuse for its size is not written over the one in force.
func TestWriteKeepsTheLimit(t *testing.T) {
	doc := Doc{Format: PolicyFormat, Seq: 1}
	name := strings.Repeat(strings.Repeat("a", 63)+".", 3)
	for i := range 253 {
		in := Installation{IID: fmt.Sprintf("a%d", i), Addr: fmt.Sprintf("172.30.0.%d", i+1)}
		for j := range 80 {
			in.Rules = append(in.Rules, Rule{Host: fmt.Sprintf("%sh%d.example", name, j), Ports: []int{443}})
		}
		doc.Installs = append(doc.Installs, in)
	}
	path := writeFile(t, "before")
	if err := mustPolicy(t, doc).Write(path); err == nil {
		t.Error("written")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "before" {
		t.Errorf("the file changed: %.20q %v", raw, err)
	}
}

// The document is the form the two programs agree on: a change of a key is a change of the
// format.
func TestPolicyDocument(t *testing.T) {
	raw, err := json.Marshal(Doc{Format: PolicyFormat, Seq: 5, Closed: Closed{Panel: []string{"p.example.net"}, Nodes: []string{"n.example.net"}, Addrs: []string{"203.0.114.7"}},
		Installs: []Installation{{IID: "crm", Addr: "172.30.0.7", Rules: []Rule{{Host: "*.acme.dev", Ports: []int{443}}}, Budget: Budget{Day: 86400, Limit: 4, Fetched: 1, Metered: 2}}}})
	const want = `{"format":1,"seq":5,"closed":{"panel":["p.example.net"],"nodes":["n.example.net"],"addrs":["203.0.114.7"]},` +
		`"installs":[{"iid":"crm","addr":"172.30.0.7","rules":[{"host":"*.acme.dev","ports":[443]}],"budget":{"day":86400,"limit":4,"fetched":1,"metered":2}}]}`
	if err != nil || string(raw) != want {
		t.Errorf("%s %v\nwant %s", raw, err, want)
	}
	if _, err := Load(writeFile(t, want), testSubnet); err != nil {
		t.Error(err)
	}
}
