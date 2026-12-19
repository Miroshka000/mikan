// Package safefetch downloads what the panel takes from addresses the admin gives: the
// ingress lists of the filters, the geo bases of the routing. https from public addresses
// alone, every address checked as it is dialled and every redirect judged again, no proxy,
// the answer bounded in time and size. Only the panel downloads them: the nodes never reach
// out for them. Its Transport and policies (PublicOnly, AllowPrivate) are every other way out
// of the panel to a server it does not trust: addon sources, webhooks, an old panel's import,
// the certificate check, the panel's look at its own address.
package safefetch

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"syscall"
	"time"

	"mikan/internal/netaddr"
)

// Limits of a download: a server that is slow, talks on or sends a bomb must not hold the
// worker or fill the memory.
const (
	// DefaultTimeout is the whole download: connecting, the answer, the body.
	DefaultTimeout = 20 * time.Second
	// MaxURL bounds an address the admin gives.
	MaxURL         = 2048
	dialTimeout    = 10 * time.Second
	maxRedirects   = 3
	maxHeaderBytes = 64 << 10
)

// What is wrong with an address the admin gives (CheckURL).
var (
	ErrURL       = errors.New("safefetch: the address is not a URL with a host")
	ErrURLScheme = errors.New("safefetch: the address is not https")
	ErrURLLocal  = errors.New("safefetch: the address is not a public one")
)

// Why a download was not taken, besides what broke the connection.
var (
	// ErrBlocked: the address dialled or redirected to is no public one.
	ErrBlocked = errors.New("an address the panel does not download from")
	// ErrRedirect: a redirect to anything but https, or too many of them.
	ErrRedirect = errors.New("a redirect the panel does not download through")
	// ErrTooBig: the answer is longer than the limit.
	ErrTooBig = errors.New("the answer is longer than the limit")
)

// StatusError is an answer of another status than 200.
type StatusError struct {
	Code   int
	Status string
}

func (e *StatusError) Error() string { return "safefetch: the server answered " + e.Status }

// PublicAddr is where the panel downloads from: public addresses alone, as netaddr judges
// them (an address wrapped in NAT64 or mapped to IPv6 as the one inside), and none of a
// cloud's metadata services.
func PublicAddr(a netip.Addr) bool {
	return a.Zone() == "" && netaddr.IsPublic(a) && !netaddr.Metadata(a)
}

// A Policy judges an address a connection is about to be made to, after the name was looked
// up: nil lets the connection go, an error says why not. A host that is no address comes to
// it as the zero Addr, which a policy refuses.
type Policy func(netip.Addr) error

// PublicOnly lets a connection go to a public address alone (PublicAddr); ErrBlocked for the
// rest.
func PublicOnly(a netip.Addr) error {
	if !PublicAddr(a) {
		return ErrBlocked
	}
	return nil
}

// AllowPrivate lets a connection go to this server, its network and a carrier's NAT as well
// (an old panel on the same server, a receiver on the LAN, a Tailscale peer), still never to
// a link-local address, a cloud's metadata service or one no unicast connection reaches:
// ErrBlocked for those. Nor to an address with a zone, as PublicAddr: a zone is a link's
// scope, which a name never resolves to and none of those servers needs.
func AllowPrivate(a netip.Addr) error {
	if a.Zone() != "" {
		return ErrBlocked
	}
	switch netaddr.Classify(a) {
	case netaddr.Public, netaddr.Loopback, netaddr.Private, netaddr.Shared:
		if !netaddr.Metadata(a) {
			return nil
		}
	}
	return ErrBlocked
}

// Dialer connects where policy lets it alone. The check runs on the address a connection is
// about to be made to, after the name was looked up, so DNS cannot answer a public address to
// a check and a private one to the connection; a refusal wraps the policy's error.
func Dialer(policy Policy, timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		a, _ := netip.ParseAddr(host) // the zero Addr for none: the policy refuses it
		if err := policy(a); err != nil {
			return fmt.Errorf("%w: %s", err, host)
		}
		return nil
	}}
}

// Transport is the way out to a server the panel does not trust: no proxy (one from the
// environment would be dialled instead of the server, past the check), policy judged on every
// address dialled, a redirect's too, a connection per request (each judged on its own, none
// left idle behind), the handshake bounded by timeout and the answer's headers in size. The
// caller adds its own roots, and its client the whole request's timeout and redirect rule.
func Transport(policy Policy, timeout time.Duration) *http.Transport {
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            Dialer(policy, timeout).DialContext,
		TLSHandshakeTimeout:    timeout,
		MaxResponseHeaderBytes: maxHeaderBytes,
		DisableKeepAlives:      true,
	}
}

// Timeout says whether a download ran out of time.
func Timeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ne) && ne.Timeout()
}

// Options are what a Client is built with.
type Options struct {
	Allowed func(netip.Addr) bool // nil: PublicAddr; tests let httptest's 127.0.0.1 in
	TLS     *tls.Config           // nil: the system's roots
	Timeout time.Duration         // the whole download; 0: DefaultTimeout
	Agent   string                // the User-Agent
}

// Client is the panel's way out to the servers the admin names.
type Client struct {
	allowed func(netip.Addr) bool
	agent   string
	client  *http.Client
}

// New builds the client on Transport: every address checked as it is dialled, every redirect
// judged again.
func New(o Options) *Client {
	c := &Client{allowed: o.Allowed, agent: o.Agent}
	if c.allowed == nil {
		c.allowed = PublicAddr
	}
	timeout := cmp.Or(o.Timeout, DefaultTimeout)
	t := Transport(c.policy, min(dialTimeout, timeout))
	t.TLSClientConfig = o.TLS
	c.client = &http.Client{Timeout: timeout, CheckRedirect: c.checkRedirect, Transport: t}
	return c
}

// policy is the client's allowed as a Policy.
func (c *Client) policy(a netip.Addr) error {
	if !c.allowed(a) {
		return ErrBlocked
	}
	return nil
}

// HostAllowed says whether host may be downloaded from: an address the policy allows, or a
// name that may lead to one. Where a name leads is judged when it is dialled.
func (c *Client) HostAllowed(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return c.allowed(a)
	}
	return netaddr.PublicHost(host)
}

// CheckURL judges an address before it is saved: https with a host, no credentials (the page
// shows the address whole), a port that exists, a host that is no local one.
func (c *Client) CheckURL(raw string) error {
	if len(raw) > MaxURL {
		return ErrURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ErrURL
	}
	if u.Scheme != "https" {
		return ErrURLScheme
	}
	if u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return ErrURL
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return ErrURL
		}
	}
	if !c.HostAllowed(u.Hostname()) {
		return ErrURLLocal
	}
	return nil
}

// checkRedirect follows at most maxRedirects redirects, to https alone and never to a host
// that is no public one; what is downloaded may move to another host (a CDN, GitHub's
// release files).
func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("%w: more than %d", ErrRedirect, maxRedirects)
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%w: to %s", ErrRedirect, req.URL.Scheme)
	}
	if !c.HostAllowed(req.URL.Hostname()) {
		return fmt.Errorf("%w: %s", ErrBlocked, req.URL.Hostname())
	}
	return nil
}

// HeadSize sends an HTTP HEAD request to rawURL and returns its Content-Length in bytes.
// It checks rawURL with CheckURL and follows safe https redirects only.
func (c *Client) HeadSize(ctx context.Context, rawURL string) (int64, error) {
	if err := c.CheckURL(rawURL); err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", c.agent)
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, &StatusError{Code: resp.StatusCode, Status: resp.Status}
	}
	if resp.ContentLength < 0 {
		return 0, errors.New("safefetch: unknown content length")
	}
	return resp.ContentLength, nil
}

// Fetch downloads rawURL into w: at most limit bytes as they come out of any compression.
// status is the answer's, 0 when there was none; the error is a *StatusError, ErrTooBig, or
// what broke the download (ErrBlocked and ErrRedirect among its causes).
func (c *Client) Fetch(ctx context.Context, rawURL, accept string, limit int64, w io.Writer) (status int, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", c.agent)
	req.Header.Set("Accept", accept)
	resp, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, &StatusError{Code: resp.StatusCode, Status: resp.Status}
	}
	if resp.ContentLength > limit {
		return resp.StatusCode, ErrTooBig
	}
	// One byte past the limit tells a body that is too long from one that is just as long.
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp.StatusCode, err
	}
	if n > limit {
		return resp.StatusCode, ErrTooBig
	}
	return resp.StatusCode, nil
}
