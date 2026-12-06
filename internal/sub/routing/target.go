package routing

import (
	"strconv"
	"strings"

	"mikan/internal/proto"
	"mikan/internal/sub/model"
)

// Target is where a rule sends traffic, apart from any core's name for it: each core writes
// the main group, a policy or a group of the admin's own profile as it calls them.
type Target struct {
	Kind TargetKind
	// Node, Inbound and Proto are the servers a target of them names (ToNode, ToInbound,
	// ToProto): a node's, an inbound's (each address of it), or those of one protocol as the
	// panel's inbounds name it (vless, hysteria2…).
	Node, Inbound int64
	Proto         string
	// Group is the name of a group of the admin's own Clash profile (ToGroup): a profile of
	// its own names its groups itself.
	Group string
}

// TargetKind is what a Target is.
type TargetKind uint8

const (
	// ToMain is the main group, where the user picks a server.
	ToMain TargetKind = iota
	// ToAlias is the main group by the name Clash apps assume for it (model.AliasGroup): a
	// rule the admin wrote to PROXY stays to PROXY in a Clash profile.
	ToAlias
	ToAuto   // the automatic choice of a server
	ToDirect // past the tunnel
	ToReject // refused
	ToDrop   // dropped without an answer (REJECT-DROP)
	// ToNode, ToInbound and ToProto are a group of the client's servers the target names,
	// with the main group to fall back on (BuildGroups): a service or a rule sent to one
	// node, one inbound or one protocol.
	ToNode
	ToGroup // a group of an own profile, by name
	ToInbound
	ToProto
)

// The targets of a service or an own list as the settings keep them. The targets that name
// servers ("node:<id>", "inbound:<id>", "proto:<type>") are a service's and a rule's alike
// (ServerTarget).
const (
	TargetVPN     = "vpn"
	TargetDirect  = "direct"
	TargetBlock   = "block"
	targetNode    = "node:"
	targetInbound = "inbound:"
	targetProto   = "proto:"
)

// ServiceTarget is the target a service or an own list is stored with (TargetVPN,
// TargetDirect, TargetBlock, or one of ServerTarget); anything else is the main group.
func ServiceTarget(t string) Target {
	switch t {
	case TargetDirect:
		return Target{Kind: ToDirect}
	case TargetBlock:
		return Target{Kind: ToReject}
	}
	if st, ok := ServerTarget(t); ok {
		return st
	}
	return Target{Kind: ToMain}
}

// ServerTarget reads a target that names servers of the client's: "node:<id>", "inbound:<id>"
// (an id of digits, not 0) or "proto:<type>" of a protocol the panel has (proto.SchemaOf), the
// prefix and the type in any case. False for any other text. Whether the node or the inbound
// is there is the panel's to check on save: one deleted since goes to the main group.
func ServerTarget(s string) (Target, bool) {
	prefix, rest, ok := strings.Cut(s, ":")
	if !ok || rest == "" {
		return Target{}, false
	}
	switch kind := strings.ToLower(prefix) + ":"; kind {
	case targetProto:
		typ := strings.ToLower(rest)
		if _, known := proto.SchemaOf(typ); !known {
			return Target{}, false
		}
		return Target{Kind: ToProto, Proto: typ}, true
	case targetNode, targetInbound:
		if strings.Trim(rest, "0123456789") != "" {
			return Target{}, false
		}
		id, err := strconv.ParseInt(rest, 10, 64)
		if err != nil || id == 0 {
			return Target{}, false
		}
		if kind == targetNode {
			return Target{Kind: ToNode, Node: id}, true
		}
		return Target{Kind: ToInbound, Inbound: id}, true
	}
	return Target{}, false
}

// Servers says whether t names servers of the client's (ServerTarget).
func (t Target) Servers() bool {
	return t.Kind == ToNode || t.Kind == ToInbound || t.Kind == ToProto
}

// members are the names of the servers of ps t names, in their order: none for a target
// that names no servers.
func (t Target) members(ps []model.Proxy) []string {
	var out []string
	for _, x := range ps {
		if t.Kind == ToNode && x.Node == t.Node || t.Kind == ToInbound && x.Inbound == t.Inbound || t.Kind == ToProto && strings.EqualFold(x.Type, t.Proto) {
			out = append(out, x.Name)
		}
	}
	return out
}

// Ref is how the settings write a target of Servers ("node:5", "inbound:7",
// "proto:hysteria2"): what the preview's notes name. "" for any other target.
func (t Target) Ref() string {
	switch t.Kind {
	case ToNode:
		return targetNode + strconv.FormatInt(t.Node, 10)
	case ToInbound:
		return targetInbound + strconv.FormatInt(t.Inbound, 10)
	case ToProto:
		return targetProto + t.Proto
	}
	return ""
}
