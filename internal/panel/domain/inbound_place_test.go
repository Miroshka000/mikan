package domain

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// routerNode adds a remote node name in mode with the SNI router on (by key with byKey) and a
// domain, no inbounds.
func routerNode(t *testing.T, st *store.Store, now time.Time, name, mode string, byKey bool) db.Node {
	t.Helper()
	ctx := context.Background()
	id := remoteWithDomain(t, st, now, name, "198.51.100.30", "r.example.com")
	if err := st.Q.SetNodeSNIRouter(ctx, db.SetNodeSNIRouterParams{SniRouter: 1, UpdatedAt: now.Unix(), ID: id}); err != nil {
		t.Fatal(err)
	}
	if err := st.Q.SetNodeSNIByKey(ctx, db.SetNodeSNIByKeyParams{SniByKey: Flag(byKey), UpdatedAt: now.Unix(), ID: id}); err != nil {
		t.Fatal(err)
	}
	if err := st.Q.SetNodeMode(ctx, db.SetNodeModeParams{Mode: mode, UpdatedAt: now.Unix(), ID: id}); err != nil {
		t.Fatal(err)
	}
	n, err := st.Q.GetNode(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func routed(t *testing.T, in db.Inbound) bool {
	t.Helper()
	tpl, err := proto.Parse(in.Config)
	if err != nil {
		t.Fatal(err)
	}
	return proto.SNI443(tpl)
}

// On a node whose router is on, a new inbound that can go behind it does by itself, on a
// port of its own that is not 443: the preset's when it is free, else a spare one. An inbound
// the router cannot take keeps its port; the admin's no keeps it out; a port the admin names
// other than 443 is where clients reach it, as before the router took inbounds by itself; in
// manual mode the admin's port 443 is the admin's own setup.
func TestCreateBehindTheRouter(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	auto := routerNode(t, st, now, "auto", NodeModeAuto, false)
	no, yes := false, true
	for _, c := range []struct {
		name   string
		in     NewInbound
		routed bool
		port   string
	}{
		{"xhttp on the preset's 443", NewInbound{NodeID: auto.ID, Preset: "vless_reality_xhttp"}, true, strconv.Itoa(SpareLo)},
		// The stock site's name is xhttp's behind the router, which tells them apart by name
		// alone: vision stays on a port of its own (TestCreateKeepsRouterNamesApart).
		{"vision under xhttp's name", NewInbound{NodeID: auto.ID, Preset: "vless_reality_vision"}, false, "8443"},
		{"the admin's 443 in auto mode", NewInbound{NodeID: auto.ID, Preset: "trojan_reality", Port: "443"}, true, strconv.Itoa(SpareLo + 1)},
		{"Hysteria2 cannot go behind it", NewInbound{NodeID: auto.ID, Preset: "hysteria2"}, false, "443"},
		{"the admin's no", NewInbound{NodeID: auto.ID, Preset: "anytls", SNI443: &no}, false, "2083"},
		{"the admin's own port", NewInbound{NodeID: auto.ID, Preset: "vless_reality_grpc", Port: "8444"}, false, "8444"},
		{"the admin's own port behind the router on yes", NewInbound{NodeID: auto.ID, Preset: "anytls", Port: "8445", SNI443: &yes}, true, "8445"},
	} {
		in, err := s.Create(ctx, c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if routed(t, in) != c.routed || in.Port != c.port {
			t.Errorf("%s: behind the router %v on %s, want %v on %s", c.name, routed(t, in), in.Port, c.routed, c.port)
		}
	}
	manual := routerNode(t, st, now, "manual", NodeModeManual, false)
	var busy *PortInUseError
	if _, err := s.Create(ctx, NewInbound{NodeID: manual.ID, Preset: "vless_reality_xhttp", Port: "443"}); !errors.As(err, &busy) || busy.Kind != PortSNIRouter {
		t.Fatalf("manual mode, the admin's 443 off the router: %v", err)
	}
	if in, err := s.Create(ctx, NewInbound{NodeID: manual.ID, Preset: "vless_reality_vision"}); err != nil || !routed(t, in) || in.Port == "443" {
		t.Fatalf("manual mode, no port named: %v %s %v", routed(t, in), in.Port, err)
	}
	// A node without the router puts nothing behind it by itself.
	if in, err := s.Create(ctx, NewInbound{Preset: "vless_reality_grpc"}); err != nil || routed(t, in) {
		t.Fatalf("no router: %v %v", routed(t, in), err)
	}
}

// The router holds TCP 443 on its node before the node says what listens there (no host
// lookup here): a new inbound on a port of its own does not take that port, by default or
// when the admin names it, while UDP 443 stays free for Hysteria2 and TUIC.
func TestRouterHolds443(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	n := routerNode(t, st, now, "router", NodeModeAuto, false)
	no := false
	in, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "vless_reality_xhttp", SNI443: &no})
	if err != nil || routed(t, in) || in.Port != strconv.Itoa(PortPool[0]) {
		t.Fatalf("a protocol of its own on the preset's 443: %s %v", in.Port, err)
	}
	var busy *PortInUseError
	if _, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "vless_reality_vision", Port: "443", SNI443: &no}); !errors.As(err, &busy) || busy.Kind != PortSNIRouter {
		t.Fatalf("443 named for a protocol of its own: %v", err)
	}
	if _, _, err := s.Update(ctx, in.ID, InboundPatch{Port: ptr("443")}); !errors.As(err, &busy) || busy.Kind != PortSNIRouter {
		t.Fatalf("a protocol of its own moved onto 443: %v", err)
	}
	if hy, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "hysteria2"}); err != nil || hy.Port != "443" {
		t.Fatalf("Hysteria2 on UDP 443: %s %v", hy.Port, err)
	}
	other := routerNode(t, st, now, "tuic", NodeModeAuto, false)
	if tuic, err := s.Create(ctx, NewInbound{NodeID: other.ID, Preset: "tuic_v5", Port: "443"}); err != nil || tuic.Port != "443" {
		t.Fatalf("TUIC on UDP 443: %s %v", tuic.Port, err)
	}
}

// What was on TCP 443 before the router came on keeps the port through its own edits (and so
// does one behind the router an older panel left there, TestUpdateBehindTheRouterOn443), but no
// new holder takes it, even while that one is off. With the router off the port is free again.
func TestRouterLeaves443ToItsHolder(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	x := find(t, s, 1, "vless-xhttp") // on 443, on its own port
	router := func(on bool) db.Node {
		t.Helper()
		if err := st.Q.SetNodeSNIRouter(ctx, db.SetNodeSNIRouterParams{SniRouter: Flag(on), UpdatedAt: now.Unix(), ID: 1}); err != nil {
			t.Fatal(err)
		}
		n, err := st.Q.GetNode(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	n := router(true)
	off, on := false, true
	if _, next, err := s.Update(ctx, x.ID, InboundPatch{Dest: ptr("www.example.com:443")}); err != nil || next.Port != "443" || routed(t, next) {
		t.Fatalf("its template edited on 443: %s %v", next.Port, err)
	}
	var busy *PortInUseError
	if _, err := s.Create(ctx, NewInbound{NodeID: 1, Preset: "anytls", Port: "443", SNI443: &off}); !errors.As(err, &busy) || busy.Kind != PortInbound || busy.Name != x.Name {
		t.Fatalf("443 next to the one there: %v", err)
	}
	if _, _, err := s.Update(ctx, x.ID, InboundPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if err := CheckPort(ctx, st.Q, n, "443", "tcp", PortHolder{}); !errors.As(err, &busy) || busy.Kind != PortSNIRouter {
		t.Fatalf("443 while its holder is off: %v", err)
	}
	if _, next, err := s.Update(ctx, x.ID, InboundPatch{Enabled: &on}); err != nil || next.Enabled == 0 || next.Port != "443" {
		t.Fatalf("back on, on 443: %v", err)
	}
	if _, _, err := s.Update(ctx, x.ID, InboundPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if err := CheckPort(ctx, st.Q, router(false), "443", "tcp", PortHolder{}); err != nil {
		t.Fatalf("443 with the router off: %v", err)
	}
}

// The router's hold on TCP 443 is left to what held the port before it (Busy), never offered
// to an automatic pick (Free), and is not on UDP.
func TestRouterHoldOnPortMap(t *testing.T) {
	var m PortMap
	old := PortHolder{Kind: PortInbound, Name: "old", ID: 7}
	m.add(old, "443", "tcp", true)
	m.add(PortHolder{Kind: PortRelay}, "2053", "tcp", false)
	m.reserveRouter()
	for _, c := range []struct {
		name, spec, network string
		self                PortHolder
		want                string
	}{
		{"its holder from before", "443", "tcp", old, ""},
		{"a new inbound", "443", "tcp", PortHolder{}, PortSNIRouter},
		{"another inbound", "443", "tcp", PortHolder{Kind: PortInbound, ID: 8}, PortSNIRouter},
		{"the relay", "443", "tcp", PortHolder{Kind: PortRelay}, PortSNIRouter},
		{"a range over it", "440-450", "tcp", PortHolder{}, PortSNIRouter},
		{"UDP 443", "443", "udp", PortHolder{}, ""},
	} {
		if h, _ := m.Busy(c.spec, c.network, c.self); h.Kind != c.want {
			t.Errorf("%s: %q, want %q", c.name, h.Kind, c.want)
		}
	}
	if m.Free(443, "tcp") || !m.Free(443, "udp") {
		t.Fatalf("free: tcp %v, udp %v", m.Free(443, "tcp"), m.Free(443, "udp"))
	}
}

// The panel puts a new inbound behind the router by itself only under names no inbound there
// asks for already, unless the router tells them apart (by key: any number of REALITY ones and
// one that is no REALITY one): the router hands a name to one inbound alone, and the others'
// clients would land on it. Kept off the router, a REALITY inbound may take the node's own site
// after all. A profile's inbounds count each other before any of them is written.
func TestCreateKeepsRouterNamesApart(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	n := routerNode(t, st, now, "names", NodeModeAuto, false)
	port, err := ClaimSelfStealPort(ctx, st, n.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	site := SelfStealDest(port)
	create := func(preset string) db.Inbound {
		t.Helper()
		in, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: preset})
		if err != nil {
			t.Fatalf("%s: %v", preset, err)
		}
		return in
	}
	xhttp := create("vless_reality_xhttp")
	if dest, names := destOf(t, xhttp.Config); !routed(t, xhttp) || dest != site || names[0] != "r.example.com" {
		t.Fatalf("the first REALITY inbound: behind the router %v, %s %v", routed(t, xhttp), dest, names)
	}
	// AnyTLS answers the node's domain, which xhttp holds there already.
	if anytls := create("anytls"); routed(t, anytls) || anytls.Port != "2083" {
		t.Fatalf("AnyTLS under the node's domain: behind the router %v on %s", routed(t, anytls), anytls.Port)
	}
	// The own site's name taken, vision gets the stock site's behind the router.
	vision := create("vless_reality_vision")
	if dest, _ := destOf(t, vision.Config); !routed(t, vision) || dest != presets.DefaultDest {
		t.Fatalf("vision: behind the router %v, %s", routed(t, vision), dest)
	}
	// That one taken too, trojan stays on its own port, where the own site is in nobody's way.
	trojan := create("trojan_reality")
	if dest, names := destOf(t, trojan.Config); routed(t, trojan) || dest != site || names[0] != "r.example.com" {
		t.Fatalf("trojan: behind the router %v, %s %v", routed(t, trojan), dest, names)
	}

	// By key REALITY inbounds share a name, and one that is no REALITY one joins them.
	byKey := routerNode(t, st, now, "names-by-key", NodeModeAuto, true)
	if _, err := ClaimSelfStealPort(ctx, st, byKey.ID, nil); err != nil {
		t.Fatal(err)
	}
	for _, preset := range []string{"vless_reality_xhttp", "anytls", "vless_reality_vision"} {
		in, err := s.Create(ctx, NewInbound{NodeID: byKey.ID, Preset: preset})
		if err != nil || !routed(t, in) {
			t.Fatalf("%s by key: behind the router %v, %v", preset, err == nil && routed(t, in), err)
		}
	}

	// A profile's inbounds are prepared before any is written: the second sees the first.
	batch := routerNode(t, st, now, "batch", NodeModeAuto, false)
	first, err := s.prepareInbound(ctx, NewInbound{NodeID: batch.ID, Preset: "vless_reality_xhttp"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.prepareInbound(ctx, NewInbound{NodeID: batch.ID, Preset: "vless_reality_vision"}, []preparedInbound{first}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]preparedInbound{"first": first, "second": second} {
		tpl, err := proto.Parse(p.config)
		if err != nil {
			t.Fatal(err)
		}
		if want := name == "first"; proto.SNI443(tpl) != want {
			t.Fatalf("the profile's %s inbound behind the router: %v", name, !want)
		}
	}
	if second.port == first.port {
		t.Fatalf("both on port %s", first.port)
	}
	// Off the router the batch's ports are taken as well: two of one preset get two ports.
	one, err := s.prepareInbound(ctx, NewInbound{Preset: "vless_reality_grpc"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	alone, err := s.prepareInbound(ctx, NewInbound{Preset: "vless_reality_grpc"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.prepareInbound(ctx, NewInbound{Preset: "vless_reality_grpc"}, []preparedInbound{one}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if alone.port != one.port || two.port == one.port {
		t.Fatalf("the batch's port: alone %s and %s, after it %s", alone.port, one.port, two.port)
	}
}

// A new inbound shares a name behind the router (by key) only on a node new enough to tell the
// inbounds apart (ByKeyLookup): on one known to be older, which ignores the setting, the panel
// keeps the names apart as without it.
func TestCreateByKeyAsTheNodeHasIt(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	old := routerNode(t, st, now, "old", NodeModeAuto, true)
	current := routerNode(t, st, now, "current", NodeModeAuto, true)
	s.SetByKeyLookup(func(id int64) bool { return id != old.ID })
	for _, c := range []struct {
		node   db.Node
		shared bool
	}{{old, false}, {current, true}} {
		port, err := ClaimSelfStealPort(ctx, st, c.node.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		create := func(preset string) db.Inbound {
			t.Helper()
			in, err := s.Create(ctx, NewInbound{NodeID: c.node.ID, Preset: preset})
			if err != nil {
				t.Fatalf("%s on %s: %v", preset, c.node.Name, err)
			}
			return in
		}
		if xhttp := create("vless_reality_xhttp"); !routed(t, xhttp) {
			t.Fatalf("%s: the first REALITY inbound off the router", c.node.Name)
		}
		// AnyTLS answers the node's domain, which xhttp holds behind the router already.
		if anytls := create("anytls"); routed(t, anytls) != c.shared {
			t.Errorf("%s: AnyTLS behind the router %v, want %v", c.node.Name, routed(t, anytls), c.shared)
		}
		// By key vision shows the node's own site under its name too, else the stock site.
		want := presets.DefaultDest
		if c.shared {
			want = SelfStealDest(port)
		}
		vision := create("vless_reality_vision")
		if dest, _ := destOf(t, vision.Config); !routed(t, vision) || dest != want {
			t.Errorf("%s: vision behind the router %v on %s, want %s", c.node.Name, routed(t, vision), dest, want)
		}
	}
}

// The panel's own node has no domain of its own: a TLS protocol of it that names no SNI answers
// the panel's domain (EndpointName). Behind its router a second such protocol would ask for
// that name too, so the panel keeps it on a port of its own; a REALITY protocol does not take
// the panel's own site under that name either, and shows the stock site behind the router.
func TestCreateKeepsTheLocalNodeNamesApart(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	set := settings.New(st.Q)
	for key, value := range map[string]any{settings.KeyDomain: "panel.example.com", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, set, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Q.SetNodeSNIRouter(ctx, db.SetNodeSNIRouterParams{SniRouter: 1, UpdatedAt: now.Unix(), ID: 1}); err != nil {
		t.Fatal(err)
	}
	create := func(preset string) db.Inbound {
		t.Helper()
		in, err := s.Create(ctx, NewInbound{Preset: preset})
		if err != nil {
			t.Fatalf("%s: %v", preset, err)
		}
		return in
	}
	if vision := create(presets.PresetTLSVision); !routed(t, vision) {
		t.Fatal("the first TLS protocol off the router")
	}
	if xhttp := create(presets.PresetTLSXHTTP); routed(t, xhttp) {
		t.Fatal("a second TLS protocol behind the router under the panel's domain")
	}
	reality := create("vless_reality_grpc")
	if dest, names := destOf(t, reality.Config); !routed(t, reality) || dest != presets.DefaultDest {
		t.Fatalf("REALITY behind the router: %v, on %s %v, want the stock site", routed(t, reality), dest, names)
	}
}

// The admin's yes on 443 is refused (the router holds it), as on a protocol the router cannot
// take.
func TestCreateBehindTheRouterRefused(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	n := routerNode(t, st, now, "expert", NodeModeExpert, false)
	yes := true
	if _, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "vless_reality_xhttp", Port: "443", SNI443: &yes}); !errors.Is(err, ErrSNI443Port) {
		t.Fatalf("yes on 443: %v", err)
	}
	var edit *EditError
	if _, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "hysteria2", SNI443: &yes}); !errors.As(err, &edit) || edit.Field != "sni443" || edit.Err.Code != "sni443_type" {
		t.Fatalf("Hysteria2 behind the router: %v", err)
	}
}

// An edit that puts an inbound on 443 behind the router moves it to a free internal port by
// itself; 443 named with it is refused. One that was so before keeps its port through an edit
// of something else, but is not moved onto 443.
func TestUpdateBehindTheRouterOn443(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	x := find(t, s, 1, "vless-xhttp") // on 443, on its own port
	yes := true
	if _, _, err := s.Update(ctx, x.ID, InboundPatch{SNI443: &yes, Port: ptr("443")}); !errors.Is(err, ErrSNI443Port) {
		t.Fatalf("behind the router with 443 named: %v", err)
	}
	_, next, err := s.Update(ctx, x.ID, InboundPatch{SNI443: &yes})
	if err != nil || !routed(t, next) || next.Port == "443" || next.Port != strconv.Itoa(SpareLo) {
		t.Fatalf("moved off 443: %s %v", next.Port, err)
	}
	if _, _, err := s.Update(ctx, x.ID, InboundPatch{Port: ptr("443")}); !errors.Is(err, ErrSNI443Port) {
		t.Fatalf("a routed inbound moved onto 443: %v", err)
	}
	// One left on 443 from before (an older panel's) keeps it through another edit.
	if _, err := st.Q.UpdateInbound(ctx, db.UpdateInboundParams{Port: "443", Enabled: next.Enabled, Config: next.Config, DisplayName: next.DisplayName, UpdatedAt: now.Unix(), ID: x.ID}); err != nil {
		t.Fatal(err)
	}
	if _, after, err := s.Update(ctx, x.ID, InboundPatch{DisplayName: ptr("XHTTP 443")}); err != nil || after.Port != "443" {
		t.Fatalf("an older routed inbound on 443: %s %v", after.Port, err)
	}
}

// With no site named a new REALITY inbound shows the node's own site under its domain; behind
// the router a name another inbound there holds is not taken again unless the router tells
// them apart by key. With no site of its own, a node whose router does that gives a new one
// the site its protocols show, else the stock site stays.
func TestCreateSiteWithNoneNamed(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	n := routerNode(t, st, now, "named", NodeModeAuto, false)
	port, err := ClaimSelfStealPort(ctx, st, n.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	site := SelfStealDest(port)
	first, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "vless_reality_xhttp"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, names := destOf(t, first.Config); dest != site || names[0] != "r.example.com" {
		t.Fatalf("the node's own site: %s %v", dest, names)
	}
	second, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "vless_reality_vision"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, _ := destOf(t, second.Config); dest != presets.DefaultDest {
		t.Fatalf("a name the router cannot share: %s", dest)
	}
	// On a port of its own the name is in nobody's way.
	no := false
	if own, err := s.Create(ctx, NewInbound{NodeID: n.ID, Preset: "vless_reality_grpc", SNI443: &no}); err != nil {
		t.Fatal(err)
	} else if dest, _ := destOf(t, own.Config); dest != site {
		t.Fatalf("on a port of its own: %s", dest)
	}
	byKey := routerNode(t, st, now, "by-key", NodeModeAuto, true)
	port, err = ClaimSelfStealPort(ctx, st, byKey.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, preset := range []string{"vless_reality_xhttp", "vless_reality_vision"} {
		in, err := s.Create(ctx, NewInbound{NodeID: byKey.ID, Preset: preset})
		if err != nil {
			t.Fatal(err)
		}
		if dest, _ := destOf(t, in.Config); dest != SelfStealDest(port) {
			t.Fatalf("%s by key: %s", preset, dest)
		}
	}

	// A node with no site of its own: by key it takes the site its protocols show.
	plain := routerNode(t, st, now, "plain", NodeModeAuto, true)
	shown, err := s.Create(ctx, NewInbound{NodeID: plain.ID, Preset: "trojan_reality", Dest: "shop.example.net:443"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, _ := destOf(t, shown.Config); dest != "shop.example.net:443" {
		t.Fatalf("the admin's site: %s", dest)
	}
	inherits, err := s.Create(ctx, NewInbound{NodeID: plain.ID, Preset: "vless_reality_grpc"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, names := destOf(t, inherits.Config); dest != "shop.example.net:443" || names[0] != "shop.example.net" {
		t.Fatalf("the node's site: %s %v", dest, names)
	}
	if err := st.Q.SetNodeSNIByKey(ctx, db.SetNodeSNIByKeyParams{SniByKey: 0, UpdatedAt: now.Unix(), ID: plain.ID}); err != nil {
		t.Fatal(err)
	}
	if stock, err := s.Create(ctx, NewInbound{NodeID: plain.ID, Preset: "vless_reality_vision"}); err != nil {
		t.Fatal(err)
	} else if dest, _ := destOf(t, stock.Config); dest != presets.DefaultDest {
		t.Fatalf("without the key: %s", dest)
	}
}

// A site named by address takes the name its clients send; an address with no name is
// refused, as an edit refuses it.
func TestCreateSiteByAddress(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	_, s := inbounds(t, &now, nil)
	ctx := context.Background()
	in, err := s.Create(ctx, NewInbound{Preset: "trojan_reality", Dest: "198.51.100.7:443", ServerName: "shop.example.net"})
	if err != nil {
		t.Fatal(err)
	}
	if dest, names := destOf(t, in.Config); dest != "198.51.100.7:443" || names[0] != "shop.example.net" {
		t.Fatalf("by address: %s %v", dest, names)
	}
	var edit *EditError
	if _, err := s.Create(ctx, NewInbound{Preset: "trojan_reality", Dest: "198.51.100.7:443"}); !errors.As(err, &edit) || edit.Err.Code != "reality_sni" {
		t.Fatalf("an address with no name: %v", err)
	}
}

// A new inbound may leave through the node's WARP or another node from the start; the exit's
// chain is checked as for an edit, and the exit gets its relay.
func TestCreateWithAnExit(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	exit := remoteWithDomain(t, st, now, "X", "198.51.100.40", "")
	in, err := s.Create(ctx, NewInbound{Preset: "trojan_reality", Outbound: "node", ExitNodeID: exit})
	if err != nil {
		t.Fatal(err)
	}
	if !in.ExitNodeID.Valid || in.ExitNodeID.Int64 != exit || in.Outbound != "direct" {
		t.Fatalf("through node %d: %+v", exit, in)
	}
	if _, err := st.Q.GetNodeRelay(ctx, exit); err != nil {
		t.Fatalf("the exit's relay: %v", err)
	}
	if warp, err := s.Create(ctx, NewInbound{Preset: "anytls", Outbound: "warp"}); err != nil || warp.Outbound != "warp" || warp.ExitNodeID.Valid {
		t.Fatalf("through WARP: %+v %v", warp, err)
	}
	if _, err := s.Create(ctx, NewInbound{Preset: "anytls", Outbound: "node"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no exit named: %v", err)
	}
	if _, err := s.Create(ctx, NewInbound{Preset: "anytls", Outbound: "node", ExitNodeID: 1}); !errors.Is(err, ErrExitSelf) {
		t.Fatalf("itself as the exit: %v", err)
	}
}

// An admin's own template marked for the router keeps the mark, and so leaves 443 to the
// router; the admin's no takes the mark off.
func TestCreateOwnTemplateMarkedForTheRouter(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	st, s := inbounds(t, &now, nil)
	ctx := context.Background()
	id := remoteWithDomain(t, st, now, "own", "198.51.100.50", "")
	marked := "type: anytls\nmikan:\n  sni443: true\n"
	in, err := s.Create(ctx, NewInbound{NodeID: id, Preset: presets.Custom, Config: marked, Port: "443"})
	if err != nil {
		t.Fatal(err)
	}
	if !routed(t, in) || in.Port == "443" {
		t.Fatalf("marked: behind the router %v on %s", routed(t, in), in.Port)
	}
	no := false
	in, err = s.Create(ctx, NewInbound{NodeID: id, Preset: presets.Custom, Config: marked, Port: "443", SNI443: &no})
	if err != nil {
		t.Fatal(err)
	}
	if routed(t, in) || in.Port != "443" {
		t.Fatalf("the admin's no: behind the router %v on %s", routed(t, in), in.Port)
	}
}
