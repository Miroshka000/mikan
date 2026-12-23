package serve

import (
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"mikan/internal/hostname"
)

// The headers that move a subscription to another address, which the Mikan apps (Mikan,
// Kabosu) and ClashFest read. An app that gets MoveHeader fetches the link there once and
// takes it as the profile's link only when that fetch gives the subscription; it keeps
// FallbackHeader from its last good fetch and goes there when the link it has stops answering.
// Mikan and Kabosu take an https link alone, and only from a subscription fetched over https.
const (
	MoveHeader     = "X-Subscription-Url"
	FallbackHeader = "X-Subscription-Fallback-Url"
)

// moveHeaders name the user's link at the address the subscriptions moved to and at their
// spare one (Config.MoveBase, Config.FallbackBase).
func moveHeaders(hd http.Header, u User, cfg Config) {
	if u.Token == "" {
		return
	}
	if cfg.MoveBase != "" {
		hd.Set(MoveHeader, cfg.MoveBase+"/"+u.Token)
	}
	if cfg.FallbackBase != "" {
		hd.Set(FallbackHeader, cfg.FallbackBase+"/"+u.Token)
	}
}

// MoveAddress reads an address the admin gives for the subscriptions to move to or fall back
// on: a domain or an IP address a CA certifies (hostname.Public), then ":port" when the links'
// own port is not the one. It gives the host and the port, 0 when none is given; ok is false
// when s is no such address.
func MoveAddress(s string) (host string, port int, ok bool) {
	if s == "" || strings.ContainsAny(s, "/\\@?#% \t\r\n") {
		return "", 0, false
	}
	host = s
	if h, p, err := net.SplitHostPort(s); err == nil {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return "", 0, false
		}
		host, port = h, n
	} else if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		host = s[1 : len(s)-1] // an IPv6 address in brackets, without a port
	}
	if !hostname.Public(host) {
		return "", 0, false
	}
	return strings.ToLower(host), port, true
}

// MoveBase is the base of the links at the address s (MoveAddress) as subBase has them at the
// address they are handed out on: https, the host of s, the port of s or else subBase's, and
// subBase's path. "" when either is not one.
func MoveBase(subBase, s string) string {
	base, err := url.Parse(subBase)
	if err != nil || base.Host == "" {
		return ""
	}
	host, port, ok := MoveAddress(s)
	if !ok {
		return ""
	}
	p := strconv.Itoa(port)
	if port == 0 {
		p = base.Port()
	}
	addr := host
	if strings.Contains(host, ":") {
		addr = "[" + host + "]"
	}
	if p != "" && p != "443" {
		addr = net.JoinHostPort(host, p)
	}
	return "https://" + addr + strings.TrimSuffix(base.EscapedPath(), "/")
}
