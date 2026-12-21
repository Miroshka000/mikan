package egress

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/safefetch"
)

// closedNets are the addresses no name of an addon may lead to, written down apart from the
// code under test: the IANA registries of special addresses, the addresses of testLocal and
// testDoc, and Telegram's.
var closedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.168.0.0/16", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "168.63.129.16/32",
		"::/3", "4000::/2", "8000::/1", "2001:db8::/32",
		"198.41.0.4/32", "198.41.0.99/32", "2a01:4f8:c0c:1::1/128", "203.0.114.7/32", "2a01:4f8:1:2::7/128", "198.41.1.1/32",
		"91.108.4.0/22", "91.108.8.0/21", "91.108.16.0/21", "91.108.56.0/22", "91.105.192.0/23", "149.154.160.0/20", "185.76.151.0/24",
		"2001:b28:f23c::/47", "2001:b28:f23f::/48", "2001:67c:4e8::/48", "2a0a:f280::/32",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// inside is the IPv4 address a connection to an IPv6 one comes to, by the byte: mapped, NAT64
// and 6to4 ones carry it.
func inside(a netip.Addr) netip.Addr {
	b := a.As16()
	switch {
	case a.Is4(), slices.Equal(b[:12], []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0xff}),
		slices.Equal(b[:12], []byte{0, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0}):
		return netip.AddrFrom4([4]byte(b[12:]))
	case b[0] == 0x20 && b[1] == 0x02:
		return netip.AddrFrom4([4]byte(b[2:6]))
	}
	return a
}

// FuzzHostMatch: whatever the list, the name and the address the name leads to, a request that
// passes goes to a name of the list, to none of Telegram's or the panel's, and never to a closed
// address.
func FuzzHostMatch(f *testing.F) {
	for _, s := range []struct{ rule, host, addr string }{
		{"api.acme.dev", "API.acme.dev.", "1.1.1.1"},
		{"*.example.com", "a.example.com", "127.0.0.1"},
		{"*.telegram.org", "api.telegram.org", "149.154.167.220"},
		{"*.example.net", "panel.example.net", "::ffff:10.0.0.1"},
		{"*.example.net", "n1.example.net.", "2002:7f00:1::1"},
		{"*.t.me", "a.t.me", "64:ff9b::a9fe:a9fe"},
		{"*.co.uk", "acme.co.uk", "2002:a83f:8110::1"},
		{"x.localhost", "x.localhost", "::1"},
		{"1.2.3.a", "1.2.3.a", "200::1"},
	} {
		a := netip.MustParseAddr(s.addr)
		f.Add(s.rule, s.host, uint16(443), a.AsSlice())
	}
	local := testLocal(Options{Interfaces: ifaces("127.0.0.1/8", "198.41.0.4/24", "198.41.0.99/24", "2a01:4f8:c0c:1::1/64", "172.30.0.1/24")})
	local.named = map[string][]netip.Addr{"panel.example.net": {netip.MustParseAddr("198.41.1.1")}}
	f.Fuzz(func(t *testing.T, ruleHost, host string, port uint16, ip []byte) {
		doc := testDoc
		doc.Installs = []Installation{{IID: "crm", Addr: "172.30.0.7", Rules: []Rule{{Host: ruleHost, Ports: []int{443, 8443}}}}, {IID: "idle", Addr: "172.30.0.8"}}
		p, err := NewPolicy(doc, testSubnet)
		if err != nil {
			return // no rule of the list, so no policy
		}
		if _, code := p.Allow("idle", host, int(port)); code != CodeHost {
			t.Fatalf("%q without a list: %s", host, code)
		}
		v, code := p.Allow("crm", host, int(port))
		if code != CodeOK {
			if slices.Contains([]Code{CodeTelegram, CodePanel}, code) && !listed(ruleHost, v.Host) {
				t.Fatalf("%q off the list %q got %s", host, ruleHost, code)
			}
			return
		}
		checkOpenName(t, ruleHost, host, int(port), v)
		addr, ok := netip.AddrFromSlice(ip)
		if !ok {
			return
		}
		checkDial(t, p, local, addr)
	})
}

// listed says, by the labels alone, whether a name is what the rule stands for.
func listed(rule, host string) bool {
	r := strings.Split(strings.ToLower(strings.TrimSuffix(rule, ".")), ".")
	h := strings.Split(host, ".")
	return len(r) == len(h) && slices.Equal(r[1:], h[1:]) && (r[0] == "*" || r[0] == h[0])
}

func checkOpenName(t *testing.T, rule, host string, port int, v Verdict) {
	t.Helper()
	switch {
	case port != 443 && port != 8443:
		t.Fatalf("port %d is open", port)
	case !strings.EqualFold(strings.TrimSuffix(host, "."), v.Host) || strings.ToLower(v.Host) != v.Host:
		t.Fatalf("%q became %q", host, v.Host)
	case !listed(rule, v.Host):
		t.Fatalf("%q is off the list %q", v.Host, rule)
	case (v.Mask != "") != strings.HasPrefix(rule, "*"):
		t.Fatalf("the mask of %q by %q is %q", v.Host, rule, v.Mask)
	}
	if _, err := netip.ParseAddr(v.Host); err == nil {
		t.Fatalf("%q is an address", v.Host)
	}
	for _, closed := range []string{"panel.example.net", "sub.example.net", "old.example.net", "n1.example.net"} {
		if v.Host == closed {
			t.Fatalf("%s is open", closed)
		}
	}
	for _, s := range []string{"telegram.org", "telegram.me", "t.me", "telegra.ph", "telesco.pe"} {
		if strings.HasSuffix("."+v.Host, "."+s) {
			t.Fatalf("%s is open", v.Host)
		}
	}
}

// checkDial asks what a dial asks before it connects: the dialer's own check of the address.
func checkDial(t *testing.T, p *Policy, l *Local, addr netip.Addr) {
	t.Helper()
	d := safefetch.Dialer(AddrPolicy(p, l), time.Second)
	err := d.Control("tcp", net.JoinHostPort(addr.String(), "443"), nil)
	if err != nil && !errors.Is(err, ErrAddress) {
		t.Fatalf("%s: %v", addr, err)
	}
	comesTo := inside(addr)
	closed := slices.ContainsFunc(closedNets, func(n netip.Prefix) bool { return n.Contains(comesTo) })
	if closed && err == nil {
		t.Fatalf("%s, that is %s, is open", addr, comesTo)
	}
	if !closed && err != nil {
		t.Fatalf("%s, that is %s, is closed: %v", addr, comesTo, err)
	}
}

// FuzzPolicy: a file Load takes is right in every field, reads the same once written again, and
// opens nothing that is closed, whatever its bytes were.
func FuzzPolicy(f *testing.F) {
	for _, raw := range []string{
		`{"format":1,"seq":1,"closed":{},"installs":[]}`,
		`{"format":1,"seq":9,"closed":{"panel":["panel.example.net"],"nodes":["n1.example.net"],"addrs":["203.0.114.7"]},"installs":[{"iid":"crm","addr":"172.30.0.7","rules":[{"host":"*.acme.dev","ports":[443,465]},{"host":"api.telegram.org"},{"host":"*.example.net"}],"budget":{"day":86400,"limit":5,"fetched":1,"metered":2}},{"iid":"shop","addr":"172.30.0.8","budget":{"day":0,"limit":0,"fetched":0,"metered":0}}]}`,
		`{"format":1,"seq":1,"closed":{"addrs":["::ffff:10.0.0.1"]},"installs":[{"iid":"a","addr":"172.30.0.255","budget":{"day":0,"limit":1,"fetched":0,"metered":0}}]}`,
		`{"format":1,"seq":1,"installs":[{"iid":"a","addr":"172.30.0.7"},{"iid":"b","addr":"172.30.0.7"}]}`,
		`{"format":1,"Format":1}`, `null`, `{"format":1e0,"seq":1}`,
	} {
		f.Add([]byte(raw))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		p, err := parse(raw, testSubnet)
		if err != nil {
			if p != nil {
				t.Fatal("an error and a policy")
			}
			return
		}
		if p.Seq() < 1 || len(p.byIID) != len(p.installs) || len(p.byAddr) != len(p.installs) {
			t.Fatalf("seq %d, %d installations, %d ids, %d addresses", p.Seq(), len(p.installs), len(p.byIID), len(p.byAddr))
		}
		path := filepath.Join(t.TempDir(), "policy.json")
		if err := p.Write(path); err != nil {
			t.Fatalf("not to be written again: %v", err)
		}
		again, err := Load(path, testSubnet)
		if err != nil {
			t.Fatalf("not to be read again: %v", err)
		}
		for _, in := range p.Installs() {
			checkInstall(t, p, again, in)
		}
	})
}

func checkInstall(t *testing.T, p, again *Policy, in Installation) {
	t.Helper()
	addr, err := netip.ParseAddr(in.Addr)
	if err != nil || !testSubnet.Contains(addr) {
		t.Fatalf("%s at %q", in.IID, in.Addr)
	}
	if got, ok := again.Source(addr); !ok || got.IID != in.IID || got.Budget != in.Budget || len(got.Rules) != len(in.Rules) {
		t.Fatalf("%+v became %+v", in, got)
	}
	if n := in.Budget.Left(in.Budget.Day, in.Budget.Metered); n < 0 || n > in.Budget.Limit {
		t.Fatalf("%d left of %+v", n, in.Budget)
	}
	for _, r := range in.Rules {
		host := strings.Replace(r.Host, "*", "x", 1)
		v, code := p.Allow(in.IID, host, r.Ports[0])
		if vv, c := again.Allow(in.IID, host, r.Ports[0]); vv != v || c != code {
			t.Fatalf("%s: %s, then %s", host, code, c)
		}
		if code != CodeOK && code != CodeTelegram && code != CodePanel {
			t.Fatalf("%s:%s of the list: %s", host, strconv.Itoa(r.Ports[0]), code)
		}
		if closed := p.closed.names[host] || telegramName(host); closed != (code != CodeOK) {
			t.Fatalf("%s: %s", host, code)
		}
	}
}

// FuzzSpool: whatever a proxy that was broken into writes, the panel gets rows and readings that
// are right in every field, one of a key, and sums that a bigint holds.
func FuzzSpool(f *testing.F) {
	for _, raw := range []string{
		`{"log":{"iid":"crm","hour":1797940800,"host":"a.acme.dev","mask":"*.acme.dev","port":443,"result":"ok","conns":1,"up":2,"down":3}}` + "\n",
		`{"meter":{"iid":"crm","day":1797897600,"bytes":5}}` + "\n" + `{"lost":3}` + "\n" + `{"meter":{"iid":"crm","day":1797897600,"bytes":1125899906842624}}`,
		`{"log":{"iid":"crm","hour":1797940800,"host":"other","port":0,"result":"host","conns":1125899906842624,"up":0,"down":0}}` + "\n" +
			`{"log":{"iid":"crm","hour":1797940800,"host":"other","port":0,"result":"host","conns":1125899906842624,"up":0,"down":0}}` + "\n",
		"\n\n{}\n", `{"lost":-1}`,
	} {
		f.Add([]byte(raw))
	}
	dir := f.TempDir()
	name := spoolName(noon, spoolProcess, 1) + spoolExt
	f.Fuzz(func(t *testing.T, raw []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		b, err := ReadSpool(dir, name, noon)
		if err != nil {
			t.Fatal(err)
		}
		if lines := bytes.Count(raw, []byte{'\n'}) + 1; b.Bad+len(b.Rows)+len(b.Readings) > lines || b.Lost < 0 || b.Lost > maxBytes {
			t.Fatalf("%d lines gave %+v", lines, b)
		}
		rows, readings := map[rowKey]bool{}, map[meterKey]bool{}
		for _, r := range b.Rows {
			if !r.valid(noon) || rows[r.key()] {
				t.Fatalf("%+v", r)
			}
			rows[r.key()] = true
		}
		for _, r := range b.Readings {
			k := meterKey{r.IID, r.Day}
			if !r.valid(noon) || readings[k] {
				t.Fatalf("%+v", r)
			}
			readings[k] = true
		}
	})
}
