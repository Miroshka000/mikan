package nodesync

import (
	"context"
	"slices"
	"strings"

	"mikan/internal/panel/store/db"
)

// ownNames are the names of the panel's own node beyond a domain of its own, which it has
// none of: the panel's domain, which its clients are given, and the subscription domain the
// panel serves itself (mikan-sub serves the other kind elsewhere). A remote node has its own
// domain alone.
func (s *Syncer) ownNames(ctx context.Context) ([]string, error) {
	if !s.local {
		return nil, nil
	}
	a, err := s.m.set.Address(ctx)
	if err != nil {
		return nil, err
	}
	if a.SubExternal {
		return []string{a.Domain}, nil
	}
	return []string{a.Domain, a.SubDomain}, nil
}

// endpointName is the TLS name the subscriptions give the clients of node n: its domain, the
// panel's on the panel's own node; "" when it has none.
func (s *Syncer) endpointName(ctx context.Context, n db.Node) (string, error) {
	if !s.local {
		return n.Domain, nil
	}
	a, err := s.m.set.Address(ctx)
	return a.Domain, err
}

// frontStub are the names the node's front page takes behind its router: the node's names no
// inbound asks for, and a ClientHello with no name when the node has none and no inbound
// behind a CDN takes that one. A node with a name answers the nameless hello as a stranger's:
// the page's certificate would name the domain to whoever scans the address.
func frontStub(names []string, taken map[string]bool, cdn bool) []string {
	var stub []string
	named := false
	for _, n := range names {
		n = strings.ToLower(strings.TrimSuffix(n, "."))
		if n == "" {
			continue
		}
		named = true
		if !taken[n] && !slices.Contains(stub, n) {
			stub = append(stub, n)
		}
	}
	if !named && !cdn {
		stub = append(stub, "")
	}
	return stub
}
