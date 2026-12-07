package singbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"

	"mikan/internal/netaddr"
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

func cachedList(ctx context.Context, src string, ttl time.Duration) ([]string, error) {
	listCache.Lock()
	e, ok := listCache.m[src]
	listCache.Unlock()
	if !ok || time.Since(e.at) >= e.ttl(ttl) {
		seen := e.at
		payload, err := fetchList(ctx, src)
		listCache.Lock()
		cur, ok := listCache.m[src]
		if err != nil && ok && !cur.at.Equal(seen) {
			e = cur // a fetch that ended while ours ran stands: a failure does not undo it
		} else {
			if err != nil && ok {
				payload = cur.payload
			}
			e = listEntry{payload: payload, err: err, at: time.Now()}
			listCache.m[src] = e
		}
		listCache.Unlock()
	}
	if e.payload != nil {
		return e.payload, nil
	}
	return nil, e.err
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

var listCache = struct {
	sync.Mutex
	m map[string]listEntry
}{m: map[string]listEntry{}}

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

// listAddressOK says whether a rule list may be fetched from a: a public address. Tests that
// serve lists from loopback replace it.
var listAddressOK = netaddr.IsPublic

// publicDial refuses a connection to an address that is not public, as it is dialled: the
// name was resolved by then, so a name or a redirect that leads into this server or its
// network (loopback, a private range, the cloud's metadata address) is caught too.
var publicDial = (&net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	if a, err := netip.ParseAddr(host); err != nil || !listAddressOK(a.Unmap()) {
		return errListAddress
	}
	return nil
}}).DialContext

var guardedLists = &http.Client{CheckRedirect: listRedirect, Transport: &http.Transport{
	DialContext: publicDial, ForceAttemptHTTP2: true, MaxIdleConns: 8, IdleConnTimeout: 30 * time.Second,
	TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 10 * time.Second,
}}

var proxiedLists = &http.Client{CheckRedirect: listRedirect}

// listClient is the client that fetches req, a rule list the admin named. The panel itself
// makes the request, so it must not be led inside: the connection goes to public addresses
// only. Behind a proxy of the environment the proxy makes the connection, and what it may
// reach is its own to say.
func listClient(req *http.Request) *http.Client {
	if p, err := http.ProxyFromEnvironment(req); err == nil && p != nil {
		return proxiedLists
	}
	return guardedLists
}

func fetchList(ctx context.Context, src string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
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
