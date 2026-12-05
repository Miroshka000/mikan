package filters

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// What the ingress lists do, by the ingress filter's settings (Ingress.ListsState).
const (
	// ListsApplied: the nodes refuse the enabled lists' networks with the deny list.
	ListsApplied = "applied"
	// ListsIngressOff: the ingress filter is off; the lists wait for it.
	ListsIngressOff = "ingress_off"
	// ListsAllowList: the filter lets its networks alone in, which already keeps every
	// stranger out; the lists are not applied, or their scanners would be let in.
	ListsAllowList = "allow_list"
)

func (in Ingress) ListsState() string {
	switch {
	case !in.Enabled:
		return ListsIngressOff
	case in.Allow:
		return ListsAllowList
	}
	return ListsApplied
}

// ListsCache keeps the ingress lists' networks between the nodes' snapshots (nodesync): a list
// is read and parsed again only when its download changed, and the deny list is merged again
// only when anything that goes into it changed. Fifty thousand networks would cost every
// snapshot, which is read again after any change of a user, if they were read each time. The
// snapshots are read one at a time, and so is the cache used.
type ListsCache struct {
	lists  map[int64]cachedList
	key    string   // what the last merge was made of
	merged []string // and what it gave; never changed in place, the snapshots share it
}

type cachedList struct {
	sum  string // the download's SHA-256, as ingress_lists has it
	nets netSet
}

func NewListsCache() *ListsCache { return &ListsCache{lists: map[int64]cachedList{}} }

// Merge sets c.Ingress.Merged: the admin's own networks as they are, and the enabled lists'
// with the panel's and its nodes' addresses cut out of them, all merged. Nothing is merged
// while the lists are not applied (Ingress.ListsState) or none has a good download. q reads
// in the snapshot's transaction.
func (k *ListsCache) Merge(ctx context.Context, q *db.Queries, c *Config) error {
	if c.Ingress.ListsState() != ListsApplied {
		k.forget()
		return nil
	}
	rows, err := q.ListAppliedIngressLists(ctx)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		k.forget()
		return nil
	}
	own, err := ownAddrs(ctx, q)
	if err != nil {
		return err
	}
	if key := mergeKey(rows, own, c.Ingress.Networks); key != k.key {
		lists, err := k.read(ctx, q, rows)
		if err != nil {
			return err
		}
		manual := make([]netip.Prefix, 0, len(c.Ingress.Networks))
		for _, n := range c.Ingress.Networks {
			if p, ok := nodeapi.CanonNetwork(n); ok {
				manual = append(manual, p)
			}
		}
		k.key, k.merged = key, prefixStrings(lists.minus(newNetSet(own)).union(newNetSet(manual)).prefixes())
	}
	c.Ingress.Merged = k.merged
	return nil
}

func (k *ListsCache) forget() {
	clear(k.lists)
	k.key, k.merged = "", nil
}

// read gives the lists' networks together, each read from the database only when its download
// changed since the last time; the lists no longer in force are forgotten.
func (k *ListsCache) read(ctx context.Context, q *db.Queries, rows []db.ListAppliedIngressListsRow) (netSet, error) {
	var all netSet
	inForce := make(map[int64]bool, len(rows))
	for _, r := range rows {
		inForce[r.ID] = true
		c, ok := k.lists[r.ID]
		if !ok || c.sum != r.Sha256 {
			text, err := q.GetIngressListNetworks(ctx, r.ID)
			if errors.Is(err, sql.ErrNoRows) {
				// The hash and the networks are written in one transaction: no networks is no list.
				continue
			}
			if err != nil {
				return netSet{}, err
			}
			c = cachedList{sum: r.Sha256, nets: newNetSet(parseStored(text))}
			k.lists[r.ID] = c
		}
		all.v4 = append(all.v4, c.nets.v4...)
		all.v6 = append(all.v6, c.nets.v6...)
	}
	maps.DeleteFunc(k.lists, func(id int64, _ cachedList) bool { return !inForce[id] })
	return netSet{merge(all.v4), merge(all.v6)}, nil
}

// parseStored reads the networks of a download as digestList wrote them. A line that is no
// network cannot be there; it is passed over rather than stopping every node's state.
func parseStored(text string) []netip.Prefix {
	var out []netip.Prefix
	for line := range strings.SplitSeq(text, "\n") {
		if p, err := netip.ParsePrefix(line); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// ownAddrs are the panel's address and its nodes' as the database has them, as networks of
// one address: a list must not cut the nodes off from the panel's checks or a cascade's entry
// from its exit. Names are not looked up: the snapshot reads in one transaction, and the panel
// keeps its own address (public_host) and its nodes' as IPs, as their hellos give them.
func ownAddrs(ctx context.Context, q *db.Queries) ([]netip.Prefix, error) {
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
	var out []netip.Prefix
	for _, h := range hosts {
		a, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(h), "[]"))
		if err != nil || a.Zone() != "" {
			continue
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	slices.SortFunc(out, func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
	return slices.Compact(out), nil
}

// mergeKey is what a merge is made of: the lists' downloads, the addresses cut out of them and
// the admin's own networks.
func mergeKey(rows []db.ListAppliedIngressListsRow, own []netip.Prefix, manual []string) string {
	h := sha256.New()
	for _, r := range rows {
		h.Write([]byte(strconv.FormatInt(r.ID, 10) + " " + r.Sha256 + "\n"))
	}
	h.Write([]byte{0})
	for _, p := range own {
		h.Write([]byte(p.String() + "\n"))
	}
	h.Write([]byte{0})
	for _, n := range manual {
		h.Write([]byte(n + "\n"))
	}
	return string(h.Sum(nil))
}
