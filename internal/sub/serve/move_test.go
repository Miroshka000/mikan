package serve

import (
	"net/http"
	"testing"

	"mikan/internal/sub/apps"
)

func TestMoveAddress(t *testing.T) {
	for _, c := range []struct {
		in   string
		host string
		port int
		ok   bool
	}{
		{"sub.example.net", "sub.example.net", 0, true},
		{"Sub.Example.NET", "sub.example.net", 0, true},
		{"sub.example.net:8443", "sub.example.net", 8443, true},
		{"203.0.113.10", "203.0.113.10", 0, true},
		{"203.0.113.10:2053", "203.0.113.10", 2053, true},
		{"fd00::10", "", 0, false}, // a unique local address, never public
		{"2606:4700::6810:84e5", "2606:4700::6810:84e5", 0, true},
		{"[2606:4700::6810:84e5]", "2606:4700::6810:84e5", 0, true},
		{"[2606:4700::6810:84e5]:8443", "2606:4700::6810:84e5", 8443, true},
		{"", "", 0, false},
		{"https://sub.example.net", "", 0, false},
		{"sub.example.net/path", "", 0, false},
		{"user@sub.example.net", "", 0, false},
		{"sub.example.net:0", "", 0, false},
		{"sub.example.net:65536", "", 0, false},
		{"sub.example.net:+443", "", 0, false},
		{"sub.example.net:0443", "", 0, false},
		{"sub.example.net:", "", 0, false},
		{"localhost", "", 0, false},
		{"panel.lan", "", 0, false},
		{"sub.test:8443", "", 0, false},
		{"10.0.0.5", "", 0, false},
		{"100.64.0.1", "", 0, false},
		{"sub example.net", "", 0, false},
		{"sub.example.net?x=1", "", 0, false},
	} {
		host, port, ok := MoveAddress(c.in)
		if host != c.host || port != c.port || ok != c.ok {
			t.Errorf("MoveAddress(%q) = %q, %d, %v; want %q, %d, %v", c.in, host, port, ok, c.host, c.port, c.ok)
		}
	}
}

// The links at the new address keep the secret path and, unless the admin names one, the port
// of the links handed out now.
func TestMoveBase(t *testing.T) {
	for _, c := range []struct{ base, host, want string }{
		{"https://sub.example.com/s3cr3t", "new.example.net", "https://new.example.net/s3cr3t"},
		{"https://sub.example.com:8443/s3cr3t", "new.example.net", "https://new.example.net:8443/s3cr3t"},
		{"https://sub.example.com:8443/s3cr3t", "new.example.net:443", "https://new.example.net/s3cr3t"},
		{"https://sub.example.com/s3cr3t/", "new.example.net:2053", "https://new.example.net:2053/s3cr3t"},
		{"https://203.0.113.10:8443/s3cr3t", "[2606:4700::6810:84e5]", "https://[2606:4700::6810:84e5]:8443/s3cr3t"},
		{"https://sub.example.com/s3cr3t", "2606:4700::6810:84e5", "https://[2606:4700::6810:84e5]/s3cr3t"},
		{"https://sub.example.com/s3cr3t", "", ""},
		{"https://sub.example.com/s3cr3t", "localhost", ""},
		{"", "new.example.net", ""},
	} {
		if got := MoveBase(c.base, c.host); got != c.want {
			t.Errorf("MoveBase(%q, %q) = %q, want %q", c.base, c.host, got, c.want)
		}
	}
}

// Every answer names the user's link at the new and the spare address, a stub's too; a
// response rule's own header goes over the panel's, as with every header of the panel.
func TestFetchNamesTheMovedLinks(t *testing.T) {
	sub := newSub(t, apps.Policy{NoBuiltin: true})
	if w := fetch(t, sub, "ClashFest/1.5.1"); w.Header().Get(MoveHeader) != "" || w.Header().Get(FallbackHeader) != "" {
		t.Fatalf("headers without a move: %v", w.Header())
	}
	sub.cfg.MoveBase, sub.cfg.FallbackBase = "https://new.example.net/s", "https://spare.example.org:8443/s"
	want := map[string]string{
		MoveHeader:     "https://new.example.net/s/" + testToken,
		FallbackHeader: "https://spare.example.org:8443/s/" + testToken,
	}
	for _, ua := range []string{"ClashFest/1.5.1", "mihomo/1.19.35 Mikan/0.3.0", "Happ/3.4.1"} {
		w := fetch(t, sub, ua)
		for k, v := range want {
			if got := w.Header().Get(k); got != v {
				t.Errorf("%s, %s: %q, want %q", ua, k, got, v)
			}
		}
	}
	sub.keysErr = ErrDeviceLimit
	w := fetch(t, sub, "ClashFest/1.5.1", "X-Hwid", "abc")
	if w.Header().Get("X-Hwid-Max-Devices-Reached") != "true" || w.Header().Get(MoveHeader) != want[MoveHeader] {
		t.Errorf("stub: %v", w.Header())
	}
	sub.keysErr = nil
	sub.cfg.Headers = []apps.Header{{Name: MoveHeader, Value: "https://other.example.net/x"}}
	if got := fetch(t, sub, "ClashFest/1.5.1").Header().Get(MoveHeader); got != "https://other.example.net/x" {
		t.Errorf("the admin's own header: %q", got)
	}
}

func TestMoveHeadersNeedAToken(t *testing.T) {
	hd := http.Header{}
	moveHeaders(hd, User{}, Config{MoveBase: "https://new.example.net/s", FallbackBase: "https://spare.example.org/s"})
	if len(hd) != 0 {
		t.Fatalf("headers without a token: %v", hd)
	}
}
