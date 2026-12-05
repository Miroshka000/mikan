package api

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/proto"
)

// A new domain of a node takes its own site along: the inbound that shows the site asks it for
// the new name at once, before the node hears of the change.
func TestNodeDomainTakesItsOwnSite(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds = domain.NewInbounds(d.Store, nil, d.Now)
		d.Nodes = nil
	})
	ctx := context.Background()
	if code, body := f.send(http.MethodPatch, hostRemote, `{"domain": "a.example.com"}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	port, err := domain.ClaimSelfStealPort(ctx, f.deps.Store, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := f.deps.Inbounds.Create(ctx, domain.NewInbound{NodeID: 2, Preset: "trojan_reality", Dest: "a.example.com:443"})
	if err != nil {
		t.Fatal(err)
	}
	if code, body := f.send(http.MethodPatch, hostRemote, `{"domain": "b.example.com"}`); code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	got, err := f.st.GetInbound(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := proto.Parse(got.Config)
	if err != nil {
		t.Fatal(err)
	}
	if dest, names := presets.Dest(tpl); dest != domain.SelfStealDest(port) || !slices.Equal(names, []string{"b.example.com"}) {
		t.Fatalf("the own site under the new name: %s %v", dest, names)
	}
}
