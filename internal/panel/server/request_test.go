package server

import (
	"net/http"
	"net/netip"
	"testing"

	"mikan/internal/panel/addons/v3net"
)

func TestClientIP(t *testing.T) {
	SetTrustedProxies([]netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("2001:db8:ffff::/48")})
	t.Cleanup(func() { SetTrustedProxies(nil) })
	for _, c := range []struct {
		xff, remote string
		trust       bool
		want        string
	}{
		{"", "198.51.100.7:5555", false, "198.51.100.7"},
		{"", "[::ffff:198.51.100.7]:5555", false, "198.51.100.7"},
		{"", "[2001:db8::1]:443", false, "2001:db8::1"},
		{"10.0.0.1, 203.0.113.5", "127.0.0.1:1", true, "203.0.113.5"},
		{"203.0.113.5", "127.0.0.1:1", false, "127.0.0.1"},       // not trusted: the peer
		{"1.2.3.4, not-an-ip", "127.0.0.1:1", true, "127.0.0.1"}, // garbage: the peer
		{"", "unix-socket", false, "unix-socket"},
		{"203.0.113.5", "unix-socket", true, "203.0.113.5"},              // a local socket is a proxy on this server
		{"203.0.113.5", "10.0.0.2:1", true, "203.0.113.5"},               // a proxy on the private network
		{"203.0.113.5", "[::ffff:172.17.0.1]:1", true, "203.0.113.5"},    // a Docker network, on a dual-stack socket
		{"203.0.113.5", "100.64.0.9:1", true, "203.0.113.5"},             // a tunnel's address
		{"203.0.113.5", "198.51.100.7:5555", true, "198.51.100.7"},       // straight from the internet: its own word
		{"203.0.113.5", "[2001:db8::1]:443", true, "2001:db8::1"},        // the same over IPv6
		{"203.0.113.5", "192.0.2.44:5555", true, "203.0.113.5"},          // a network named as a proxy's
		{"203.0.113.5", "[2001:db8:ffff::9]:443", true, "203.0.113.5"},   // and an IPv6 one
		{"203.0.113.5", "[::ffff:192.0.2.44]:5555", true, "203.0.113.5"}, // the named network on a dual-stack socket
		{"203.0.113.5", "192.0.3.44:5555", true, "192.0.3.44"},           // next to the named network, not in it
	} {
		h := http.Header{}
		if c.xff != "" {
			h.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientIP(h, c.remote, c.trust); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// A proxy adds its entry to the client's line, as nginx does, or as a line of its own after the
// client's, as HAProxy's option forwardfor does: the last entry of the last line is the proxy's,
// and what stands before it may be the client's own word.
func TestClientIPOfAHeaderInLines(t *testing.T) {
	const client, forged = "198.51.100.7", "203.0.113.66"
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"the client's line, then the proxy's":    {[]string{forged, client}, client},
		"lists in both lines":                    {[]string{forged + ", 10.0.0.1", "203.0.113.67, " + client}, client},
		"several lines of the client's":          {[]string{forged, "127.0.0.1", "", client}, client},
		"a line of the client's that is no list": {[]string{"not-an-ip,,", client}, client},
		"the proxy's line is no address":         {[]string{forged, "unknown"}, "127.0.0.1"},
		"the proxy's line is empty":              {[]string{forged, ""}, "127.0.0.1"},
	} {
		if got := ClientIP(http.Header{"X-Forwarded-For": c.lines}, "127.0.0.1:1", true); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if got := ClientIP(http.Header{"X-Forwarded-For": {forged, client}}, "192.0.2.9:1", true); got != "192.0.2.9" {
		t.Errorf("straight from the internet: %q, want the peer", got)
	}
}

// What an addon on the bridge writes in X-Forwarded-For is its own word (spec §10.5): the
// client is the socket's address, however it is written and whatever MIKAN_TRUSTED_PROXIES
// names. The other private networks are a proxy's as before, and on a server without the bridge
// its range is one of them.
func TestClientIPFromTheAddonsBridge(t *testing.T) {
	t.Cleanup(func() {
		SetTrustedProxies(nil)
		v3net.Set(netip.Prefix{})
	})
	const forged = "203.0.113.5"
	bridge, docker := netip.MustParsePrefix("172.30.0.0/24"), netip.MustParsePrefix("172.16.0.0/12")
	for _, c := range []struct {
		name    string
		bridge  netip.Prefix
		proxies []netip.Prefix
		remote  string
		want    string
	}{
		{"an addon", bridge, nil, "172.30.0.5:40000", "172.30.0.5"},
		{"on a dual-stack socket", bridge, nil, "[::ffff:172.30.0.5]:40000", "172.30.0.5"},
		{"in a network of proxies", bridge, []netip.Prefix{docker}, "172.30.0.5:40000", "172.30.0.5"},
		{"both", bridge, []netip.Prefix{docker}, "[::ffff:172.30.0.5]:40000", "172.30.0.5"},
		{"the bridge named itself", bridge, []netip.Prefix{bridge}, "172.30.0.5:40000", "172.30.0.5"},
		{"another Docker network", bridge, nil, "172.18.0.5:40000", forged},
		{"another Docker network, named", bridge, []netip.Prefix{docker}, "172.18.0.5:40000", forged},
		{"next to the bridge", bridge, nil, "172.30.1.5:40000", forged},
		{"loopback", bridge, nil, "127.0.0.1:40000", forged},
		{"a local socket", bridge, nil, "unix-socket", forged},
		{"no bridge", netip.Prefix{}, nil, "172.30.0.5:40000", forged},
	} {
		v3net.Set(c.bridge)
		SetTrustedProxies(c.proxies)
		if got := ClientIP(http.Header{"X-Forwarded-For": {forged}}, c.remote, true); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestFetchSite(t *testing.T) {
	for _, c := range []struct {
		site, origin string
		want         Site
	}{
		{"same-origin", "", SiteSame},
		{"cross-site", "", SiteCross},
		{"same-site", "", SiteCross},
		{"none", "", SiteUnknown},
		{"", "", SiteUnknown},
		{"", "https://panel.example", SiteSame},
		{"", "https://evil.example", SiteCross},
		{"", "null", SiteCross},
	} {
		h := http.Header{}
		if c.site != "" {
			h.Set("Sec-Fetch-Site", c.site)
		}
		if c.origin != "" {
			h.Set("Origin", c.origin)
		}
		if got := FetchSite(h, "panel.example"); got != c.want {
			t.Errorf("%+v: %v", c, got)
		}
	}
}
