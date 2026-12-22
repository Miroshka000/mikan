package netfetch

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
	"golang.org/x/net/http/httpguts"

	"mikan/internal/egress"
)

// Request is what the addon asks for: the body of POST /api/v1/addon/net/fetch.
type Request struct {
	Method     string            `json:"method"`
	URL        string            `json:"url"`
	Headers    map[string]string `json:"headers,omitempty"`
	Body       string            `json:"body,omitempty"`
	BodyBase64 []byte            `json:"body_base64,omitempty"`
	Secrets    []string          `json:"secrets,omitempty"`
	TimeoutMS  int64             `json:"timeout_ms,omitempty"` // 0: egress.FetchTimeoutDefault
}

// Way is an installation's way out, the same one the proxy gives it.
type Way interface {
	// Allow judges a host, as manifest.NormalizeHost gives it, and a port before any DNS query:
	// egress.CodeOK, or the refusal.
	Allow(host string, port uint16) egress.Code
	// AllowAddr judges an address a connection is about to be made to, as a safefetch.Policy.
	AllowAddr(addr netip.Addr) error
}

// Call is a request ready to go out: its host is allowed and its secrets are in their places.
type Call struct {
	// Host and Port are where it goes, for the journal; WithSecret, whether a secret goes along.
	Host       string
	Port       uint16
	WithSecret bool

	out     *draft
	timeout time.Duration
	reach   func(netip.Addr) error // the Way's AllowAddr
	hidden  *redactor              // nil: nothing in the answer to cut out
}

// Prepare checks a request and puts the secrets into it. It refuses with an *Error or, when the
// request is not of the contract's form, a *FieldError; any other error is of secrets itself.
// now dates a signature.
func Prepare(ctx context.Context, r *Request, way Way, secrets Secrets, now time.Time) (*Call, error) {
	d, err := r.draft()
	if err != nil {
		return nil, err
	}
	var named []Secret
	if len(r.Secrets) > 0 {
		if named, err = secrets.Open(ctx, r.Secrets); err != nil {
			return nil, err
		}
		if len(named) != len(r.Secrets) {
			return nil, fmt.Errorf("netfetch: %d secrets opened of %d", len(named), len(r.Secrets))
		}
	}
	if err := d.address(r.URL, named); err != nil {
		return nil, err
	}
	if code := way.Allow(d.host, d.port); code != egress.CodeOK {
		return nil, denied(code, d.host, d.port)
	}
	for i := range named {
		if !named[i].goesTo(d.host) {
			return nil, hostDenied(r.Secrets[i])
		}
	}
	out, err := d.place(named, now)
	if err != nil {
		return nil, err
	}
	return &Call{Host: d.host, Port: d.port, WithSecret: len(named) > 0,
		out: d, timeout: r.timeout(), reach: way.AllowAddr, hidden: newRedactor(out)}, nil
}

// draft is a request on its way to the wire: what the addon wrote, then the secrets in it.
type draft struct {
	method string
	url    *url.URL // its host as NormalizeHost gives it, with the port when it is not 443
	host   string
	port   uint16
	header http.Header
	body   []byte

	written map[string]string // the addon's name of each header, by the canonical one
	taken   map[string]bool   // the places that have a secret
}

// draft checks what is the same for every installation, the address apart.
func (r *Request) draft() (*draft, error) {
	if !slices.Contains(egress.FetchMethods, r.Method) {
		return nil, &FieldError{"method", FieldEnum}
	}
	if ms := r.TimeoutMS; ms != 0 && (ms < egress.FetchTimeoutMin.Milliseconds() || ms > egress.FetchTimeoutMax.Milliseconds()) {
		return nil, &FieldError{"timeout_ms", FieldRange}
	}
	if len(r.Secrets) > egress.FetchSecretsMax {
		return nil, &FieldError{"secrets", FieldTooMany}
	}
	for i, name := range r.Secrets {
		if slices.Contains(r.Secrets[:i], name) {
			return nil, &FieldError{"secrets", FieldDuplicate}
		}
	}
	d := &draft{method: r.Method, header: http.Header{}, written: map[string]string{}, taken: map[string]bool{}}
	switch {
	case r.Body != "" && len(r.BodyBase64) > 0:
		return nil, &FieldError{"body_base64", FieldConflict}
	case r.Body != "":
		d.body = []byte(r.Body)
	default:
		d.body = r.BodyBase64
	}
	if err := d.headers(r.Headers); err != nil {
		return nil, err
	}
	return d, nil
}

func (r *Request) timeout() time.Duration {
	if r.TimeoutMS == 0 {
		return egress.FetchTimeoutDefault
	}
	return time.Duration(r.TimeoutMS) * time.Millisecond
}

// headers takes the addon's headers, in the order of their names, so that a request with two
// faults is refused for the same one each time.
func (d *draft) headers(given map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(given)) {
		switch {
		case !httpguts.ValidHeaderFieldName(name):
			return &FieldError{"headers", FieldName}
		case !httpguts.ValidHeaderFieldValue(given[name]):
			return &FieldError{"headers", FieldValue}
		case slices.Contains(egress.DroppedHeaders, strings.ToLower(name)):
			continue
		case panelSets(name):
			return misplaced(headerPointer(name))
		}
		key := http.CanonicalHeaderKey(name)
		if _, twice := d.written[key]; twice {
			return &FieldError{"headers", FieldDuplicate}
		}
		d.written[key] = name
		value := given[name]
		if key == headerAccept {
			value = charsetParam.ReplaceAllString(value, "")
		}
		d.header[key] = []string{value}
	}
	return nil
}

const headerAccept = "Accept"

// charsetParam is the charset asked for in an Accept, a header the contract drops when it stands
// alone: in a charset of the addon's choice a secret would come back unseen.
var charsetParam = regexp.MustCompile(`(?i)\s*;\s*charset\s*=\s*("[^"]*"|[^;,]*)`)

// panelSets says whether the panel alone sets the header: neither the addon nor a manifest does.
func panelSets(name string) bool {
	name = strings.ToLower(name)
	return slices.Contains(egress.DeniedHeaders, name) ||
		slices.ContainsFunc(egress.DeniedHeaderPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
}

// headerPointer is the JSON pointer of a header in the request.
func headerPointer(name string) string {
	return "/headers/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(name)
}

const httpsPort = 443

var (
	errAddress = errors.New("netfetch: not an address to send a request to")
	errScheme  = errors.New("netfetch: not https")
)

// address sets where the request goes: the addon's address, or the value of the secret that is
// one, to which the addon may only add parameters.
func (d *draft) address(given string, named []Secret) error {
	raw, own := given, true
	for i := range named {
		if in := named[i].Inject; in != nil && in.URL {
			if !own {
				return misplaced(secretPointer(i)) // the second address
			}
			raw, own = named[i].Value, false
			if err := d.setURL(raw); err != nil {
				return misplaced(secretPointer(i))
			}
		}
	}
	if own {
		switch err := d.setURL(raw); {
		case errors.Is(err, errScheme):
			return denied(egress.FetchScheme, "", 0)
		case err != nil:
			return &FieldError{"url", FieldURL}
		}
	} else if err := d.addQuery(given); err != nil {
		return err
	}
	return d.normalizeHost()
}

// wireURL reads an address into the form it goes out in.
func wireURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errAddress // and not err, which quotes the address
	}
	// net/url writes a path with a character out of place anew, and %2F in it would become a slash.
	u.RawPath = wireText(u.RawPath)
	u.RawQuery = wireText(u.RawQuery)
	return u, nil
}

// setURL reads an address of a request: https, a host, no user, no fragment, a port there is.
func (d *draft) setURL(raw string) error {
	u, err := wireURL(raw)
	if err != nil || u.Scheme == "" {
		return errAddress
	}
	if u.Scheme != "https" {
		return errScheme
	}
	if u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return errAddress
	}
	d.port = httpsPort
	if p := u.Port(); p != "" {
		port, err := strconv.ParseUint(p, 10, 16)
		if err != nil || port == 0 {
			return errAddress
		}
		d.port = uint16(port)
	}
	d.url = u
	return nil
}

// normalizeHost puts the host into the one form mikan compares hosts in. A host that has none, an
// IP address or a bare name, is on no list.
func (d *draft) normalizeHost() error {
	host, err := manifest.NormalizeHost(d.url.Hostname())
	if err != nil {
		return denied(egress.CodeHost, "", d.port)
	}
	d.host, d.url.Host = host, host
	if d.port != httpsPort {
		d.url.Host += ":" + strconv.Itoa(int(d.port))
	}
	return nil
}

// addQuery adds the addon's parameters to the address a secret gave; given is "" or "?query".
func (d *draft) addQuery(given string) error {
	if given == "" {
		return nil
	}
	query, ok := strings.CutPrefix(given, "?")
	if !ok || strings.Contains(query, "#") || strings.ContainsFunc(query, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return misplaced("/url")
	}
	d.url.RawQuery = strings.Trim(d.url.RawQuery+"&"+wireText(query), "&")
	return nil
}

// addressChars stand in a path or a query as they are, beside letters and digits; the brackets are
// what everyone writes there, whatever RFC 3986 says.
const addressChars = "-._~!$&'()*+,;=:@/?[]%"

// wireText is a path or a query as the request line can hold it: what is no character of an address
// goes as %XX, a space among them, which would end the address there.
func wireText(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte(addressChars, c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// Size is how many bytes the request takes inside TLS, for the budget to reserve.
func (c *Call) Size() int64 {
	d := c.out
	size := len(d.method+" "+d.url.RequestURI()+" HTTP/1.1\r\nHost: "+d.url.Host+"\r\n\r\n") + len(d.body)
	for name, values := range d.header {
		for _, v := range values {
			size += len(name + ": " + v + "\r\n")
		}
	}
	return int64(size)
}
