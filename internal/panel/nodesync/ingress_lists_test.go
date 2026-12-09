package nodesync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"reflect"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/filters"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

func refuses(f *nodeapi.Filters, addr string) bool {
	if f == nil {
		return false
	}
	a := netip.MustParseAddr(addr)
	for _, n := range f.Ingress.Networks {
		if netip.MustParsePrefix(n).Contains(a) {
			return !f.Ingress.Allow
		}
	}
	return f.Ingress.Allow && len(f.Ingress.Networks) > 0
}

// downloadList gives a list a good download of networks, as the panel's worker would.
func downloadList(t *testing.T, st *store.Store, id int64, networks string) {
	t.Helper()
	ctx := context.Background()
	if err := st.Q.SetIngressListNetworks(ctx, db.SetIngressListNetworksParams{ListID: id, Networks: networks}); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(networks))
	if _, err := st.Q.StoreIngressList(ctx, db.StoreIngressListParams{ID: id, NetworkCount: 2, Sha256: hex.EncodeToString(sum[:]), ResponseCode: 200, At: 1}); err != nil {
		t.Fatal(err)
	}
}

// The nodes get the enabled ingress lists' networks in the deny list, without the panel's own
// address, and a new download as soon as the lists tell them. An allow list never gets them:
// its networks are the ones let in, and the lists' scanners would be. With the ingress filter
// off the lists wait.
func TestIngressListsReachTheNodes(t *testing.T) {
	s, node, st, _, _ := setup(t)
	ctx := context.Background()
	set := settings.New(st.Q)
	if err := settings.Set(ctx, set, settings.KeyPublicHost, "198.51.100.7"); err != nil {
		t.Fatal(err)
	}
	list, err := st.Q.CreateIngressList(ctx, db.CreateIngressListParams{Name: "scanners", Url: "https://lists.example/scan.txt", Enabled: true, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	download := func(networks string) {
		t.Helper()
		downloadList(t, st, list.ID, networks)
		s.m.SlotsChanged() // what the lists' Changed is wired to
	}
	ingress := func(in filters.Ingress) *nodeapi.Filters {
		t.Helper()
		cfg := filters.Default()
		cfg.Ingress = in
		if err := settings.Set(ctx, set, filters.KeyConfig, cfg); err != nil {
			t.Fatal(err)
		}
		s.m.SlotsChanged()
		s.applyState(ctx)
		return node.applied[len(node.applied)-1].Filters
	}

	download("198.51.100.0/24\n203.0.113.0/24")
	got := ingress(filters.Ingress{Enabled: true, Networks: []string{"192.0.2.128/25"}})
	for addr, want := range map[string]bool{"198.51.100.7": false, "198.51.100.8": true, "203.0.113.1": true, "192.0.2.200": true, "192.0.2.1": false} {
		if refuses(got, addr) != want {
			t.Errorf("deny list, %s refused: %v, want %v (%v)", addr, !want, want, got)
		}
	}

	download("203.0.113.0/24")
	s.applyState(ctx)
	if got := node.applied[len(node.applied)-1].Filters; refuses(got, "198.51.100.8") || !refuses(got, "203.0.113.1") {
		t.Fatalf("a new download: %+v", got.Ingress)
	}

	got = ingress(filters.Ingress{Enabled: true, Allow: true, Networks: []string{"192.0.2.128/25"}})
	if got == nil || !reflect.DeepEqual(got.Ingress, nodeapi.Ingress{Allow: true, Networks: []string{"192.0.2.128/25"}}) {
		t.Fatalf("an allow list took the lists: %+v", got)
	}
	if got := ingress(filters.Ingress{Enabled: false, Networks: []string{"192.0.2.128/25"}}); got != nil && len(got.Ingress.Networks) != 0 {
		t.Fatalf("the filter off: %+v", got.Ingress)
	}
}

// A name among the panel's and its nodes' addresses spares what the panel's worker last looked
// it up to (filters.Lists keeps that in ingress_list_names): the snapshot reads it there and
// looks nothing up itself.
func TestIngressListsSpareNamesTheWorkerLookedUp(t *testing.T) {
	s, node, st, _, _ := setup(t)
	ctx := context.Background()
	set := settings.New(st.Q)
	if err := settings.Set(ctx, set, settings.KeyPublicHost, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	cfg := filters.Default()
	cfg.Ingress = filters.Ingress{Enabled: true}
	if err := settings.Set(ctx, set, filters.KeyConfig, cfg); err != nil {
		t.Fatal(err)
	}
	list, err := st.Q.CreateIngressList(ctx, db.CreateIngressListParams{Name: "scanners", Url: "https://lists.example/scan.txt", Enabled: true, CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	downloadList(t, st, list.ID, "198.51.100.0/24")
	if err := st.Q.AddIngressListNames(ctx, db.AddIngressListNamesParams{Names: []string{"panel.example.com"}, Addrs: []string{"198.51.100.7"}}); err != nil {
		t.Fatal(err)
	}
	s.m.SlotsChanged()
	s.applyState(ctx)
	if got := node.applied[len(node.applied)-1].Filters; refuses(got, "198.51.100.7") || !refuses(got, "198.51.100.8") {
		t.Fatalf("the panel's name is not spared: %+v", got)
	}
}
