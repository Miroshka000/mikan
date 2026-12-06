package node

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/nodeapi"
)

// The names of the routing's external proxies and of its groups' test URLs passed the panel's
// checks as text, and the panel looked them up when they were saved; where a name leads is up
// to its DNS. The node looks them up again before it takes a state, and one that leads to a
// private address (the node's own network) fails closed. That look is not the last word: a
// name may lead elsewhere a minute later, and the connections themselves are guarded when they
// are made (guardedWay).

const (
	lookupTime     = 4 * time.Second // the whole look: a resolver that does not answer must not hold a state back long
	lookupParallel = 8
	maxLookups     = 256 // more than the panel's external proxies and groups together
)

// lookupRouting looks the state's names up, before the apply and outside e.mu: DNS may take
// seconds. It returns the names that led to a private address with any of their answers; a
// name that does not resolve is not listed, as the proxy cannot reach it either.
func (e *Engine) lookupRouting(st nodeapi.DesiredState) map[string]bool {
	if e.allowPrivate || len(st.RoutingRules) == 0 {
		return nil
	}
	resolve := e.resolve
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	return lookupPrivate(context.Background(), routingHosts(st), resolve)
}

// routingHosts are the names (not addresses) the state's external proxies dial and its
// groups test with.
func routingHosts(st nodeapi.DesiredState) []string {
	var out []string
	add := func(h string) {
		if _, err := netip.ParseAddr(h); h == "" || err == nil || slices.Contains(out, h) || len(out) >= maxLookups {
			return
		}
		out = append(out, h)
	}
	for _, x := range st.ExtOutbounds {
		add(nodeapi.NormalizeExt(x).Server)
	}
	for _, g := range st.ProxyGroups {
		if u, ok := nodeapi.CanonTestURL(g.TestURL); ok {
			add(testHost(u))
		}
	}
	return out
}

// lookupPrivate resolves hosts, a few at a time, and lists those with a private answer.
func lookupPrivate(ctx context.Context, hosts []string, resolve func(context.Context, string) ([]netip.Addr, error)) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, lookupTime)
	defer cancel()
	out := map[string]bool{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, lookupParallel)
	for _, h := range hosts {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			addrs, err := resolve(ctx, h)
			if err != nil || !slices.ContainsFunc(addrs, func(a netip.Addr) bool { return !netaddr.IsPublic(a) }) {
				return
			}
			mu.Lock()
			out[h] = true
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}
