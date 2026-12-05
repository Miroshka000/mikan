package filters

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

// Limits of a download: a list's server that is slow, talks on or sends a bomb must not hold
// the worker or fill the memory.
const (
	fetchTimeout   = 20 * time.Second // the whole download: connecting, the answer, the body
	dialTimeout    = 10 * time.Second
	maxListBody    = 2 << 20
	maxRedirects   = 3
	maxHeaderBytes = 64 << 10
	maxListURL     = 2048
)

// What is wrong with an address the admin gives for a list. The API words each of them.
var (
	ErrListURL       = errors.New("filters: the address is not a URL with a host")
	ErrListURLScheme = errors.New("filters: the address is not https")
	ErrListURLLocal  = errors.New("filters: the address is not a public one")
)

var (
	errBlockedAddress = errors.New("an address lists are not downloaded from")
	errBadRedirect    = errors.New("a redirect lists are not downloaded through")
)

// publicAddr is where the panel downloads lists from: public addresses alone, as netaddr
// judges them (an address wrapped in NAT64 or mapped to IPv6 as the one inside).
func publicAddr(a netip.Addr) bool { return a.Zone() == "" && netaddr.IsPublic(a) }

type fetchOptions struct {
	allowed func(netip.Addr) bool // nil: publicAddr; tests let httptest's 127.0.0.1 in
	tls     *tls.Config           // nil: the system's roots
	timeout time.Duration         // 0: fetchTimeout
	agent   string                // the User-Agent
}

// fetcher is the panel's way out to the lists' servers. Only the panel downloads them: the
// nodes never reach out for a list.
type fetcher struct {
	allowed func(netip.Addr) bool
	agent   string
	client  *http.Client
}

// newFetcher builds the client: no proxy (a proxy would be dialled instead of the list's
// server, past the check), every address checked as it is dialled, every redirect judged
// again, a connection each time so that each download is judged on its own.
func newFetcher(o fetchOptions) *fetcher {
	f := &fetcher{allowed: o.allowed, agent: o.agent}
	if f.allowed == nil {
		f.allowed = publicAddr
	}
	timeout := cmp.Or(o.timeout, fetchTimeout)
	f.client = &http.Client{
		Timeout:       timeout,
		CheckRedirect: f.checkRedirect,
		Transport: &http.Transport{
			Proxy:                  nil,
			DialContext:            (&net.Dialer{Timeout: min(dialTimeout, timeout), Control: f.control}).DialContext,
			TLSClientConfig:        o.tls,
			TLSHandshakeTimeout:    min(dialTimeout, timeout),
			ResponseHeaderTimeout:  timeout,
			MaxResponseHeaderBytes: maxHeaderBytes,
			DisableKeepAlives:      true,
		},
	}
	return f
}

// hostAllowed says whether a list may be downloaded from host: an address the policy allows,
// or a name that may lead to one. Where a name leads is judged when it is dialled.
func (f *fetcher) hostAllowed(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return f.allowed(a)
	}
	return netaddr.PublicHost(host)
}

// checkURL judges an address before it is saved: https with a host, no credentials (the page
// shows the address whole), a port that exists, a host that is no local one.
func (f *fetcher) checkURL(raw string) error {
	if len(raw) > maxListURL {
		return ErrListURL
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ErrListURL
	}
	if u.Scheme != "https" {
		return ErrListURLScheme
	}
	if u.Hostname() == "" || u.Opaque != "" || u.User != nil || u.Fragment != "" {
		return ErrListURL
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return ErrListURL
		}
	}
	if !f.hostAllowed(u.Hostname()) {
		return ErrListURLLocal
	}
	return nil
}

// control runs on the address a connection is about to be made to, after the name was looked
// up: DNS cannot answer a public address to a check and a private one to the connection.
func (f *fetcher) control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if a, err := netip.ParseAddr(host); err != nil || !f.allowed(a) {
		return fmt.Errorf("%w: %s", errBlockedAddress, host)
	}
	return nil
}

// checkRedirect follows at most maxRedirects redirects, to https alone and never to a host
// that is no public one; a list may move to another host (a CDN, GitHub's raw files).
func (f *fetcher) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > maxRedirects {
		return fmt.Errorf("%w: more than %d", errBadRedirect, maxRedirects)
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%w: to %s", errBadRedirect, req.URL.Scheme)
	}
	if !f.hostAllowed(req.URL.Hostname()) {
		return fmt.Errorf("%w: %s", errBlockedAddress, req.URL.Hostname())
	}
	return nil
}

// get downloads a list: its body, the status of the answer (0 when there was none) and, when
// the download is not taken, a *listError that says why.
func (f *fetcher) get(ctx context.Context, rawURL string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, 0, &listError{code: FailNetwork, err: err}
	}
	req.Header.Set("User-Agent", f.agent)
	req.Header.Set("Accept", "text/plain, */*;q=0.5")
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, 0, &listError{code: netFailure(err), err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, &listError{code: FailStatus, err: errors.New(resp.Status)}
	}
	if resp.ContentLength > maxListBody {
		return nil, resp.StatusCode, &listError{code: FailTooBig}
	}
	// One byte past the limit tells a body that is too long from one that is just as long.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxListBody+1))
	if err != nil {
		return nil, resp.StatusCode, &listError{code: netFailure(err), err: err}
	}
	if len(body) > maxListBody {
		return nil, resp.StatusCode, &listError{code: FailTooBig}
	}
	return body, resp.StatusCode, nil
}

// netFailure is the code for a download that broke before an answer was read whole.
func netFailure(err error) string {
	var dns *net.DNSError
	var verify *tls.CertificateVerificationError
	var record tls.RecordHeaderError
	var alert tls.AlertError
	var timeout net.Error
	switch {
	case errors.Is(err, errBlockedAddress):
		return FailBlocked
	case errors.Is(err, errBadRedirect):
		return FailRedirect
	case errors.As(err, &dns):
		return FailDNS
	case errors.As(err, &verify), errors.As(err, &record), errors.As(err, &alert):
		return FailTLS
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return FailTimeout
	case errors.Is(err, syscall.ECONNREFUSED):
		return FailRefused
	}
	return FailNetwork
}
