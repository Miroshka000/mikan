package tgtext

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// linkTo is the entity of a link to address, read the way Telegram reads it: tg://user?id=…
// mentions an account, anything else is a text_link to the address in Telegram's own spelling
// (addressOf). ok is false when Telegram sees no address there. It makes no link then and says
// nothing, so neither does this package.
func linkTo(address string) (e Entity, ok bool) {
	address = Clean(address)
	if params, ok := appLink(address, "user"); ok {
		id, _ := param(params, "id")
		if n, ok := integer(id); ok && (User{ID: n}).valid() {
			return Entity{Type: TextMention, User: User{ID: n}}, true
		}
	}
	url, ok := addressOf(address)
	return Entity{Type: TextLink, URL: url}, ok
}

// appLink reads a link into Telegram's app, tg://<host>?a=b&c=d or without the slashes: the
// parameters of it.
func appLink(address, host string) (params string, ok bool) {
	rest, ok := cutFold(address, "tg:")
	if !ok {
		return "", false
	}
	return hostParams(rest, host)
}

// hostParams reads what stands behind "tg:" in a link to host.
func hostParams(rest, host string) (params string, ok bool) {
	rest, ok = cutHost(rest, host)
	if !ok {
		return "", false
	}
	rest, ok = strings.CutPrefix(strings.TrimPrefix(rest, "/"), "?")
	params, _, _ = strings.Cut(rest, "#")
	return params, ok
}

// cutHost takes the host off what stands behind "tg:".
func cutHost(rest, host string) (string, bool) {
	rest, ok := cutFold(strings.TrimPrefix(rest, "//"), host)
	return rest, ok && (rest == "" || strings.IndexByte("/?#", rest[0]) >= 0)
}

func param(params, name string) (string, bool) {
	for p := range strings.SplitSeq(params, "&") {
		if key, value, _ := strings.Cut(p, "="); strings.EqualFold(key, name) {
			return value, true
		}
	}
	return "", false
}

// cutFold is strings.CutPrefix for a prefix in ASCII, in either case.
func cutFold(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || !strings.EqualFold(s[:len(prefix)], prefix) {
		return s, false
	}
	return s[len(prefix):], true
}

// addressOf is an address in the spelling Telegram keeps it in (TDLib, get_checked_link): with
// a scheme, "http" when it has none, the host in lower case and a path. Of the other schemes it
// takes those of its own apps. A name before "@" and a port stay in the address for the policy
// of links to see.
func addressOf(s string) (string, bool) {
	for _, app := range []string{"tg", "ton"} {
		if rest, ok := cutFold(s, app+":"); ok {
			return appAddress(app, strings.TrimPrefix(rest, "//"))
		}
	}
	if rest, ok := cutFold(s, tonSite+":"); ok {
		return siteAddress(strings.TrimPrefix(rest, "//"))
	}
	a, ok := takeApart(s)
	if !ok || !a.ipv6 && !strings.Contains(a.host, ".") {
		return "", false
	}
	return a.String(), true
}

// Address is addressOf for a caller that compares two addresses: those of one spelling here are one
// address to Telegram. What it gives may still name a host in ways other programs read otherwise. ok is
// false for one with nothing before its "@" too: in a text Telegram makes no link of "@acme.example"
// but one of the name @acme.
func Address(s string) (string, bool) {
	s = Clean(s)
	if a, ok := takeApart(s); ok && a.nameless {
		return "", false
	}
	return addressOf(s)
}

// tonSite is the scheme of the sites in TON, whose names are those of hosts.
const tonSite = "tonsite"

func siteAddress(rest string) (string, bool) {
	a, ok := takeApart(rest)
	if _, http := cutFold(rest, "http://"); !ok || http || a.scheme == "https" || !a.ipv6 && !strings.Contains(a.host, ".") {
		return "", false
	}
	_, site, _ := strings.Cut(a.String(), "://")
	return tonSite + "://" + site, true
}

func appAddress(app, rest string) (string, bool) {
	a, ok := takeApart(rest)
	_, http := cutFold(rest, "http://")
	if !ok || http || a.scheme == "https" || a.userinfo != "" || a.port != 0 || a.ipv6 {
		return "", false
	}
	for i := range len(a.host) {
		if c := a.host[i]; !alnum(c) && c != '-' && c != '_' {
			return "", false
		}
	}
	path := a.path
	if strings.HasPrefix(path, "/?") {
		path = path[1:]
	}
	return app + "://" + a.host + path, true
}

// address is an address in its parts.
type address struct {
	scheme, userinfo, host string
	nameless               bool   // "@" stands before the host and nothing before that
	ipv6                   bool   // the host is one, in its brackets
	port                   int    // 0 for none
	path                   string // from the first "/", the query and the fragment with it
}

func (a address) String() string {
	var out strings.Builder
	out.WriteString(a.scheme + "://")
	if a.userinfo != "" {
		out.WriteString(a.userinfo + "@")
	}
	out.WriteString(a.host)
	if a.port != 0 {
		out.WriteString(":" + strconv.Itoa(a.port))
	}
	out.WriteString(a.path)
	return out.String()
}

// takeApart reads [http[s]://][userinfo@]host[:port][/…] (TDLib, parse_url).
func takeApart(s string) (address, bool) {
	a := address{scheme: "http"}
	if i := strings.IndexAny(s, ":/?#@[]"); i >= 0 && strings.HasPrefix(s[i:], "://") {
		a.scheme, s = lower(s[:i]), s[i+len("://"):]
		if a.scheme != "http" && a.scheme != "https" {
			return address{}, false
		}
	}
	authority, path := s, ""
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		authority, path = s[:i], s[i:]
	}
	a.path = pathOf(path)
	if i := strings.LastIndexAny(authority, ":]@"); i > 0 && authority[i] == ':' {
		port, ok := portOf(authority[i+1:])
		if !ok {
			return address{}, false
		}
		a.port, authority = port, authority[:i]
	}
	if i := strings.LastIndexByte(authority, '@'); i >= 0 {
		a.userinfo, authority, a.nameless = authority[:i], authority[i+1:], i == 0
	}
	a.host = lower(authority)
	if strings.HasPrefix(a.host, "[") && strings.HasSuffix(a.host, "]") {
		ip, err := netip.ParseAddr(a.host[1 : len(a.host)-1])
		a.ipv6 = err == nil && ip.Is6() && ip.Zone() == ""
		return a, a.ipv6
	}
	return a, validHost(a.host)
}

func portOf(s string) (int, bool) {
	for len(s) > 1 && s[0] == '0' {
		s = s[1:]
	}
	n, ok := integer(s)
	return int(n), ok && n > 0 && n <= 65535
}

// pathOf is what stands behind the host, with a "/" before it, no spaces behind it and those
// inside in the percent form.
func pathOf(s string) string {
	for s != "" && space(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	if s == "" || s[0] != '/' {
		s = "/" + s
	}
	var out strings.Builder
	for i := range len(s) {
		if c := s[i]; c <= ' ' {
			fmt.Fprintf(&out, "%%%02X", c)
		} else {
			out.WriteByte(c)
		}
	}
	return out.String()
}

// validHost: letters, digits and the marks RFC 3986 lets into a name, a percent sign with two
// digits behind it, and anything that is not ASCII.
func validHost(host string) bool {
	if host == "" || host == "." {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		switch {
		case alnum(c), c >= 0x80, strings.IndexByte(".-_!$,~*'();&+=", c) >= 0:
		case c == '%' && i+2 < len(host) && hexDigit(host[i+1]) && hexDigit(host[i+2]):
			i += 2
		default:
			return false
		}
	}
	return true
}
