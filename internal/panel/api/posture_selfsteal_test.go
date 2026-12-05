package api

import (
	"slices"
	"testing"

	"mikan/internal/panel/store/db"
)

// A remote node with a site of its own shows its own domain, as the panel's node shows the
// panel's names: a protocol on a stranger's site moves to the node's own site on loopback.
// Without the router telling REALITY protocols apart by key the name is the first one's, and
// the next keeps its stranger's site with a line for the admin; with it they share the name.
func TestSecurePresetOfARemoteNodeWithItsOwnSite(t *testing.T) {
	site := func(id int64, name, preset, port, dest string) db.Inbound {
		return behind(t, postureInbound(t, id, name, preset, port, dest))
	}
	p := posture{page: "maintenance", pagePick: "cats", fragment: "tcp", nodes: []postureNode{{
		node: db.Node{ID: 2, Name: "far", Address: "203.0.113.7:25305", Domain: "b.example.com", SelfStealPort: 32767, Enabled: 1, SniRouter: 1,
			ApiLockdown: 1, FrontPage: "maintenance"},
		inbounds: []db.Inbound{
			site(1, "xhttp", "vless_reality_xhttp", "20000", "shop.example.net:443"),
			site(2, "vision", "vless_reality_vision", "8443", "news.example.org:443"),
		},
		own: []string{"b.example.com"}, selfSteal: 32767,
	}}}
	if got, want := postureLines(p.secure()), []string{"xhttp site b.example.com@127.0.0.1:32767", "vision stranger_site (manual)"}; !slices.Equal(got, want) {
		t.Fatalf("one name of the node's own:\n%v\nwant\n%v", got, want)
	}
	p.nodes[0].byKey, p.nodes[0].node.SniByKey = true, 1
	if got, want := postureLines(p.secure()), []string{"xhttp site b.example.com@127.0.0.1:32767", "vision site b.example.com@127.0.0.1:32767"}; !slices.Equal(got, want) {
		t.Fatalf("shared by key:\n%v\nwant\n%v", got, want)
	}
	// A node without a site of its own keeps the strangers' sites, as before.
	p.nodes[0].own, p.nodes[0].selfSteal = nil, 0
	if got := postureLines(p.secure()); len(got) != 0 {
		t.Fatalf("no site of its own: %v", got)
	}
}
