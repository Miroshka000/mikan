package routing

import (
	"slices"
	"strconv"
	"strings"

	"mikan/internal/proto"
	"mikan/internal/sub/model"
)

// The own rules' targets of servers (a node, an inbound, a protocol) each make a group, one
// for every rule to the target: the client's servers of it to pick from, and the main group
// to fall back on. Its name is the target's with a pin (pinName), and stays as long as the
// node, the inbound or the protocol is named so: the app keeps the server picked in it.

// pinPrefix starts the name of a group of an own rule's target.
const pinPrefix = "📌 "

// pinGroups add the group of each target of servers of own, once per target, under a name
// no group or proxy has (taken, in lower case: a number after it when it is). A target the
// client has no server of makes none and is Empty.
func (gs *Groups) pinGroups(ps []model.Proxy, nodes []model.Node, own []Rule, taken map[string]bool) {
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
		name := free(pinName(t, members, nodes), taken)
		taken[strings.ToLower(name)] = true
		gs.List = append(gs.List, model.Group{Name: name, Type: model.Select, Members: append(members, gs.Main)})
		gs.pinned[t], gs.Pins[name] = name, t
	}
}

// pinName is the name of the group of t, of the servers members: the node's name, the first
// of the inbound's servers (its first address) or the protocol's title, after pinPrefix.
func pinName(t Target, members []string, nodes []model.Node) string {
	name := t.Ref()
	switch t.Kind {
	case ToNode:
		if i := slices.IndexFunc(nodes, func(n model.Node) bool { return n.ID == t.Node }); i >= 0 && nodes[i].Name != "" {
			name = nodes[i].Name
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
