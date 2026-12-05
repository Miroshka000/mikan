package proto

import "testing"

// A REALITY dest on the internet, by name or address, is marked for the core to dial at a
// public address alone. A dest that is local on purpose is not: the panel's own HTTPS
// (self-steal) on the node's loopback in any spelling, an address of the node's network, a
// name under .localhost, a bare name. The core refuses a listener that has the flag with such
// a dest (getmikan/Citrus#206).
func TestPublicDestSparesLocalDests(t *testing.T) {
	priv, _ := realityKey(t)
	render := func(dest string, o Options) map[string]any {
		t.Helper()
		src := "type: vless\nreality-config:\n  dest: \"" + dest + "\"\n  private-key: " + priv + "\n  short-id: [a1b2]\n  server-names: [vpn.example.com]\n"
		l, err := Listener(mustParse(t, src), "n", "", "443", slots, Cert{}, o)
		if err != nil {
			t.Fatalf("%s: %v", dest, err)
		}
		return l["reality-config"].(map[string]any)
	}
	for _, dest := range []string{"www.example.com:443", "1.1.1.1:443", "[2606:4700::1111]:443"} {
		if render(dest, Options{})["public-dest"] != true {
			t.Errorf("%s: a public dest is not marked", dest)
		}
	}
	for _, dest := range []string{"127.0.0.1:2053", "localhost:2053"} {
		if _, marked := render(dest, Options{SelfStealPort: 2053})["public-dest"]; marked {
			t.Errorf("%s: the self-steal dest is marked public", dest)
		}
	}
	// Spellings and dests the panel does not save, as a template rendered as it is may carry them.
	for _, dest := range []string{"LOCALHOST:2053", "[::1]:2053", "[::ffff:127.0.0.1]:2053", "127.0.0.2:2053",
		"10.0.0.5:443", "web.localhost:443", "nginx:443"} {
		if _, marked := render(dest, Options{AnyDest: true})["public-dest"]; marked {
			t.Errorf("%s: a local dest is marked public", dest)
		}
	}
}
