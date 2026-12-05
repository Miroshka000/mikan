package api

import (
	"slices"
	"testing"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// A remote node's own site is the server's own certificate: next to one stranger's site it
// is no second stranger's.
func TestExposureOfARemoteNodesOwnSite(t *testing.T) {
	own := exposureInbound(t, "vless-xhttp", "vless_reality_xhttp", "443", presets.DefaultDest)
	tpl, err := proto.Parse(own.Config)
	if err != nil {
		t.Fatal(err)
	}
	if err := presets.SetDest(tpl, "127.0.0.1:32767", "b.example.com"); err != nil {
		t.Fatal(err)
	}
	own.Config = string(tpl.JSON())
	e := exposure{node: db.Node{ID: 2, Address: "203.0.113.7:25305", Domain: "b.example.com", SelfStealPort: 32767, ApiLockdown: 1}, inbounds: []db.Inbound{
		own,
		exposureInbound(t, "vless-vision", "vless_reality_vision", "8443", "news.example.org:443"),
	}}
	if got := exposureCodes(e.items()); !slices.Equal(got, []string{"ok"}) {
		t.Fatalf("the node's own site and one stranger's: %v", got)
	}
	e.node.SelfStealPort = 0
	if got := exposureCodes(e.items()); !slices.Equal(got, []string{"many_sites"}) {
		t.Fatalf("a node without a site of its own: %v", got)
	}
}
