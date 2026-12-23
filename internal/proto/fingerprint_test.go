package proto

import (
	"slices"
	"strings"
	"testing"
)

// Node-certificate TLS dials through uTLS too; QUIC protocols have none.
func TestUsesFingerprint(t *testing.T) {
	for src, want := range map[string]bool{
		"type: trojan\nws-path: /ws\nmikan:\n  tls: node\n": true,
		"type: anytls\n":      true,
		"type: trusttunnel\n": true,
		"type: hysteria2\n":   false,
		"type: tuic\n":        false,
	} {
		if got := UsesFingerprint(mustParse(t, src)); got != want {
			t.Errorf("%q: %v, want %v", src, got, want)
		}
	}
}

func TestSetFingerprint(t *testing.T) {
	tpl := mustParse(t, "type: anytls\n")
	if err := SetFingerprint(tpl, "ios"); err != nil {
		t.Fatal(err)
	}
	if got := mustParse(t, Marshal(tpl)).Ext().Client.Fingerprint; got != "ios" {
		t.Fatalf("set: %q\n%s", got, Marshal(tpl))
	}
	for _, bad := range []string{"Chrome", "ios\nx: 1", "a,DIRECT", "chrome 120", strings.Repeat("a", 33)} {
		if code(SetFingerprint(tpl, bad)) != "config_fingerprint" {
			t.Fatalf("%q: malformed fingerprints must be refused", bad)
		}
	}
	// An own value of the right shape is the admin's call.
	if err := SetFingerprint(tpl, "randomizednoalpn"); err != nil {
		t.Fatal(err)
	}
	// Clearing drops the empty sections, other overrides stay.
	if err := SetFingerprint(tpl, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := tpl[extKey]; ok {
		t.Fatalf("empty mikan section left: %v", tpl)
	}
	tpl = mustParse(t, "type: anytls\nmikan:\n  client:\n    sni: cdn.example.com\n    fingerprint: qq\n")
	if err := SetFingerprint(tpl, ""); err != nil {
		t.Fatal(err)
	}
	if e := tpl.Ext(); e.Client.SNI != "cdn.example.com" || e.Client.Fingerprint != "" {
		t.Fatalf("clear: %+v", e)
	}
	if err := Validate(tpl, Options{}); err != nil {
		t.Fatal(err)
	}
}

// A REALITY client of Xray and sing-box dials with its own fingerprint, the default for none;
// for a server that requires X25519MLKEM768 another of the list becomes chrome, the only one
// whose hello offers it there, and an own one stays.
func TestRealityFingerprint(t *testing.T) {
	for _, c := range []struct {
		fp       string
		mlkem    bool
		want     string
		replaced bool
	}{
		{"", false, DefaultFingerprint, false},
		{"firefox", false, "firefox", false},
		{"chrome", true, "chrome", false},
		{"", true, "chrome", false},
		{"firefox", true, "chrome", true},
		{"randomized", true, "chrome", true},
		{"chrome120", true, "chrome120", false},
	} {
		if got, replaced := RealityFingerprint(c.fp, c.mlkem); got != c.want || replaced != c.replaced {
			t.Errorf("%q, mlkem %v: %q %v, want %q %v", c.fp, c.mlkem, got, replaced, c.want, c.replaced)
		}
	}
}

// The browsers of today, and a random one of them, are recommended; the rest of the list is
// outdated. An own fingerprint and none at all are neither: the admin's call, and the panel's.
func TestOutdatedFingerprint(t *testing.T) {
	for _, fp := range Fingerprints {
		if got, want := OutdatedFingerprint(fp), !slices.Contains(RecommendedFingerprints, fp); got != want {
			t.Errorf("%s: outdated %v, want %v", fp, got, want)
		}
	}
	for _, fp := range []string{"ios", "android", "edge", "360", "qq", "randomized"} {
		if !OutdatedFingerprint(fp) {
			t.Errorf("%s is not outdated", fp)
		}
	}
	for _, fp := range []string{"", "chrome", "firefox", "safari", "random", "chrome120", "firefox160"} {
		if OutdatedFingerprint(fp) {
			t.Errorf("%q is outdated", fp)
		}
	}
	for _, fp := range RecommendedFingerprints {
		if !KnownFingerprint(fp) {
			t.Errorf("recommended %s is not one of Fingerprints", fp)
		}
	}
}
