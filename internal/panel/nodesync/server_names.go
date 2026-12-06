package nodesync

import (
	"cmp"
	"context"
	"crypto/x509"
	"encoding/pem"
	"slices"
	"strings"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// addresses are the places the panel sends the clients of each inbound to besides its
// template's: its addresses for clients (inbound_hosts) and the groups' own (group_hosts),
// by inbound.
type addresses struct {
	hosts  map[int64][]db.InboundHost
	groups map[int64][]domain.GroupAddress
}

// loadAddresses reads the addresses of the inbounds ins on q.
func loadAddresses(ctx context.Context, q *db.Queries, ins []db.Inbound) (addresses, error) {
	a := addresses{hosts: map[int64][]db.InboundHost{}, groups: map[int64][]domain.GroupAddress{}}
	ids := make([]int64, len(ins))
	for i, in := range ins {
		ids[i] = in.ID
	}
	rows, err := q.ListHostsOfInbounds(ctx, ids)
	if err != nil {
		return a, err
	}
	for _, h := range rows {
		a.hosts[h.InboundID] = append(a.hosts[h.InboundID], h)
	}
	byGroup, err := domain.LoadGroupAddresses(ctx, q)
	if err != nil {
		return a, err
	}
	for _, list := range byGroup {
		for _, g := range list {
			a.groups[g.InboundID] = append(a.groups[g.InboundID], g)
		}
	}
	return a, nil
}

// serverNames are the TLS names the panel gives the clients of inbound in, its template t
// (nodeapi.Inbound.ServerNames); endpoint is the name the clients of its node get, the
// node's domain or, on the panel's own node, the panel's. nil leaves the node answering any
// name: not VLESS, Trojan or AnyTLS on a certificate, a template with server-names of its
// own, an address behind a CDN or another server, whose name is what that server's settings
// ask for and nothing the panel knows (as for the router, sniRouter), or a client who gets
// no name at all.
func (a addresses) serverNames(t proto.Template, in db.Inbound, endpoint string) []string {
	switch t.Type() {
	case "vless", "trojan", "anytls":
	default:
		return nil
	}
	_, own := t["server-names"]
	ext := t.Ext()
	if !t.NodeCert() || proto.Reality(t) || own || ext.CDN != nil || ext.Client.Server != "" {
		return nil
	}
	// What an address with no name of its own gets: the node's, else a name of the
	// inbound's own certificate (the subscription's choice, build.Proxies).
	fallback := cmp.Or(endpoint, concreteName(in.CertPem))
	first := cmp.Or(ext.Client.SNI, fallback)
	if first == "" {
		return nil
	}
	names := []string{first, fallback}
	for _, h := range a.hosts[in.ID] {
		if h.Cdn || h.Address != "" || slices.ContainsFunc(h.Addresses, func(s string) bool { return s != "" }) {
			return nil
		}
		// The default host is the template's (first above); another one without a name of its
		// own gives the fallback.
		if h.Position != 0 && h.Sni == "" && fallback == "" {
			return nil
		}
		names = append(names, h.Sni)
		names = append(names, h.Snis...)
	}
	for _, g := range a.groups[in.ID] {
		if g.CDN || g.Address != "" {
			return nil
		}
		names = append(names, g.SNI)
	}
	return proto.ServerNames(names)
}

// concreteName is the first name of the certificate in certPEM that is not a wildcard; ""
// for none or no certificate.
func concreteName(certPEM string) string {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil {
		return ""
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	for _, n := range c.DNSNames {
		if !strings.HasPrefix(n, "*") {
			return n
		}
	}
	return ""
}
