package singbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"
	"golang.org/x/sync/singleflight"

	"mikan/internal/netaddr"
	"mikan/internal/sub/memo"
	"mikan/internal/sub/routing"
)

// singboxList is the payload of a Clash rule list, fetched again ttl later (listTTLOf): the
// panel's lists are pinned to a commit, but an own profile's list may follow a branch. A
// failure is tried again a few minutes later, and meanwhile the payload fetched last stays.
var singboxList = cachedList

const (
	listTTL    = 24 * time.Hour // a list of no interval
	listMinTTL = time.Hour
	listMaxTTL = 7 * 24 * time.Hour
	listRetry  = 5 * time.Minute
)

// listTTLOf is how long the list at src lives: the interval its rule-provider gives, within
// an hour and a week (a shorter one fetches for every profile; a longer one keeps a list
// that follows a branch stale), and a day for one of none. Of providers that share the
// address the shortest wins: each asks for the list to be that fresh.
func listTTLOf(lists map[string]routing.Provider, src string) time.Duration {
	ttl := time.Duration(0)
	for _, p := range lists {
		if p.URL != src {
			continue
		}
		d := listTTL
		if p.Interval > 0 {
			d = min(max(time.Duration(p.Interval)*time.Second, listMinTTL), listMaxTTL)
		}
		if ttl == 0 || d < ttl {
			ttl = d
		}
	}
	if ttl == 0 {
		return listTTL
	}
	return ttl
}

// cachedList is singboxList. The requests that find a list stale while it is fetched wait
// for that one download (listFetches) instead of making their own: a list that runs out is
// asked for by every sing-box app's fetch at once.
func cachedList(ctx context.Context, src string, ttl time.Duration) ([]string, error) {
	e, ok := listCache.Get(src)
	if ok && time.Since(e.at) < e.ttl(ttl) {
		return e.result()
	}
	// The download is the waiters' as much as this request's: a request that goes away does
	// not cancel it for them (fetchList bounds it in time).
	payload, err, _ := listFetches.Do(src, func() (any, error) {
		return refreshList(context.WithoutCancel(ctx), src, e.at).result()
	})
	if err != nil {
		return nil, err
	}
	return payload.([]string), nil
}

// refreshList fetches the list at src and keeps what came of it; seen is when the entry the
// fetch was made for was fetched. A failure keeps the payload fetched last, and does not undo
// a fetch that ended while this one ran.
func refreshList(ctx context.Context, src string, seen time.Time) listEntry {
	payload, err := fetchList(ctx, src)
	cur, ok := listCache.Peek(src)
	if err != nil && ok && !cur.at.Equal(seen) {
		return cur
	}
	if err != nil && ok {
		payload = cur.payload
	}
	e := listEntry{payload: payload, err: err, at: time.Now()}
	listCache.Add(src, e)
	return e
}

// listEntry is the payload fetched last and the error of the last fetch, if it failed.
type listEntry struct {
	payload []string
	err     error
	at      time.Time
}

// ttl is how long e lives: listRetry after a failure, else fresh.
func (e listEntry) ttl(fresh time.Duration) time.Duration {
	if e.err != nil {
		return listRetry
	}
	return fresh
}

// result is the payload of e, or the error of its fetch when none was ever fetched.
func (e listEntry) result() ([]string, error) {
	if e.payload != nil {
		return e.payload, nil
	}
	return nil, e.err
}

// listCache keeps listsKept lists by their address: the settings' and those of every own
// profile, with room for the ones the admin has dropped since, which go first.
var listCache = memo.New[string, listEntry](listsKept)

const listsKept = 128

// listFetches makes one download of a list at a time.
var listFetches singleflight.Group

// errListAddress: a list's link led to an address that is not a public one.
var errListAddress = errors.New("a rule list is fetched from public addresses only")

// listRedirect lets a list's link move a few times, over https alone: the saved link was
// checked to be https, and a redirect must not take the request off it.
func listRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 || req.URL.Scheme != "https" {
		return http.ErrUseLastResponse
	}
	return nil
}

// listAddressOK says whether a rule list may be fetched from a: a public address that is no
// cloud's metadata service (Azure's and Oracle's sit among public addresses). Tests that
// serve lists from loopback replace it.
var listAddressOK = func(a netip.Addr) bool { return netaddr.IsPublic(a) && !netaddr.Metadata(a) }

// publicDial refuses a connection to an address that is not public, as it is dialled: the
// name was resolved by then, so a name or a redirect that leads into this server or its
// network (loopback, a private range, the cloud's metadata address) is caught too.
var publicDial = (&net.Dialer{Timeout: listTimeout, Control: func(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return errListAddress
	}
	return checkListAddress(a)
}}).DialContext

// checkListAddress refuses an address a list may not be fetched from (listAddressOK).
func checkListAddress(a netip.Addr) error {
	if !listAddressOK(a.Unmap()) {
		return errListAddress
	}
	return nil
}

// listTimeout bounds each step of a list's download: the connection, the TLS handshake, the
// answer's headers, and the whole download (fetchList).
const listTimeout = 10 * time.Second

var guardedLists = &http.Client{CheckRedirect: listRedirect, Transport: &http.Transport{
	DialContext: publicDial, ForceAttemptHTTP2: true, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second,
	TLSHandshakeTimeout: listTimeout, ResponseHeaderTimeout: listTimeout,
}}

// listProxy is the proxy of the environment (HTTPS_PROXY, HTTP_PROXY, NO_PROXY) a list's
// request goes through, nil for none. Tests replace it.
var listProxy = http.ProxyFromEnvironment

// proxiedLists fetches through the proxy of the environment, which makes the connection: the
// address a list's host leads to is checked before the proxy is asked for it, the host of
// every redirect's request too (publicHost).
var proxiedLists = &http.Client{CheckRedirect: listRedirect, Transport: &http.Transport{
	Proxy: func(r *http.Request) (*url.URL, error) {
		if err := publicHost(r.Context(), r.URL.Hostname()); err != nil {
			return nil, err
		}
		return listProxy(r)
	},
	DialContext: (&net.Dialer{Timeout: listTimeout}).DialContext, ForceAttemptHTTP2: true, MaxIdleConns: 8,
	IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: listTimeout, ResponseHeaderTimeout: listTimeout,
}}

// publicHost refuses a list's host that is no public address, or a name that resolves here
// to one that is not. The proxy resolves the name again, and what it reaches past that is its
// own to say; a name that leads inside is not asked of it at all.
func publicHost(ctx context.Context, host string) error {
	if a, err := netip.ParseAddr(host); err == nil {
		return checkListAddress(a)
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if err := checkListAddress(a); err != nil {
			return err
		}
	}
	return nil
}

// listClient is the client that fetches req, a rule list the admin named. The panel itself
// makes the request, so it must not be led inside: the connection goes to public addresses
// only (guardedLists), or behind a proxy of the environment the address of the host
// (proxiedLists).
func listClient(req *http.Request) *http.Client {
	if p, err := listProxy(req); err == nil && p != nil {
		return proxiedLists
	}
	return guardedLists
}

// fetchList downloads the list at src, in listTimeout at most, and reads it (parseList).
func fetchList(ctx context.Context, src string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, listTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	resp, err := listClient(req).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", src, resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	return parseList(raw), nil
}

// parseList reads a Clash rule list: YAML with a payload, or a line per entry. A payload of
// nothing (`payload: []`, `payload:`) is an empty list, not a line "payload: []".
func parseList(raw []byte) []string {
	var doc struct {
		Payload yaml.Node `yaml:"payload"`
	}
	if yaml.Unmarshal(raw, &doc) == nil && doc.Payload.Kind != 0 {
		var payload []string
		if doc.Payload.Decode(&payload) == nil {
			return payload
		}
	}
	var out []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}
