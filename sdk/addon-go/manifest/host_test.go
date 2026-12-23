package manifest

import (
	"strings"
	"testing"
)

// dnsName is a valid name of n characters, n from 200 to 253: labels of 63 and a short one.
func dnsName(t *testing.T, n int) string {
	t.Helper()
	const head, tail = 3 * 64, len(".com")
	last := n - head - tail
	if last < 1 || last > 63 {
		t.Fatalf("no name of %d characters", n)
	}
	return strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", last) + ".com"
}

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"api.acme.dev":                  "api.acme.dev",
		"API.Acme.DEV":                  "api.acme.dev",
		"api.acme.dev.":                 "api.acme.dev",
		"xn--e1afmkfd.xn--p1ai":         "xn--e1afmkfd.xn--p1ai",
		"127.0.0.1.nip.io":              "127.0.0.1.nip.io",
		"1.2.3.a":                       "1.2.3.a",
		"a--b.example":                  "a--b.example",
		dnsName(t, 253):                 dnsName(t, 253),
		dnsName(t, 253) + ".":           dnsName(t, 253),
		strings.Repeat("a.", 126) + "b": strings.Repeat("a.", 126) + "b",
	} {
		if got, err := NormalizeHost(in); err != nil || got != want {
			t.Errorf("%q: %q (%v), want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", ".", "..", "localhost", "acme", "acme.", "api..acme.dev", ".acme.dev", "api.acme.dev..",
		"-api.acme.dev", "api-.acme.dev", "api.acme.-dev", "api.acme.dev-",
		"*.acme.dev", "api_1.acme.dev", "api.acme.dev:443", "https://api.acme.dev", "api.acme.dev/x",
		"user@api.acme.dev", " api.acme.dev", "api.acme.dev ", "api.acme.dev\n", "api.\tacme.dev", "api.acme.dev\x00",
		"api%2eacme.dev", "api\\acme.dev",
		// Addresses in every form a resolver takes for one.
		"127.0.0.1", "127.0.0.1.", "127.1", "2130706433", "0x7f.1", "0x7f000001", "0177.0.0.1", "1.2.3.0x4",
		"::1", "[::1]", "::ffff:127.0.0.1", "fe80::1%eth0", "[2001:db8::1]:443",
		// Letters outside ASCII, those that fold into it included: K is the Kelvin sign.
		"пример.рф", "\u212aelvin.example", "exa\u017fmple.com", "example\u3002com", "ＡＣＭＥ.dev", "acme.dev\u200b",
		dnsName(t, 253) + "a", "a." + dnsName(t, 252),
		strings.Repeat("a", 64) + ".dev",
	} {
		if got, err := NormalizeHost(in); err == nil {
			t.Errorf("%q: %q, want an error", in, got)
		}
	}
}
