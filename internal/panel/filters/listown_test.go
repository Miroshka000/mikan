package filters

import (
	"context"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"sync"
	"testing"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// The panel's and its nodes' addresses given as names are cut out of the lists too: the worker
// looks the names up and keeps what they lead to, the nodes' snapshot takes that without a
// lookup of its own. A name that stops resolving keeps the addresses it had, one no longer in
// use is not spared, and nothing is looked up while no list is on.
func TestIngressListsSpareNamedHosts(t *testing.T) {
	k := newListsKit(t)
	ctx := context.Background()
	q := k.st.Q
	var (
		mu      sync.Mutex
		asked   []string
		answers = map[string][]netip.Addr{
			"panel.example.com": {netip.MustParseAddr("198.51.100.7"), netip.MustParseAddr("2001:db8::7")},
			"node.example.com":  {netip.MustParseAddr("::ffff:203.0.113.9")},
		}
	)
	answer := func(name string, addrs ...string) {
		mu.Lock()
		defer mu.Unlock()
		answers[name] = nil
		for _, a := range addrs {
			answers[name] = append(answers[name], netip.MustParseAddr(a))
		}
	}
	k.lists.resolve = func(_ context.Context, host string) ([]netip.Addr, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, host)
		if a := answers[host]; len(a) > 0 {
			return a, nil
		}
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	lookedUp := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := slices.Clone(asked)
		asked = nil
		slices.Sort(out)
		return out
	}
	if err := settings.Set(ctx, settings.New(q), settings.KeyPublicHost, "Panel.Example.com"); err != nil {
		t.Fatal(err)
	}
	far, err := q.CreateNode(ctx, db.CreateNodeParams{Name: "far", Address: "node.example.com:31234", PublicHost: "node.example.com", CreatedAt: 1, UpdatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateNode(ctx, db.CreateNodeParams{Name: "near", Address: "203.0.113.20:31234", PublicHost: "203.0.113.20", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}

	k.lists.refreshNames(ctx)
	if got := lookedUp(); len(got) != 0 {
		t.Fatalf("looked up with no list on: %v", got)
	}
	storeList(t, q, "https://lists.example/a", true, "198.51.100.0/24\n203.0.113.0/24\n2001:db8::/32")
	refused := func(addr string) bool {
		t.Helper()
		c := Default()
		c.Ingress = Ingress{Enabled: true}
		if err := NewListsCache().Merge(ctx, q, &c); err != nil {
			t.Fatal(err)
		}
		return mergedSet(t, c.Ingress.Merged).contains(netip.MustParseAddr(addr))
	}
	if !refused("198.51.100.7") || refused("203.0.113.20") {
		t.Fatal("before the names are looked up, the IPs alone are spared")
	}

	k.lists.refreshNames(ctx)
	if got := lookedUp(); !reflect.DeepEqual(got, []string{"node.example.com", "panel.example.com"}) {
		t.Fatalf("looked up: %v", got)
	}
	if k.changed.Load() != 1 {
		t.Fatalf("the nodes were told %d times", k.changed.Load())
	}
	for addr, want := range map[string]bool{
		"198.51.100.7": false, // the panel's name
		"2001:db8::7":  false,
		"203.0.113.9":  false, // the node's name, an IPv4 address mapped to IPv6
		"203.0.113.20": false, // a node's IP
		"198.51.100.8": true,
		"203.0.113.10": true,
		"2001:db8::8":  true,
	} {
		if refused(addr) != want {
			t.Errorf("%s refused: %v, want %v", addr, !want, want)
		}
	}

	// The node's name stops resolving: it keeps what it led to, and the nodes hear nothing new.
	answer("node.example.com")
	k.lists.refreshNames(ctx)
	if k.changed.Load() != 1 || refused("203.0.113.9") {
		t.Fatalf("a name that stopped resolving: told %d, refused %v", k.changed.Load(), refused("203.0.113.9"))
	}
	// The panel's name leads elsewhere: its old address is refused again.
	answer("panel.example.com", "198.51.100.70")
	k.lists.refreshNames(ctx)
	if k.changed.Load() != 2 || !refused("198.51.100.7") || refused("198.51.100.70") || !refused("2001:db8::7") {
		t.Fatalf("a name that moved: told %d", k.changed.Load())
	}
	// The node is given an IP in place of its name: the name is not spared any longer, and the
	// worker forgets it.
	if _, err := q.UpdateNode(ctx, db.UpdateNodeParams{ID: far.ID, Name: far.Name, Address: "203.0.113.30:31234", PublicHost: "203.0.113.30", Enabled: 1, UpdatedAt: 2}); err != nil {
		t.Fatal(err)
	}
	if !refused("203.0.113.9") || refused("203.0.113.30") {
		t.Fatal("a name no longer in use is spared")
	}
	k.lists.refreshNames(ctx)
	rows, err := q.ListIngressListNames(ctx)
	if err != nil || !reflect.DeepEqual(rows, []db.IngressListName{{Name: "panel.example.com", Addr: "198.51.100.70"}}) || k.changed.Load() != 3 {
		t.Fatalf("kept: %+v, %v, told %d", rows, err, k.changed.Load())
	}
	// No name is left in use: nothing is kept.
	if err := settings.Set(ctx, settings.New(q), settings.KeyPublicHost, "198.51.100.70"); err != nil {
		t.Fatal(err)
	}
	k.lists.refreshNames(ctx)
	if rows, err := q.ListIngressListNames(ctx); err != nil || len(rows) != 0 || k.changed.Load() != 4 || refused("198.51.100.70") {
		t.Fatalf("no name in use: %+v, %v, told %d", rows, err, k.changed.Load())
	}
}

// A name keeps maxNameAddrs addresses at most, the same ones each time.
func TestIngressListsNameAddrsBounded(t *testing.T) {
	var many []netip.Addr
	for i := range maxNameAddrs + 4 {
		many = append(many, netip.AddrFrom4([4]byte{203, 0, 113, byte(200 - i)}))
	}
	many = append(many, netip.MustParseAddr("fe80::1%eth0"), many[0])
	got := nameAddrs(many)
	if len(got) != maxNameAddrs || got[0] != "203.0.113.181" || !slices.IsSortedFunc(got, func(a, b string) int {
		return netip.MustParseAddr(a).Compare(netip.MustParseAddr(b))
	}) {
		t.Fatalf("kept: %v", got)
	}
}
