package nodesync

import (
	"context"
	"slices"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// A node with a domain shows its front page on its own names alone: a ClientHello with no
// name goes where a stranger's goes, so the page's certificate does not name the domain to
// whoever scans the address. Without a domain the page takes the nameless hello as before;
// behind a CDN that one stays the CDN's.
func TestSNIRouterNamelessHello(t *testing.T) {
	in := func(name, cfg string) nodeapi.Inbound {
		return nodeapi.Inbound{Name: name, Port: "8443", Config: []byte(cfg)}
	}
	reality := in("reality", `{"type":"vless","reality-config":{"server-names":["www.microsoft.com"]},"mikan":{"sni443":true}}`)
	cdn := in("cdn", `{"type":"vless","xhttp-config":{"path":"/x"},"mikan":{"tls":"node","sni443":true,"client":{"server":"cdn.example.com","sni":"cdn.example.com"}}}`)
	for _, c := range []struct {
		what     string
		inbounds []nodeapi.Inbound
		domain   string
		own      []string
		stub     []string
	}{
		{"a node with a domain", []nodeapi.Inbound{reality}, "node.example.net", nil, []string{"node.example.net"}},
		{"a node at its address", []nodeapi.Inbound{reality}, "", nil, []string{""}},
		{"the panel's own node", []nodeapi.Inbound{reality}, "", []string{"Panel.Example.com.", "sub.example.com", "panel.example.com"}, []string{"panel.example.com", "sub.example.com"}},
		{"the own node of a panel at its address, with a subscription domain", []nodeapi.Inbound{reality}, "", []string{"", "sub.example.com"}, []string{"sub.example.com"}},
		{"a name of the node's an inbound asks for", []nodeapi.Inbound{reality}, "", []string{"www.microsoft.com"}, nil},
		{"behind a CDN", []nodeapi.Inbound{reality, cdn}, "", nil, nil},
		{"behind a CDN, with a domain", []nodeapi.Inbound{reality, cdn}, "node.example.net", nil, []string{"node.example.net"}},
	} {
		r := sniRouter(c.inbounds, c.domain, true, c.own...)
		if r == nil || !slices.Equal(r.Stub, c.stub) {
			t.Errorf("%s: %+v, want the stub %q", c.what, r, c.stub)
		}
	}
}

// The panel's own node has no domain of its own, the panel's is its: the page takes the
// panel's domain and the subscription domain the panel serves itself, not one mikan-sub
// serves, and a ClientHello with no name only while the panel has no domain.
func TestLocalNodePageTakesThePanelDomains(t *testing.T) {
	s, _, st, _, _ := setup(t)
	ctx := context.Background()
	// No inbound of the node holds TCP 443: the page alone keeps the router.
	if _, err := st.DB.ExecContext(ctx, "UPDATE inbounds SET enabled = 0"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB.ExecContext(ctx, "UPDATE nodes SET sni_router = 1, front_page = 'cats' WHERE id = $1", s.id); err != nil {
		t.Fatal(err)
	}
	set := settings.New(st.Q)
	write := func(key string, value any) {
		t.Helper()
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	stub := func(why string, want ...string) {
		t.Helper()
		d, err := s.desired(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if d.Router == nil || !slices.Equal(d.Router.Stub, want) {
			t.Fatalf("%s: %+v, want the stub %q", why, d.Router, want)
		}
	}
	stub("the panel at its address", "")
	write(settings.KeyDomain, "panel.example.com")
	write(settings.KeySubDomain, "sub.example.com")
	stub("the panel's domains", "panel.example.com", "sub.example.com")
	write(settings.KeySubExternal, true)
	stub("the subscription domain mikan-sub serves", "panel.example.com")
}

// The panel's own node has no domain of its own: a TLS protocol behind its router that names
// no SNI answers the panel's domain, the name its clients are given, so the router routes it
// by that name; one that names its SNI is routed by it; a panel at its address leaves it
// without a name, as before.
func TestLocalNodeRoutesTLSByThePanelDomain(t *testing.T) {
	s, _, st, _, _ := setup(t)
	ctx := context.Background()
	routed := func(name, port, sni string) {
		t.Helper()
		config, err := presets.NewConfig(presets.PresetTLSVision, "")
		if err != nil {
			t.Fatal(err)
		}
		tpl, err := proto.Parse(config)
		if err != nil {
			t.Fatal(err)
		}
		mk, _ := tpl["mikan"].(map[string]any)
		if mk == nil {
			mk = map[string]any{}
		}
		mk["sni443"] = true
		if sni != "" {
			mk["client"] = map[string]any{"sni": sni}
		}
		tpl["mikan"] = mk
		if _, err := st.Q.CreateInbound(ctx, db.CreateInboundParams{NodeID: s.id, Name: name, Preset: presets.PresetTLSVision,
			Port: port, Config: proto.Marshal(tpl), CreatedAt: 1, UpdatedAt: 1}); err != nil {
			t.Fatal(err)
		}
	}
	routed("tls", "20443", "")
	routed("tls-sni", "20444", "cdn.example.org")
	if _, err := st.DB.ExecContext(ctx, "UPDATE nodes SET sni_router = 1 WHERE id = $1", s.id); err != nil {
		t.Fatal(err)
	}
	names := func(why string, want map[string][]string) {
		t.Helper()
		d, err := s.desired(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if d.Router == nil {
			t.Fatalf("%s: no router", why)
		}
		got := map[string][]string{}
		for _, r := range d.Router.Routes {
			got[r.Inbound] = r.Names
		}
		for inbound, w := range want {
			if !slices.Equal(got[inbound], w) {
				t.Errorf("%s: %s routed by %q, want %q", why, inbound, got[inbound], w)
			}
		}
	}
	names("a panel at its address", map[string][]string{"tls": nil, "tls-sni": {"cdn.example.org"}})
	if err := settings.Set(ctx, settings.New(st.Q), settings.KeyDomain, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	names("a panel with a domain", map[string][]string{"tls": {"panel.example.com"}, "tls-sni": {"cdn.example.org"}})
}
