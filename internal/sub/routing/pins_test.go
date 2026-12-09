package routing

import (
	"slices"
	"testing"

	"mikan/internal/sub/model"
)

// The own rules' targets of servers make a group each, one for every rule to it: the
// client's servers of the target and the main group, named after the node, the inbound's
// first server or the protocol. A target the client has nothing of makes none: its rules go
// to the main group, and the preview tells of it.
func TestPinGroups(t *testing.T) {
	ps := []model.Proxy{
		{Name: "🇳🇱 VLESS", Node: 1, Inbound: 10, Type: "vless"}, {Name: "🇳🇱 VLESS 2", Node: 1, Inbound: 10, Type: "vless"},
		{Name: "🇳🇱 Hysteria2", Node: 1, Inbound: 11, Type: "hysteria2"}, {Name: "🇺🇸 Hysteria2", Node: 2, Inbound: 20, Type: "hysteria2"},
	}
	nodes := []model.Node{{ID: 1, Name: "🇳🇱 Нидерланды"}, {ID: 2, Name: "🇺🇸 США"}}
	g := model.GroupNames{Main: "VPN", Auto: "Авто"}
	own, err := ParseRules("PROCESS-NAME,Telegram.exe,node:2\nDOMAIN,a.com,proto:hysteria2\nOR,((DOMAIN,b.com),(DOMAIN,c.com)),proto:hysteria2\n"+
		"DOMAIN,d.com,inbound:10\nDOMAIN,e.com,node:9\nDOMAIN,f.com,proto:tuic\nDOMAIN,g.com,node:9", g)
	if err != nil {
		t.Fatal(err)
	}
	gs := BuildGroups(ps, nodes, nil, g, Servers{}, Balance{Type: model.URLTest}, nil, own, "")
	byName := map[string]model.Group{}
	var names []string
	for _, x := range gs.List {
		byName[x.Name] = x
		names = append(names, x.Name)
	}
	if !slices.Equal(names, []string{"VPN", "Авто", "🇳🇱 Нидерланды", "🇺🇸 США", "📌 🇺🇸 США", "📌 Hysteria2", "📌 🇳🇱 VLESS", "PROXY"}) {
		t.Fatalf("groups: %q", names)
	}
	for name, members := range map[string][]string{
		"📌 🇺🇸 США":    {"🇺🇸 Hysteria2", "VPN"},
		"📌 Hysteria2": {"🇳🇱 Hysteria2", "🇺🇸 Hysteria2", "VPN"},
		"📌 🇳🇱 VLESS":  {"🇳🇱 VLESS", "🇳🇱 VLESS 2", "VPN"},
	} {
		if x := byName[name]; x.Type != model.Select || !slices.Equal(x.Members, members) {
			t.Errorf("%s: %+v", name, x)
		}
	}
	for i, want := range []string{"📌 🇺🇸 США", "📌 Hysteria2", "📌 Hysteria2", "📌 🇳🇱 VLESS", "VPN", "VPN", "VPN"} {
		if got := gs.Of(own[i].To, -1); got != want {
			t.Errorf("rule %d to %s: %q, want %q", i, own[i].To.Ref(), got, want)
		}
	}
	if !slices.Equal(gs.Empty, []Target{{Kind: ToNode, Node: 9}, {Kind: ToProto, Proto: "tuic"}}) {
		t.Fatalf("empty: %+v", gs.Empty)
	}
	notes := gs.EmptyNotes("mihomo")
	if len(notes) != 2 || notes[0] != (model.Note{Core: "mihomo", Subject: "node:9", Code: NoteTargetEmpty}) || notes[1].Subject != "proto:tuic" {
		t.Fatalf("notes: %+v", notes)
	}
	if gs.Pins["📌 Hysteria2"] != (Target{Kind: ToProto, Proto: "hysteria2"}) || len(gs.Pins) != 3 {
		t.Fatalf("pins: %+v", gs.Pins)
	}
	// A route of a target goes to its own group, named after the route, not the rules' one.
	if gs.Of(Target{Kind: ToProto, Proto: "hysteria2"}, 0) != "VPN" {
		t.Fatal("a route BuildGroups was not given goes to the main group")
	}
}

// The panel's own node has no name until the admin gives it one: its group is named as the
// routing page names that node, in the profile's language. A node without a name that is not
// the panel's (it has hosts of its own) keeps the target's ref.
func TestPinNameOfANodeWithoutName(t *testing.T) {
	ps := []model.Proxy{{Name: "VLESS", Node: 1, Inbound: 10, Type: "vless"}, {Name: "Hysteria2", Node: 2, Inbound: 20, Type: "hysteria2"}}
	nodes := []model.Node{{ID: 1}, {ID: 2, Hosts: []string{"203.0.113.2", ""}}}
	g := model.GroupNames{Main: "VPN", Auto: "Авто"}
	own, err := ParseRules("PROCESS-NAME,Telegram.exe,node:1\nDOMAIN,a.com,node:2", g)
	if err != nil {
		t.Fatal(err)
	}
	for lang, want := range map[string]string{"": "📌 Сервер панели", "ru": "📌 Сервер панели", "en": "📌 Panel server"} {
		gs := BuildGroups(ps, nodes, nil, g, Servers{}, Balance{Type: model.URLTest}, nil, own, lang)
		if got := gs.Of(own[0].To, -1); got != want {
			t.Errorf("lang %q: the panel's own node: %q, want %q", lang, got, want)
		}
		if got := gs.Of(own[1].To, -1); got != "📌 node:2" {
			t.Errorf("lang %q: a node of its own hosts: %q", lang, got)
		}
	}
}

// A routes' target of servers is a node's, an inbound's or a protocol's alike; a name a
// group or a proxy has takes a number.
func TestPinNames(t *testing.T) {
	ps := []model.Proxy{{Name: "📌 Hysteria2", Node: 1, Inbound: 3, Type: "hysteria2"}, {Name: "x", Node: 1, Inbound: 4, Type: "vless"}}
	g := model.GroupNames{Main: "VPN", Auto: "Авто"}
	routes := []Route{{Icon: "📺", Name: "YouTube", NameEN: "YouTube", Rules: []Match{{Type: "GEOSITE", Value: "youtube"}}, To: Target{Kind: ToInbound, Inbound: 4}},
		{Icon: "✈️", Name: "Telegram", NameEN: "Telegram", Rules: []Match{{Type: "GEOSITE", Value: "telegram"}}, To: Target{Kind: ToProto, Proto: "snell"}}}
	own := []Rule{{When: []Match{{Type: "DOMAIN", Value: "a.com"}}, To: Target{Kind: ToProto, Proto: "hysteria2"}}}
	gs := BuildGroups(ps, nil, nil, g, Servers{}, Balance{Type: model.URLTest}, routes, own, "")
	if got := gs.Of(routes[0].To, 0); got != "📺 YouTube" || !slices.Equal(gs.List[2].Members, []string{"x", "VPN"}) {
		t.Fatalf("a route to an inbound: %q %+v", got, gs.List)
	}
	if got := gs.Of(routes[1].To, 1); got != "VPN" || !slices.Contains(gs.Empty, routes[1].To) {
		t.Fatalf("a route to a protocol of no server: %q, empty %+v", got, gs.Empty)
	}
	if got := gs.Of(own[0].To, -1); got != "📌 Hysteria2 2" {
		t.Fatalf("a name a proxy has: %q", got)
	}
}
