package egress

import (
	"slices"
	"strings"
	"testing"

	"mikan/internal/netaddr"
)

// The panel's and the nodes' names of the tests, and the list of the installation crm.
var testDoc = Doc{
	Format: PolicyFormat, Seq: 7,
	Closed: Closed{
		Panel: []string{"panel.example.net", "Sub.Example.NET.", "old.example.net"},
		Nodes: []string{"n1.example.net"},
		Addrs: []string{"203.0.114.7", "2a01:4f8:1:2::7", "::ffff:203.0.114.10", "2002:cb00:720b::1"},
	},
	Installs: []Installation{
		{IID: "crm", Addr: "172.30.0.7", Budget: Budget{Limit: 1 << 28}, Rules: []Rule{
			{Host: "api.acme.dev"},
			{Host: "Mail.Acme.dev.", Ports: []int{465, 993}},
			{Host: "*.example.com", Ports: []int{443}},
			{Host: "a.example.com", Ports: []int{8443}},
			{Host: "*.telegram.org"}, {Host: "t.me"},
			{Host: "*.example.net"},
		}},
		{IID: "idle", Addr: "172.30.0.8"},
		{IID: "bot", Rules: []Rule{{Host: "api.acme.dev"}}}, // external: no address on the bridge
	},
}

func mustPolicy(t testing.TB, doc Doc) *Policy {
	t.Helper()
	p, err := NewPolicy(doc, testSubnet)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A name is let through by an exact rule or by a mask of one label, on a port of that rule.
// What is closed stays closed on the list, and only there has a code of its own.
func TestAllow(t *testing.T) {
	p := mustPolicy(t, testDoc)
	for _, c := range []struct {
		iid, host string
		port      int
		want      Verdict
		code      Code
	}{
		{"crm", "api.acme.dev", 443, Verdict{Host: "api.acme.dev"}, CodeOK},
		{"crm", "API.Acme.DEV.", 443, Verdict{Host: "api.acme.dev"}, CodeOK},
		{"crm", "api.acme.dev", 465, Verdict{Host: "api.acme.dev"}, CodePort},
		{"crm", "mail.acme.dev", 465, Verdict{Host: "mail.acme.dev"}, CodeOK},
		{"crm", "mail.acme.dev", 443, Verdict{Host: "mail.acme.dev"}, CodePort},
		{"crm", "x.api.acme.dev", 443, Verdict{Host: "x.api.acme.dev"}, CodeHost},
		{"crm", "xapi.acme.dev", 443, Verdict{Host: "xapi.acme.dev"}, CodeHost},

		// The mask is one label, neither none nor two.
		{"crm", "b.example.com", 443, Verdict{Host: "b.example.com", Mask: "*.example.com"}, CodeOK},
		{"crm", "B.EXAMPLE.com.", 443, Verdict{Host: "b.example.com", Mask: "*.example.com"}, CodeOK},
		{"crm", "example.com", 443, Verdict{Host: "example.com"}, CodeHost},
		{"crm", "a.b.example.com", 443, Verdict{Host: "a.b.example.com"}, CodeHost},
		{"crm", "bexample.com", 443, Verdict{Host: "bexample.com"}, CodeHost},
		{"crm", "b.example.com", 80, Verdict{Host: "b.example.com"}, CodePort},
		// An exact rule and a mask each open their own ports.
		{"crm", "a.example.com", 8443, Verdict{Host: "a.example.com"}, CodeOK},
		{"crm", "a.example.com", 443, Verdict{Host: "a.example.com", Mask: "*.example.com"}, CodeOK},

		// Closed names of the list; the port is judged first.
		{"crm", "api.telegram.org", 443, Verdict{Host: "api.telegram.org", Mask: "*.telegram.org"}, CodeTelegram},
		{"crm", "T.me", 443, Verdict{Host: "t.me"}, CodeTelegram},
		{"crm", "api.telegram.org", 80, Verdict{Host: "api.telegram.org"}, CodePort},
		{"crm", "panel.example.net", 443, Verdict{Host: "panel.example.net", Mask: "*.example.net"}, CodePanel},
		{"crm", "sub.example.net", 443, Verdict{Host: "sub.example.net", Mask: "*.example.net"}, CodePanel},
		{"crm", "old.example.net", 443, Verdict{Host: "old.example.net", Mask: "*.example.net"}, CodePanel},
		{"crm", "N1.example.net", 443, Verdict{Host: "n1.example.net", Mask: "*.example.net"}, CodePanel},
		{"crm", "other.example.net", 443, Verdict{Host: "other.example.net", Mask: "*.example.net"}, CodeOK},

		// Off the list every name is host, a closed one too: no code tells the names of nodes.
		{"idle", "n1.example.net", 443, Verdict{Host: "n1.example.net"}, CodeHost},
		{"idle", "panel.example.net", 443, Verdict{Host: "panel.example.net"}, CodeHost},
		{"idle", "api.telegram.org", 443, Verdict{Host: "api.telegram.org"}, CodeHost},
		{"idle", "api.acme.dev", 443, Verdict{Host: "api.acme.dev"}, CodeHost},
		{"gone", "api.acme.dev", 443, Verdict{Host: "api.acme.dev"}, CodeHost},
		{"", "api.acme.dev", 443, Verdict{Host: "api.acme.dev"}, CodeHost},

		{"bot", "api.acme.dev", 443, Verdict{Host: "api.acme.dev"}, CodeOK},
	} {
		if got, code := p.Allow(c.iid, c.host, c.port); got != c.want || code != c.code {
			t.Errorf("%s to %s:%d: %+v %s, want %+v %s", c.iid, c.host, c.port, got, code, c.want, c.code)
		}
	}
}

// What is no DNS name is off every list, a mask in place of a name and an address included.
func TestAllowTakesNamesAlone(t *testing.T) {
	p := mustPolicy(t, testDoc)
	for _, host := range []string{
		"", ".", "*.example.com", "*", "localhost", "example..com", "b.example.com:443", "https://api.acme.dev",
		"1.1.1.1", "127.0.0.1", "0x7f.1", "2130706433", "::1", "[::1]", "::ffff:1.1.1.1", "api.acme.dev\x00", " api.acme.dev",
		"api.acme.dev\r\nHost: x", "пример.рф", "\u212aa.example.com", strings.Repeat("a", 64) + ".example.com",
	} {
		if got, code := p.Allow("crm", host, 443); code != CodeHost || got != (Verdict{}) {
			t.Errorf("%q: %+v %s, want the code host and no name", host, got, code)
		}
	}
	if _, code := (*Policy)(nil).Allow("crm", "api.acme.dev", 443); code != CodeHost {
		t.Errorf("no policy: %s", code)
	}
}

// The names of Telegram are closed with everything below them and nothing next to them.
func TestTelegramNames(t *testing.T) {
	for _, s := range TelegramSuffixes {
		for _, host := range []string{s, "api." + s, "a.b.c." + s} {
			if !telegramName(host) {
				t.Errorf("%s is open", host)
			}
		}
		for _, host := range []string{"my" + s, s + ".example.com", strings.TrimSuffix(s, s[strings.LastIndexByte(s, '.'):]) + ".example"} {
			if telegramName(host) {
				t.Errorf("%s is closed", host)
			}
		}
	}
}

// The networks of Telegram are addresses of the internet: one of them alone would be closed by
// another rule and this list would never be asked.
func TestTelegramNetworksAreGlobal(t *testing.T) {
	if len(TelegramNetworks) == 0 {
		t.Fatal("no networks")
	}
	for _, n := range TelegramNetworks {
		if !netaddr.Global(n.Addr()) || n != n.Masked() {
			t.Errorf("%s", n)
		}
	}
	if slices.Contains(TelegramSuffixes, "") {
		t.Error("an empty suffix closes every name")
	}
}
