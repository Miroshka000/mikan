package proto

import (
	"errors"
	"strings"
	"testing"
)

// A reader that may not see the secrets gets them as Hidden; the template that comes back
// with Hidden in place gets the saved values again, and one the reader changed keeps the
// change.
func TestRedactAndRestore(t *testing.T) {
	const saved = "type: vless\nreality-config:\n    dest: www.microsoft.com:443\n    private-key: SECRET-KEY\n    short-id: [ab]\n" +
		"decryption: mlkem768x25519plus.native.600s.SERVER-KEY\n"
	red := Redact(saved)
	for _, leak := range []string{"SECRET-KEY", "SERVER-KEY"} {
		if strings.Contains(red, leak) {
			t.Fatalf("redacted template holds %s:\n%s", leak, red)
		}
	}
	if !strings.Contains(red, Hidden) || !strings.Contains(red, "www.microsoft.com:443") || !strings.Contains(red, "ab") {
		t.Fatalf("redacted template lost what it may show:\n%s", red)
	}
	// Back unchanged but for the port of dest: the keys come back, the change stays.
	back := Restore(strings.Replace(red, "www.microsoft.com:443", "www.apple.com:443", 1), saved)
	got, err := Parse(back)
	if err != nil {
		t.Fatal(err)
	}
	r := got["reality-config"].(map[string]any)
	if r["private-key"] != "SECRET-KEY" || r["dest"] != "www.apple.com:443" || got.str("decryption") != "mlkem768x25519plus.native.600s.SERVER-KEY" {
		t.Fatalf("restored: %s", back)
	}
	// A secret the reader typed anew is theirs.
	back = Restore(strings.Replace(red, Hidden, "NEW-KEY", 1), saved)
	if !strings.Contains(back, "NEW-KEY") {
		t.Fatalf("a new key was replaced: %s", back)
	}
	// The shared protocols' one key and Hysteria2's obfuscation password are secrets too.
	for _, c := range []struct{ src, secret string }{
		{"type: shadowsocks\ncipher: aes-128-gcm\npassword: PASS\n", "PASS"},
		{"type: snell\npsk: PSK\nversion: 4\n", "PSK"},
		{"type: sudoku\nkey: SUDOKU\n", "SUDOKU"},
		{"type: hysteria2\nobfs: salamander\nobfs-password: OBFS\n", "OBFS"},
	} {
		red := Redact(c.src)
		if strings.Contains(red, c.secret) || !strings.Contains(red, Hidden) {
			t.Errorf("%q redacted: %s", c.src, red)
		}
		if back := Restore(red, c.src); !strings.Contains(back, c.secret) {
			t.Errorf("%q restored: %s", c.src, back)
		}
	}
	// Nothing to hide: the template as it is, its own formatting kept.
	const plain = "type: tuic\n# the admin's note\ncongestion-controller: bbr\n"
	if Redact(plain) != plain || Restore(plain, saved) != plain {
		t.Fatalf("a template without secrets changed: %q %q", Redact(plain), Restore(plain, saved))
	}
	// What does not parse is shown as nothing, never as it is.
	if Redact("type: [") != "" {
		t.Fatalf("an unparsed template was shown")
	}
}

// An expert's own client configs may write any key out: a reader that may not see secrets
// gets all of them hidden, they come back on save, and a Hidden with nothing saved to take
// back is refused, not saved as no configs at all.
func TestRedactClientFormats(t *testing.T) {
	const saved = "type: anytls\nalpn: [h2]\nmikan:\n  expert: true\n  client_formats:\n    clash:\n      password: CLASH-PASS\n    uri: anytls://URI-PASS@{server}:{port}\n"
	red := Redact(saved)
	for _, leak := range []string{"CLASH-PASS", "URI-PASS"} {
		if strings.Contains(red, leak) {
			t.Fatalf("redacted template holds %s:\n%s", leak, red)
		}
	}
	got, err := Parse(Restore(red, saved))
	if err != nil {
		t.Fatal(err)
	}
	if cf := got.Ext().ClientFormats; cf == nil || cf.Clash["password"] != "CLASH-PASS" || cf.URI != "anytls://URI-PASS@{server}:{port}" {
		t.Fatalf("restored client formats: %+v", cf)
	}
	lost, err := Parse(Restore(red, "type: anytls\n"))
	if err != nil {
		t.Fatal(err)
	}
	var pe *Error
	if err := Validate(lost, Options{}); !errors.As(err, &pe) || pe.Code != "config_client_formats" {
		t.Fatalf("an unrestored Hidden in place of the client formats: %v", err)
	}
}

// A template's schema fields (a node profile's item) hide the same secrets under the same
// keys and keep the rest.
func TestRedactFields(t *testing.T) {
	fields := map[string]any{"transport": "tcp", "password": "PASS", "reality-config": map[string]any{"dest": "www.microsoft.com:443", "private-key": "KEY"}}
	RedactFields(fields)
	rc := fields["reality-config"].(map[string]any)
	if fields["password"] != Hidden || rc["private-key"] != Hidden || rc["dest"] != "www.microsoft.com:443" || fields["transport"] != "tcp" {
		t.Fatalf("redacted fields: %v", fields)
	}
}
