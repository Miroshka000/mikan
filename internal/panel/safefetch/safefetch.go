// Package safefetch downloads what the panel takes from addresses the admin gives: the
// ingress lists of the filters, the geo bases of the routing. https from public addresses
// alone, every address checked as it is dialled and every redirect judged again, no proxy,
// the answer bounded in time and size. Only the panel downloads them: the nodes never reach
// out for them.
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
// them (an address wrapped in NAT64 or mapped to IPv6 as the one inside).
func PublicAddr(a netip.Addr) bool { return a.Zone() == "" && netaddr.IsPublic(a) }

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

// New builds the client: no proxy (a proxy would be dialled instead of the server, past the
// check), every address checked as it is dialled, every redirect judged again, a connection
// each time so that each download is judged on its own.
func New(o Options) *Client {
	c := &Client{allowed: o.Allowed, agent: o.Agent}
	if c.allowed == nil {
		c.allowed = PublicAddr
	}
	timeout := cmp.Or(o.Timeout, DefaultTimeout)
	c.client = &http.Client{
		Timeout:       timeout,
		CheckRedirect: c.checkRedirect,
		Transport: &http.Transport{
			Proxy:                  nil,
			DialContext:            (&net.Dialer{Timeout: min(dialTimeout, timeout), Control: c.control}).DialContext,
			TLSClientConfig:        o.TLS,
			TLSHandshakeTimeout:    min(dialTimeout, timeout),
			ResponseHeaderTimeout:  timeout,
			MaxResponseHeaderBytes: maxHeaderBytes,
			DisableKeepAlives:      true,
		},
	}
	return c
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

// control runs on the address a connection is about to be made to, after the name was looked
// up: DNS cannot answer a public address to a check and a private one to the connection.
func (c *Client) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if a, err := netip.ParseAddr(host); err != nil || !c.allowed(a) {
		return fmt.Errorf("%w: %s", ErrBlocked, host)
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
