package memo

import "testing"

// A pattern is compiled once while it stays in use, and one that does not compile fails the
// same way each time.
func TestRegexpIsCompiledOnce(t *testing.T) {
	a, err := Regexp(`^🇳🇱 .*XHTTP$`)
	if err != nil || !a.MatchString("🇳🇱 VLESS XHTTP") {
		t.Fatalf("%v %v", a, err)
	}
	if b, err := Regexp(`^🇳🇱 .*XHTTP$`); err != nil || b != a {
		t.Fatalf("compiled again: %p %p %v", a, b, err)
	}
	for range 2 {
		if re, err := Regexp(`(?=lookahead)`); err == nil || re != nil {
			t.Fatalf("a pattern Go cannot read: %v %v", re, err)
		}
	}
}
