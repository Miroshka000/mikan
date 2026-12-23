package links

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
	portHTTPS   = 443
	maxPort     = 65535
)

// address is an address of the web in its parts. Every program reads the same host in it: there is
// no user name, no backslash and no character a browser drops, and the host is a DNS name.
type address struct {
	scheme string // http or https
	host   string // as manifest.NormalizeHost gives it
	port   int    // 0: not named
	path   string // "" or from the "/"
	// query and fragment are what stands behind "?" and "#", the mark with it: "" is without one.
	query, fragment string
}

// parse reads [http[s]://]host[:port][/path][?query][#fragment]. Without a scheme it is http, as
// Telegram has it. ok is false for anything else, and for what programs read in two ways.
func parse(raw string) (a address, ok bool) {
	rest := raw
	a.scheme = schemeHTTP
	if scheme, behind, found := strings.Cut(raw, "://"); found && !strings.ContainsAny(scheme, "/?#") {
		a.scheme, rest = strings.ToLower(scheme), behind
		if a.scheme != schemeHTTP && a.scheme != schemeHTTPS {
			return address{}, false
		}
	}
	authority := rest
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		authority, rest = rest[:i], rest[i:]
	} else {
		rest = ""
	}
	if a.host, a.port, ok = hostPort(authority); !ok {
		return address{}, false
	}
	if rest, ok = escape(rest); !ok {
		return address{}, false
	}
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		rest, a.fragment = rest[:i], "#"+strings.ReplaceAll(rest[i+1:], "#", "%23")
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		rest, a.query = rest[:i], rest[i:]
	}
	a.path = rest
	return a, true
}

// hostPort reads host[:port]. The final dot of a full name is refused: to a browser that is
// another site.
func hostPort(s string) (host string, port int, ok bool) {
	if name, digits, found := strings.Cut(s, ":"); found {
		n, err := strconv.ParseUint(digits, 10, 16)
		if err != nil || n == 0 || n > maxPort || digits[0] == '0' {
			return "", 0, false
		}
		s, port = name, int(n)
	}
	if strings.HasSuffix(s, ".") {
		return "", 0, false
	}
	host, err := manifest.NormalizeHost(s)
	return host, port, err == nil
}

// escape writes what stands behind a host in ASCII, as a browser sends it. ok is false for what
// programs drop or take for another character: spaces, controls, a backslash, what is invisible,
// and a percent sign that escapes nothing.
func escape(s string) (string, bool) {
	var out strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '%':
			if i+2 >= len(s) || !hexDigit(s[i+1]) || !hexDigit(s[i+2]) {
				return "", false
			}
			out.WriteByte('%')
		case r == '\\', r == utf8.RuneError && size == 1, !visible(r):
			return "", false
		case r > unicode.MaxASCII, strings.ContainsRune("\"<>^`{|}", r):
			for _, b := range []byte(s[i : i+size]) {
				fmt.Fprintf(&out, "%%%02X", b)
			}
		default:
			out.WriteRune(r)
		}
		i += size
	}
	return out.String(), true
}

// visible: a person sees the character, and it is no space.
func visible(r rune) bool {
	return unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.S) &&
		!unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

func hexDigit(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// at is the address at base, scheme://host[:port].
func (a address) at(base string) string {
	path := a.path
	if path == "" && a.query+a.fragment != "" {
		path = "/"
	}
	return base + path + a.query + a.fragment
}

func (a address) String() string {
	base := a.scheme + "://" + a.host
	if a.port != 0 {
		base += ":" + strconv.Itoa(a.port)
	}
	return a.at(base)
}

// servedAt: the address leads to that https port. A plain http one without a port does when it is
// the usual one: the panel sends its visitors on from port 80.
func (a address) servedAt(port int) bool {
	if a.port == 0 {
		return port == portHTTPS
	}
	return a.port == port
}
