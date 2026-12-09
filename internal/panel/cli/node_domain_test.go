package cli

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/proto"
)

// `node set --domain` takes the node's own site along, as the admin panel does: the inbound
// that shows the site asks it for the new name.
func TestNodeSetDomainTakesItsOwnSite(t *testing.T) {
	ctx := context.Background()
	st, err := storetest.Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := domain.Seed(ctx, st, time.Now()); err != nil {
		t.Fatal(err)
	}
	prev := nodeDNS
	nodeDNS = nil // the domains of this test lead nowhere: no DNS asked
	defer func() { nodeDNS = prev }()
	var out, errOut bytes.Buffer
	if err := nodeCmd(ctx, st, t.TempDir(), "", []string{"add", "--name", "B", "--host", "198.51.100.20", "--api-port", "40000", "--domain", "a.example.com"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	nodes, err := st.Q.ListNodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	b := nodes[len(nodes)-1]
	port, err := domain.ClaimSelfStealPort(ctx, st, b.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := domain.NewInbounds(st, nil, time.Now).Create(ctx, domain.NewInbound{NodeID: b.ID, Preset: "trojan_reality", Dest: "a.example.com:443"})
	if err != nil {
		t.Fatal(err)
	}
	if err := nodeCmd(ctx, st, t.TempDir(), "", []string{"set", strconv.FormatInt(b.ID, 10), "--domain", "b.example.com"}, &out, &errOut); err != nil {
		t.Fatalf("%v: %s", err, errOut.String())
	}
	got, err := st.Q.GetInbound(ctx, in.ID)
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
