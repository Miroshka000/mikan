package manifest

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// FuzzParse holds Parse to what its callers build on, for any bytes: it neither panics nor
// fails but by an *Error of a known code, whose pointer names a place of the file; and a
// manifest it takes is strict JSON, reads the same when it is written again, and keeps every
// rule the types cannot hold.
func FuzzParse(f *testing.F) {
	for _, pattern := range []string{filepath.Join(fixtures, "valid", "*.json"), "../examples/*/mikan.addon.json"} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			f.Fatalf("no seeds at %s (%v)", pattern, err)
		}
		for _, name := range files {
			b, err := os.ReadFile(name)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(b)
		}
	}
	for _, c := range readStrictCases(f) {
		f.Add(c.bytes(f))
	}
	f.Fuzz(func(t *testing.T, doc []byte) {
		m, err := Parse(doc)
		if err != nil {
			checkFuzzedRefusal(t, doc, err)
			return
		}
		checkFuzzedManifest(t, doc, m)
	})
}

// checkFuzzedRefusal wants an *Error at a place of doc: the field it names, or a missing field
// of an object that is there.
func checkFuzzedRefusal(t *testing.T, doc []byte, err error) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("%q: %v is no *Error: a type drifted from the schema", doc, err)
	}
	if !slices.Contains([]string{CodeInvalid, CodePanelOutdated, CodeSignature}, e.Code) || e.Reason == "" ||
		(e.Feature != "") != (e.Code == CodePanelOutdated) {
		t.Fatalf("%q: %+v", doc, e)
	}
	var tree any
	if addontrust.DecodeStrict(doc, MaxBytes, &tree) != nil || e.Pointer == "" || strings.HasSuffix(e.Pointer, textCut) {
		return // the place is one of a broken file, or cut
	}
	parent := e.Pointer[:strings.LastIndex(e.Pointer, "/")]
	for _, token := range strings.Split(parent, "/")[1:] {
		key := strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
		switch node := tree.(type) {
		case map[string]any:
			tree = node[key]
		case []any:
			i, err := strconv.Atoi(key)
			if err != nil || i >= len(node) {
				t.Fatalf("%q: no place %s", doc, e.Pointer)
			}
			tree = node[i]
		}
	}
	switch tree.(type) {
	case map[string]any, []any:
	default:
		t.Fatalf("%q: %s lies in no object or array (%s)", doc, e.Pointer, e.Reason)
	}
}

func checkFuzzedManifest(t *testing.T, doc []byte, m *Manifest) {
	t.Helper()
	var tree any
	if err := addontrust.DecodeStrict(doc, MaxBytes, &tree); err != nil {
		t.Fatalf("%q: taken, and not strict JSON: %v", doc, err)
	}
	if _, err := m.Engines(); err != nil {
		t.Fatalf("%q: %v", doc, err)
	}
	if ns, _, _ := strings.Cut(m.Ref, "/"); m.Publisher == nil && ns != "local" || m.Publisher != nil && m.Publisher.NS != ns {
		t.Fatalf("%q: ref %s, publisher %+v", doc, m.Ref, m.Publisher)
	}
	for _, rule := range m.Egress {
		host := strings.TrimPrefix(rule.Host, "*.")
		if got, err := NormalizeHost(host); err != nil || got != host || len(rule.Ports) == 0 {
			t.Fatalf("%q: egress %+v (%q, %v)", doc, rule, got, err)
		}
	}
	for at, f := range m.Settings.All() {
		if _, err := regexp.Compile(f.Pattern); err != nil || f.Egress && len(f.EgressPorts) == 0 {
			t.Fatalf("%q: %s %+v (%v)", doc, at, f, err)
		}
	}
	checkRoundTrip(t, m)
}

// FuzzHost holds NormalizeHost to one form of a host for every text that names it: lower-case
// ASCII of the schema's pattern, itself when it is read again, the same for the text in
// capitals or with the dot of a full name, and never an address.
func FuzzHost(f *testing.F) {
	for _, s := range []string{
		"api.acme.dev", "API.Acme.dev.", "xn--e1afmkfd.xn--p1ai", "127.0.0.1", "127.1", "0x7f.1", "1.2.3.a", "::ffff:127.0.0.1", "[::1]",
		"localhost", "x.localhost", "*.acme.dev", "a..b", "a.b..", "-a.b", "a-.b", "\u212a.dev", "пример.рф", "a.b\x00", "a.b:443",
		dnsNameSeed, dnsNameSeed + ".", "a" + dnsNameSeed,
	} {
		f.Add(s)
	}
	form := regexp.MustCompile(`\A([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?\z`)
	f.Fuzz(func(t *testing.T, s string) {
		host, err := NormalizeHost(s)
		if err != nil {
			if host != "" {
				t.Fatalf("%q: %q with an error", s, host)
			}
			return
		}
		if !form.MatchString(host) || len(host) > 253 {
			t.Fatalf("%q: %q is no DNS name", s, host)
		}
		if _, err := netip.ParseAddr(host); err == nil {
			t.Fatalf("%q: %q is an address", s, host)
		}
		if strings.TrimSuffix(strings.ToLower(s), ".") != host {
			t.Fatalf("%q: %q is another name", s, host)
		}
		for _, same := range []string{host, host + ".", strings.ToUpper(host)} {
			if got, err := NormalizeHost(same); err != nil || got != host {
				t.Fatalf("%q: %q (%v), want %q", same, got, err, host)
			}
		}
	})
}

// dnsNameSeed is a name of 253 characters, the longest there is.
var dnsNameSeed = strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 57) + ".com"
