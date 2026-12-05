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
		if err := st.Q.SetIngressListNetworks(ctx, db.SetIngressListNetworksParams{ListID: list.ID, Networks: networks}); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(networks))
		if _, err := st.Q.StoreIngressList(ctx, db.StoreIngressListParams{ID: list.ID, NetworkCount: 2, Sha256: hex.EncodeToString(sum[:]), ResponseCode: 200, At: 1}); err != nil {
			t.Fatal(err)
		}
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
