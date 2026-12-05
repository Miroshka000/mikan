package filters

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"reflect"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/store/storetest"
)

// The lists name networks to refuse. An allow list lets its networks alone in: the lists'
// networks in it would let every scanner of them in, so they never go there, whatever the
// snapshot merged. With the ingress filter off the nodes get no ingress filter at all.
func TestIngressStateKeepsListsOutOfAnAllowList(t *testing.T) {
	c := Default()
	c.Ingress = Ingress{Enabled: true, Allow: true, Networks: []string{"203.0.113.0/24"}, Merged: []string{"198.51.100.0/24", "203.0.113.0/24"}}
	if got := c.State(); got == nil || !reflect.DeepEqual(got.Ingress, nodeapi.Ingress{Allow: true, Networks: []string{"203.0.113.0/24"}}) {
		t.Fatalf("an allow list: %+v", got)
	}
	if c.Ingress.ListsState() != ListsAllowList {
		t.Fatalf("lists state of an allow list: %s", c.Ingress.ListsState())
	}
	c.Ingress.Allow = false
	if got := c.State(); got == nil || !reflect.DeepEqual(got.Ingress, nodeapi.Ingress{Networks: []string{"198.51.100.0/24", "203.0.113.0/24"}}) {
		t.Fatalf("a deny list: %+v", got)
	}
	if c.Ingress.ListsState() != ListsApplied {
		t.Fatalf("lists state of a deny list: %s", c.Ingress.ListsState())
	}
	c.Ingress.Enabled = false
	if got := c.State(); got != nil {
		t.Fatalf("the ingress filter off: %+v", got)
	}
	if c.Ingress.ListsState() != ListsIngressOff {
		t.Fatalf("lists state with the filter off: %s", c.Ingress.ListsState())
	}
}

// storeList saves a list with a good download of networks, as the worker would.
func storeList(t *testing.T, q *db.Queries, url string, enabled bool, networks string) db.IngressList {
	t.Helper()
	ctx := context.Background()
	row, err := q.CreateIngressList(ctx, db.CreateIngressListParams{Name: url, Url: url, Enabled: enabled, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	return restoreList(t, q, row.ID, networks)
}

func restoreList(t *testing.T, q *db.Queries, id int64, networks string) db.IngressList {
	t.Helper()
	ctx := context.Background()
	if err := q.SetIngressListNetworks(ctx, db.SetIngressListNetworksParams{ListID: id, Networks: networks}); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(networks))
	row, err := q.StoreIngressList(ctx, db.StoreIngressListParams{ID: id, NetworkCount: 1, Sha256: hex.EncodeToString(sum[:]), ResponseCode: 200, At: 1})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func mergedSet(t *testing.T, nets []string) netSet {
	t.Helper()
	ps := make([]netip.Prefix, len(nets))
	for i, n := range nets {
		ps[i] = netip.MustParsePrefix(n)
	}
	return newNetSet(ps)
}

// The deny list the nodes get: the admin's own networks as they are, and the enabled lists'
// with the panel's and its nodes' addresses cut out, all merged. Nothing of the lists reaches
// an allow list or a filter that is off.
func TestMergeIngressLists(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q := st.Q
	if err := settings.Set(ctx, settings.New(q), settings.KeyPublicHost, "198.51.100.7"); err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateNode(ctx, db.CreateNodeParams{Name: "far", Address: "203.0.113.10:31234", PublicHost: "203.0.113.9", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	a := storeList(t, q, "https://lists.example/a", true, "198.51.0.0/16\n203.0.113.0/24")
	storeList(t, q, "https://lists.example/b", false, "192.0.2.0/24")
	storeList(t, q, "https://lists.example/c", true, "2001:db8::/32")

	cache := NewListsCache()
	c := Default()
	c.Ingress = Ingress{Enabled: true, Networks: []string{"192.0.2.128/25", "10.0.0.0/8"}}
	if err := cache.Merge(ctx, q, &c); err != nil {
		t.Fatal(err)
	}
	got := mergedSet(t, c.Ingress.Merged)
	if size := got.size4(); size != 1<<16-1+256-2+1<<24+128 {
		t.Fatalf("addresses refused: %d", size)
	}
	for addr, refused := range map[string]bool{
		"198.51.100.7":   false, // the panel, cut out of a /16
		"198.51.100.6":   true,
		"198.51.100.8":   true,
		"198.51.0.0":     true,
		"198.51.255.255": true,
		"203.0.113.9":    false, // a node
		"203.0.113.10":   false, // the same node's API address
		"203.0.113.11":   true,
		"192.0.2.1":      false, // a list that is off
		"192.0.2.200":    true,  // the admin's own
		"10.1.2.3":       true,  // the admin's own, private or not
		"2001:db8::1":    true,
	} {
		if got.contains(netip.MustParseAddr(addr)) != refused {
			t.Errorf("%s refused: %v, want %v", addr, !refused, refused)
		}
	}
	if st := c.State(); st == nil || !reflect.DeepEqual(st.Ingress.Networks, c.Ingress.Merged) {
		t.Fatalf("the nodes get the merged list: %+v", st)
	}

	// Nothing that goes into it changed: the same list, not merged again.
	again := Default()
	again.Ingress = c.Ingress
	again.Ingress.Merged = nil
	if err := cache.Merge(ctx, q, &again); err != nil || len(again.Ingress.Merged) == 0 || &again.Ingress.Merged[0] != &c.Ingress.Merged[0] {
		t.Fatal("merged again with nothing changed")
	}
	// A new download of a list is read again.
	restoreList(t, q, a.ID, "198.51.100.0/24")
	if err := cache.Merge(ctx, q, &again); err != nil || mergedSet(t, again.Ingress.Merged).contains(netip.MustParseAddr("203.0.113.11")) {
		t.Fatalf("a new download: %v %v", again.Ingress.Merged, err)
	}

	for _, in := range []Ingress{
		{Enabled: true, Allow: true, Networks: []string{"192.0.2.128/25"}},
		{Enabled: false, Networks: []string{"192.0.2.128/25"}},
	} {
		c := Default()
		c.Ingress = in
		if err := cache.Merge(ctx, q, &c); err != nil || c.Ingress.Merged != nil {
			t.Fatalf("%+v: merged %v, %v", in, c.Ingress.Merged, err)
		}
	}
	// No list in force: the admin's networks go as they are.
	if _, err := st.DB.ExecContext(ctx, "UPDATE ingress_lists SET enabled = false"); err != nil {
		t.Fatal(err)
	}
	c = Default()
	c.Ingress = Ingress{Enabled: true, Networks: []string{"192.0.2.128/25"}}
	if err := cache.Merge(ctx, q, &c); err != nil || c.Ingress.Merged != nil || !reflect.DeepEqual(c.State().Ingress.Networks, []string{"192.0.2.128/25"}) {
		t.Fatalf("no list: %v %v", c.Ingress.Merged, err)
	}
}
