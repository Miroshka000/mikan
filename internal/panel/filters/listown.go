package filters

import (
	"context"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/internal/hostname"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The panel's and its nodes' own addresses are never refused because of a list (Merge): a list
// must not cut the nodes off from the panel's checks or a cascade's entry from its exit. The
// admin gives them as IPs or as names. The nodes' snapshot reads in one transaction under a
// lock every node waits on, so it never waits on DNS: the worker looks the names up
// (refreshNames) and keeps what they led to in ingress_list_names, and the snapshot reads that.

const (
	// nameLookupWait bounds the lookups of one pass together: a resolver that does not answer
	// must not hold up the downloads that follow them.
	nameLookupWait = 10 * time.Second
	// nameLookups bounds the lookups under way at once.
	nameLookups = 4
	// maxNameAddrs bounds the addresses a name keeps: the panel's or a node's name leads to a
	// few, and every one of them is let past the lists.
	maxNameAddrs = 16
)

// ownHosts are the panel's address and its nodes' as the database has them, IPs or names.
func ownHosts(ctx context.Context, q *db.Queries) ([]string, error) {
	host, err := settings.New(q).String(ctx, settings.KeyPublicHost)
	if err != nil {
		return nil, err
	}
	nodes, err := q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	hosts := []string{host}
	for _, n := range nodes {
		hosts = append(hosts, n.PublicHost)
		if h, _, err := net.SplitHostPort(n.Address); err == nil {
			hosts = append(hosts, h)
		}
	}
	for i, h := range hosts {
		hosts[i] = strings.Trim(strings.TrimSpace(h), "[]")
	}
	return hosts, nil
}

// nameOf is the name a host is looked up and kept by: the host in lower case, as DNS takes no
// heed of case; "" for an IP or anything else that is no name.
func nameOf(host string) string {
	if !hostname.Name(host) {
		return ""
	}
	return strings.ToLower(host)
}

// namesOf are the names among hosts, each once, in order.
func namesOf(hosts []string) []string {
	var names []string
	for _, h := range hosts {
		if n := nameOf(h); n != "" {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// ownAddrs are the panel's and its nodes' addresses as networks of one address: the IPs as they
// are, the names as the worker last looked them up. A name it has not looked up yet spares
// nothing until it has; a name no longer in use spares nothing, even before it is forgotten.
func ownAddrs(ctx context.Context, q *db.Queries) ([]netip.Prefix, error) {
	hosts, err := ownHosts(ctx, q)
	if err != nil {
		return nil, err
	}
	looked, err := q.ListIngressListNames(ctx)
	if err != nil {
		return nil, err
	}
	inUse := namesOf(hosts)
	addrs := slices.DeleteFunc(hosts, func(h string) bool { return nameOf(h) != "" })
	for _, r := range looked {
		if _, ok := slices.BinarySearch(inUse, r.Name); ok {
			addrs = append(addrs, r.Addr)
		}
	}
	var out []netip.Prefix
	for _, s := range addrs {
		a, err := netip.ParseAddr(s)
		if err != nil || a.Zone() != "" {
			continue
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return slices.Compact(out), nil
}

// refreshNames looks the names among the panel's and its nodes' addresses up while any list is
// on, and keeps what they lead to; the nodes hear of a change. A name that does not resolve now
// keeps what it led to before, one no longer in use is forgotten.
func (l *Lists) refreshNames(ctx context.Context) {
	if err := l.lookUpNames(ctx); err != nil && ctx.Err() == nil {
		l.log.Error("ingress lists: the names of the panel and its nodes", "err", err)
	}
}

func (l *Lists) lookUpNames(ctx context.Context) error {
	on, err := l.st.Q.AnyIngressListEnabled(ctx)
	if err != nil || !on {
		return err
	}
	hosts, err := ownHosts(ctx, l.st.Q)
	if err != nil {
		return err
	}
	had, err := l.keptNames(ctx)
	if err != nil {
		return err
	}
	names := namesOf(hosts)
	want := make(map[string][]string, len(names))
	for i, addrs := range l.resolveNames(ctx, names) {
		if len(addrs) == 0 {
			addrs = had[names[i]]
		}
		if len(addrs) > 0 {
			want[names[i]] = addrs
		}
	}
	if maps.EqualFunc(had, want, slices.Equal) {
		return nil
	}
	if err := l.keepNames(ctx, want); err != nil {
		return err
	}
	l.changed()
	return nil
}

// resolveNames looks the names up, nameLookups at a time and nameLookupWait for them all: what
// each one leads to (nameAddrs), nothing for one that did not resolve.
func (l *Lists) resolveNames(ctx context.Context, names []string) [][]string {
	ctx, cancel := context.WithTimeout(ctx, nameLookupWait)
	defer cancel()
	out := make([][]string, len(names))
	slots := make(chan struct{}, nameLookups)
	var wg sync.WaitGroup
	for i, name := range names {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			addrs, err := l.resolve(ctx, name)
			if err != nil {
				l.log.Debug("ingress lists: a name does not resolve, what it led to stays", "name", name, "err", err)
				return
			}
			out[i] = nameAddrs(addrs)
		})
	}
	wg.Wait()
	return out
}

// nameAddrs is what is kept of a name's addresses: an IPv4 one mapped to IPv6 as itself, in
// order, each once, maxNameAddrs at most.
func nameAddrs(addrs []netip.Addr) []string {
	var keep []netip.Addr
	for _, a := range addrs {
		if a = a.Unmap(); a.IsValid() && a.Zone() == "" {
			keep = append(keep, a)
		}
	}
	slices.SortFunc(keep, netip.Addr.Compare)
	keep = slices.Compact(keep)
	out := make([]string, 0, min(len(keep), maxNameAddrs))
	for _, a := range keep[:min(len(keep), maxNameAddrs)] {
		out = append(out, a.String())
	}
	return out
}

// keptNames is what each name led to when it was last looked up, in nameAddrs's order.
func (l *Lists) keptNames(ctx context.Context) (map[string][]string, error) {
	rows, err := l.st.Q.ListIngressListNames(ctx)
	if err != nil {
		return nil, err
	}
	addrs := map[string][]netip.Addr{}
	for _, r := range rows {
		if a, err := netip.ParseAddr(r.Addr); err == nil {
			addrs[r.Name] = append(addrs[r.Name], a)
		}
	}
	kept := make(map[string][]string, len(addrs))
	for name, a := range addrs {
		kept[name] = nameAddrs(a)
	}
	return kept, nil
}

// keepNames keeps names, each with the addresses it leads to, in place of all kept before.
func (l *Lists) keepNames(ctx context.Context, names map[string][]string) error {
	var p db.AddIngressListNamesParams
	for name, addrs := range names {
		for _, a := range addrs {
			p.Names = append(p.Names, name)
			p.Addrs = append(p.Addrs, a)
		}
	}
	return l.st.TxRC(ctx, func(q *db.Queries) error {
		if err := q.ClearIngressListNames(ctx); err != nil {
			return err
		}
		return q.AddIngressListNames(ctx, p)
	})
}
