package autotune

import (
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store/db"
)

// A node abroad does not move to a site under a Russian zone, the nearest though it is; a
// node whose country nobody said takes it as any other.
func TestNodeAbroadSkipsRussianSites(t *testing.T) {
	for _, c := range []struct{ country, want string }{{"NL", "news.example.net"}, {"", "shop.example.ru"}} {
		e := setup(t)
		if err := e.st.Q.SetNodeNetwork(e.ctx, db.SetNodeNetworkParams{Country: c.country, ID: 1}); err != nil {
			t.Fatal(err)
		}
		e.nodes.found = []nodeapi.TargetResult{good("203.0.113.44:443", "shop.example.ru"), good("203.0.113.45:443", "news.example.net")}
		e.step(t, 0)
		if got := sniOf(t, e.inbound(t, "vless-xhttp")); got != c.want {
			t.Fatalf("a node in %q: site %s, want %s", c.country, got, c.want)
		}
	}
}
