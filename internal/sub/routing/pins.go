package routing

import (
	"slices"
	"strconv"
	"strings"

	"mikan/internal/proto"
	"mikan/internal/sub/model"
	"mikan/internal/textutil"
)

// The own rules' targets of servers (a node, an inbound, a protocol) each make a group, one
// for every rule to the target: the client's servers of it to pick from, and the main group
// to fall back on. Its name is the target's with a pin (pinName), and stays as long as the
// node, the inbound or the protocol is named so: the app keeps the server picked in it.

// pinPrefix starts the name of a group of an own rule's target.
const pinPrefix = "📌 "

// The name of the panel's own node, which has none until the admin gives it one, by the
// profile's language: the routing page calls it so (settings.routesThisServer).
const (
	panelServerRU = "Сервер панели"
	panelServerEN = "Panel server"
)

// pinGroups add the group of each target of servers of own, once per target, under a name
// no group or proxy has (taken, in lower case: a number after it when it is). A target the
// client has no server of makes none and is Empty.
func (gs *Groups) pinGroups(ps []model.Proxy, nodes []model.Node, own []Rule, taken map[string]bool, lang string) {
	for _, r := range own {
		t := r.To
		if !t.Servers() || gs.pinned[t] != "" || slices.Contains(gs.Empty, t) {
			continue
		}
		members := t.members(ps)
		if len(members) == 0 {
			gs.empty(t)
			continue
		}
		name := free(pinName(t, members, nodes, lang), taken)
		taken[strings.ToLower(name)] = true
		gs.List = append(gs.List, model.Group{Name: name, Type: model.Select, Members: append(members, gs.Main)})
		gs.pinned[t], gs.Pins[name] = name, t
	}
}

// pinName is the name of the group of t, of the servers members: the node's name, the first
// of the inbound's servers (its first address) or the protocol's title, after pinPrefix.
func pinName(t Target, members []string, nodes []model.Node, lang string) string {
	name := t.Ref()
	switch t.Kind {
	case ToNode:
		i := slices.IndexFunc(nodes, func(n model.Node) bool { return n.ID == t.Node })
		switch {
		case i < 0:
		case nodes[i].Name != "":
			name = nodes[i].Name
		// A node added to the panel takes a name; the panel's own node has none until the admin
		// gives it one, and no hosts of its own (model.Node.Hosts).
		case len(nodes[i].Hosts) == 0 && textutil.Lang(lang).En():
			name = panelServerEN
		case len(nodes[i].Hosts) == 0:
			name = panelServerRU
		}
	case ToInbound:
		name = members[0]
	case ToProto:
		if s, ok := proto.SchemaOf(t.Proto); ok {
			name = s.Title
		}
	}
	return pinPrefix + groupName(name)
}

// free is name, or name with the first number from 2 that no name taken has.
func free(name string, taken map[string]bool) string {
	out := name
	for i := 2; taken[strings.ToLower(out)]; i++ {
		out = name + " " + strconv.Itoa(i)
	}
	return out
}
