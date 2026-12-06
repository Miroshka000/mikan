package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// routingKit is a store with the routing on it, names resolved by the kit's own table.
type routingKit struct {
	t     *testing.T
	ctx   context.Context
	st    *store.Store
	r     *Routing
	users *Users
	now   time.Time
	dns   map[string][]netip.Addr
	geo   *fakeGeo
}

func newRoutingKit(t *testing.T) *routingKit {
	k := &routingKit{t: t, ctx: context.Background(), now: time.Unix(1_800_000_000, 0), dns: map[string][]netip.Addr{}, geo: &fakeGeo{}}
	k.st, k.users, _ = setup(t, &k.now)
	k.r = &Routing{Store: k.st, Geo: k.geo, Now: func() time.Time { return k.now },
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			if a, ok := k.dns[host]; ok {
				return a, nil
			}
			return nil, fmt.Errorf("no such host %s", host)
		}}
	return k
}

func (k *routingKit) node(name string) db.Node {
	k.t.Helper()
	n, err := k.st.Q.CreateNode(k.ctx, db.CreateNodeParams{Name: name, Address: "203.0.113.9:25305", PublicHost: "203.0.113.9",
		CreatedAt: k.now.Unix(), UpdatedAt: k.now.Unix()})
	if err != nil {
		k.t.Fatal(err)
	}
	return n
}

func (k *routingKit) exec(query string, args ...any) {
	k.t.Helper()
	if _, err := k.st.DB.ExecContext(k.ctx, query, args...); err != nil {
		k.t.Fatal(err)
	}
}

func (k *routingKit) outbound(in EgressOutboundInput) EgressOutbound {
	k.t.Helper()
	o, err := k.r.CreateOutbound(k.ctx, in)
	if err != nil {
		k.t.Fatal(err)
	}
	return o
}

func (k *routingKit) group(in EgressGroupInput) EgressGroup {
	k.t.Helper()
	g, err := k.r.CreateGroup(k.ctx, in)
	if err != nil {
		k.t.Fatal(err)
	}
	return g
}

func (k *routingKit) profile(name string) RoutingProfile {
	k.t.Helper()
	p, err := k.r.CreateProfile(k.ctx, RoutingProfileInput{Name: name})
	if err != nil {
		k.t.Fatal(err)
	}
	return p
}

func (k *routingKit) rule(profile int64, in RoutingRuleInput) RoutingRule {
	k.t.Helper()
	r, err := k.r.CreateRule(k.ctx, profile, in)
	if err != nil {
		k.t.Fatal(err)
	}
	return r
}

func (k *routingKit) assign(node int64, ps ...NodeProfile) {
	k.t.Helper()
	if _, err := k.r.SetNodeProfiles(k.ctx, node, ps); err != nil {
		k.t.Fatal(err)
	}
}

// relayKey says whether node src has its key at node exit's relay.
func (k *routingKit) relayKey(exit, src int64) bool {
	k.t.Helper()
	_, err := k.st.Q.GetRelayUser(k.ctx, db.GetRelayUserParams{ExitNodeID: exit, SrcNodeID: src})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		k.t.Fatal(err)
	}
	return err == nil
}

// fakeGeo is a panel's geo bases: categories with the hosts they hold, codes with their
// networks.
type fakeGeo struct {
	sites map[string][]string
	ips   map[string][]netip.Prefix
}

func (g *fakeGeo) Loaded(kind string) bool {
	if kind == nodeapi.GeoSite {
		return g.sites != nil
	}
	return g.ips != nil
}

func (g *fakeGeo) Known(kind, name string) bool {
	if kind == nodeapi.GeoSite {
		list, _, _ := strings.Cut(name, "@")
		_, ok := g.sites[list]
		return ok
	}
	_, ok := g.ips[name]
	return ok
}

func (g *fakeGeo) MatchSite(name, host string) bool { return slices.Contains(g.sites[name], host) }

func (g *fakeGeo) MatchIP(code string, ip netip.Addr) bool {
	return slices.ContainsFunc(g.ips[code], func(p netip.Prefix) bool { return p.Contains(ip) })
}

func (g *fakeGeo) Asset(string) (nodeapi.GeoAsset, bool) { return nodeapi.GeoAsset{}, false }

var socksIn = EgressOutboundInput{Name: "Socks", Type: "socks5", Server: "proxy.example.net", Port: 1080,
	Config: nodeapi.ExtSettings{Username: "u"}, Secret: "s3cret-pass", Enabled: true}

// The secret of an external proxy is the nodes' alone: no list or answer of the pages holds
// it, an update that leaves it empty keeps it, a change of type or clear_secret drops it.
func TestRoutingOutboundSecret(t *testing.T) {
	k := newRoutingKit(t)
	o := k.outbound(socksIn)
	if !o.HasSecret || o.Server != "proxy.example.net" || o.Config.Username != "u" || o.CreatedAt != k.now.Unix() {
		t.Fatalf("created %+v", o)
	}
	list, err := k.r.ListOutbounds(k.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{o, list} {
		if raw, _ := json.Marshal(v); strings.Contains(string(raw), "s3cret-pass") {
			t.Fatalf("the secret in %s", raw)
		}
	}
	keep := socksIn
	keep.Secret, keep.Name, keep.Port = "", "Socks 2", 1081
	if o, err = k.r.UpdateOutbound(k.ctx, o.ID, keep); err != nil || !o.HasSecret || o.Port != 1081 {
		t.Fatalf("an update without the secret: %+v %v", o, err)
	}
	if s, err := k.r.OutboundSecret(k.ctx, o.ID); err != nil || s.Secret != "s3cret-pass" || s.Name != "Socks 2" {
		t.Fatalf("the secret kept: %+v %v", s, err)
	}
	other := keep
	other.Type, other.Config = "shadowsocks", nodeapi.ExtSettings{Cipher: "aes-256-gcm"}
	_, err = k.r.UpdateOutbound(k.ctx, o.ID, other)
	wantRoutingErr(t, err, "secret", codeExtSecret, nil)
	clear := keep
	clear.ClearSecret = true
	_, err = k.r.UpdateOutbound(k.ctx, o.ID, clear)
	wantRoutingErr(t, err, "secret", codeExtSecret, nil) // a user name needs its password
	clear.Config.Username = ""
	if o, err = k.r.UpdateOutbound(k.ctx, o.ID, clear); err != nil || o.HasSecret {
		t.Fatalf("cleared: %+v %v", o, err)
	}
	if _, err := k.r.UpdateOutbound(k.ctx, o.ID+100, socksIn); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an update of none: %v", err)
	}
	if _, err := k.r.OutboundSecret(k.ctx, o.ID+100); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the secret of none: %v", err)
	}
}

// What a proxy keeps is what NormalizeExt leaves of the form, and ExtFor hands the node the
// same.
func TestRoutingOutboundCanonical(t *testing.T) {
	k := newRoutingKit(t)
	in := EgressOutboundInput{Name: "V", Type: "vless", Server: " VLESS.Example.net. ", Port: 443, IPVersion: "dual", Enabled: true,
		Secret: "B9A8F4E6-1C2D-4E5F-8A9B-0C1D2E3F4A5B", Config: nodeapi.ExtSettings{TLS: true, SNI: "Front.Example.net", Username: "dropped",
			Cipher: "dropped", Network: "tcp", Flow: "xtls-rprx-vision", UDP: true}}
	o := k.outbound(in)
	want := nodeapi.ExtSettings{TLS: true, SNI: "front.example.net", Flow: "xtls-rprx-vision", UDP: true}
	if o.Server != "vless.example.net" || o.IPVersion != "" || !reflect.DeepEqual(o.Config, want) {
		t.Fatalf("stored %+v", o)
	}
	s, err := k.r.OutboundSecret(k.ctx, o.ID)
	if err != nil {
		t.Fatal(err)
	}
	e := ExtFor(s)
	if e.Name != nodeapi.ExtName(o.ID) || e.Secret != "b9a8f4e6-1c2d-4e5f-8a9b-0c1d2e3f4a5b" || nodeapi.CheckExt(e, false) != "" {
		t.Fatalf("for the node %+v", e)
	}
	bad := in
	bad.Name, bad.Config.Fingerprint = "V2", "netscape"
	_, err = k.r.CreateOutbound(k.ctx, bad)
	wantRoutingErr(t, err, "config.fingerprint", codeExtInvalid, nil)
	bad = in
	bad.Name, bad.Secret = "V2", "not-a-uuid"
	_, err = k.r.CreateOutbound(k.ctx, bad)
	wantRoutingErr(t, err, "secret", codeExtSecret, nil)
	_, err = k.r.CreateOutbound(k.ctx, in)
	wantRoutingErr(t, err, "name", codeNameTaken, nil)
}

// A proxy's server leads to the internet: no local or private address, no name the panel
// finds one behind. A name that does not resolve here is left to the node.
func TestRoutingOutboundServerIsPublic(t *testing.T) {
	k := newRoutingKit(t)
	k.dns["inside.example.net"] = []netip.Addr{netip.MustParseAddr("198.51.100.3"), netip.MustParseAddr("127.0.0.1")}
	k.dns["meta.example.net"] = []netip.Addr{netip.MustParseAddr("169.254.169.254")}
	k.dns["out.example.net"] = []netip.Addr{netip.MustParseAddr("198.51.100.3")}
	for _, server := range []string{"127.0.0.1", "10.0.0.5", "::1", "fd00::1", "169.254.169.254", "localhost", "intranet",
		"inside.example.net", "meta.example.net", "a.example.net,DIRECT"} {
		in := socksIn
		in.Server = server
		_, err := k.r.CreateOutbound(k.ctx, in)
		wantRoutingErr(t, err, "server", codeExtServer, server)
	}
	for i, server := range []string{"out.example.net", "nowhere.example.net", "198.51.100.3"} {
		in := socksIn
		in.Name, in.Server = fmt.Sprint("ok ", i), server
		if _, err := k.r.CreateOutbound(k.ctx, in); err != nil {
			t.Errorf("%s: %v", server, err)
		}
	}
}

// A group names what is there: its nodes and external proxies, each once, a test URL to the
// internet; what the API leaves out is the nodes' default.
func TestRoutingGroups(t *testing.T) {
	k := newRoutingKit(t)
	a := k.node("A")
	o := k.outbound(socksIn)
	k.dns["probe.example.net"] = []netip.Addr{netip.MustParseAddr("10.1.2.3")}
	in := EgressGroupInput{Name: "EU", Strategy: "url-test", Members: []string{fmt.Sprint("node:", a.ID), fmt.Sprint("ext:", o.ID), "warp", "direct"}, Enabled: true}
	g := k.group(in)
	if g.IntervalSec != 300 || g.ToleranceMs != 50 || g.LBStrategy != "consistent-hashing" || g.TestURL != "" || len(g.Members) != 4 {
		t.Fatalf("created %+v", g)
	}
	for _, c := range []struct {
		change func(*EgressGroupInput)
		field  string
		code   string
		value  any
	}{
		{func(in *EgressGroupInput) { in.Members = []string{"node:999"} }, "members", codeGroupMember, "node:999"},
		{func(in *EgressGroupInput) { in.Members = []string{"ext:999"} }, "members", codeGroupMember, "ext:999"},
		{func(in *EgressGroupInput) { in.Members = nil }, "members", codeGroupEmpty, nil},
		{func(in *EgressGroupInput) { in.TestURL = "http://127.0.0.1/" }, "test_url", codeGroupTestURL, "http://127.0.0.1/"},
		{func(in *EgressGroupInput) { in.TestURL = "https://user:pw@cp.example.net/" }, "test_url", codeGroupTestURL, "https://user:pw@cp.example.net/"},
		{func(in *EgressGroupInput) { in.TestURL = "https://probe.example.net/204" }, "test_url", codeGroupTestURL, "https://probe.example.net/204"},
		{func(in *EgressGroupInput) { in.Name = "EU" }, "name", codeNameTaken, nil},
	} {
		next := in
		next.Name = "Other"
		c.change(&next)
		_, err := k.r.CreateGroup(k.ctx, next)
		wantRoutingErr(t, err, c.field, c.code, c.value)
	}
	in.TestURL, in.IntervalSec, in.Strategy = "HTTPS://CP.Example.net/generate_204", 10, "load-balance"
	g, err := k.r.UpdateGroup(k.ctx, g.ID, in)
	if err != nil || g.TestURL != "https://cp.example.net/generate_204" || g.IntervalSec != 30 || g.Strategy != "load-balance" {
		t.Fatalf("updated %+v %v", g, err)
	}
	if _, err := k.r.UpdateGroup(k.ctx, g.ID+100, in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an update of none: %v", err)
	}
}

// A rule names what is there and what the panel's bases know; a new one goes last, and the
// rest close up when one goes.
func TestRoutingRules(t *testing.T) {
	k := newRoutingKit(t)
	p := k.profile("Main")
	first := k.rule(p.ID, RoutingRuleInput{Enabled: true, Name: "YouTube", Match: RuleMatch{DomainSuffixes: []string{"youtube.com"}}, TargetKind: TargetDirect})
	second := k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DstPorts: []string{"22"}}, TargetKind: TargetReject})
	third := k.rule(p.ID, RoutingRuleInput{Enabled: false, Match: RuleMatch{Geosites: []string{"netflix"}}, TargetKind: TargetWarp})
	if first.Sort != 1 || second.Sort != 2 || third.Sort != 3 {
		t.Fatalf("sorts %d %d %d", first.Sort, second.Sort, third.Sort)
	}
	// The geo bases are asked when the rule is on: one that is off waits for its base.
	third.Enabled = true
	_, err := k.r.UpdateRule(k.ctx, p.ID, third.ID, ruleInput(third))
	wantRoutingErr(t, err, "match.geosites", codeGeoMissing, nodeapi.GeoSite)
	k.geo.sites = map[string][]string{"youtube": {"youtube.com"}}
	_, err = k.r.UpdateRule(k.ctx, p.ID, third.ID, ruleInput(third))
	wantRoutingErr(t, err, "match.geosites", codeGeoUnknown, "netflix")
	third.Match.Geosites = []string{"youtube@ads"}
	if third, err = k.r.UpdateRule(k.ctx, p.ID, third.ID, ruleInput(third)); err != nil {
		t.Fatalf("a known list with an attribute: %v", err)
	}
	_, err = k.r.CreateRule(k.ctx, p.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{GeoIPs: []string{"ru"}}, TargetKind: TargetDirect})
	wantRoutingErr(t, err, "match.geoips", codeGeoMissing, nodeapi.GeoIP)
	if err := k.r.DeleteRule(k.ctx, p.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	got, err := k.r.GetProfile(k.ctx, p.ID)
	if err != nil || len(got.Rules) != 2 || got.Rules[0].ID != first.ID || got.Rules[1].ID != third.ID || got.Rules[1].Sort != 2 {
		t.Fatalf("after a delete: %+v %v", got.Rules, err)
	}
	if err := k.r.DeleteRule(k.ctx, p.ID, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a rule deleted twice: %v", err)
	}
	if _, err := k.r.UpdateRule(k.ctx, p.ID+1, first.ID, ruleInput(first)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a rule of another profile: %v", err)
	}
	if _, err := k.r.CreateRule(k.ctx, p.ID+1, ruleInput(first)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a rule of no profile: %v", err)
	}
}

func ruleInput(r RoutingRule) RoutingRuleInput {
	return RoutingRuleInput{Enabled: r.Enabled, Name: r.Name, Match: r.Match, TargetKind: r.TargetKind, TargetID: r.TargetID, Note: r.Note}
}

// A rule's inbounds, clients, server groups, tariffs and target are there when it is saved.
func TestRoutingRuleRefs(t *testing.T) {
	k := newRoutingKit(t)
	p := k.profile("Main")
	ins, err := k.st.Q.ListInbounds(k.ctx)
	if err != nil || len(ins) == 0 {
		t.Fatalf("the seeded inbounds: %d %v", len(ins), err)
	}
	tariffs, err := k.st.Q.ListTariffs(k.ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, err := k.users.Create(k.ctx, CreateInput{Name: "client", TariffID: tariffs[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	g, err := k.st.Q.CreateGroup(k.ctx, db.CreateGroupParams{Name: "VIP", CreatedAt: k.now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	ok := RuleMatch{InboundIDs: []int64{ins[0].ID}, UserIDs: []int64{u.ID}, GroupIDs: []int64{g.ID}, TariffIDs: []int64{tariffs[0].ID}}
	k.rule(p.ID, RoutingRuleInput{Enabled: true, Match: ok, TargetKind: TargetDirect})
	for _, c := range []struct {
		m     RuleMatch
		field string
		code  string
	}{
		{RuleMatch{InboundIDs: []int64{ins[0].ID, 9999}}, "match.inbound_ids", codeMatchInbound},
		{RuleMatch{UserIDs: []int64{9999}}, "match.user_ids", codeMatchUser},
		{RuleMatch{GroupIDs: []int64{9999}}, "match.group_ids", codeMatchGroup},
		{RuleMatch{TariffIDs: []int64{9999}}, "match.tariff_ids", codeMatchTariff},
	} {
		_, err := k.r.CreateRule(k.ctx, p.ID, RoutingRuleInput{Enabled: true, Match: c.m, TargetKind: TargetDirect})
		wantRoutingErr(t, err, c.field, c.code, int64(9999))
	}
	for _, kind := range []string{TargetNode, TargetExt, TargetGroup} {
		_, err := k.r.CreateRule(k.ctx, p.ID, RoutingRuleInput{Enabled: true, TargetKind: kind, TargetID: 9999})
		wantRoutingErr(t, err, "target_id", codeTargetMissing, int64(9999))
	}
}

// What a profile may hold and a node may run is bounded.
func TestRoutingLimits(t *testing.T) {
	k := newRoutingKit(t)
	for i := range MaxRoutingProfiles {
		k.profile(fmt.Sprint("P", i))
	}
	_, err := k.r.CreateProfile(k.ctx, RoutingProfileInput{Name: "one more"})
	wantRoutingErr(t, err, "name", codeTooMany, MaxRoutingProfiles)
	ps := make([]NodeProfile, MaxNodeProfiles+1)
	for i := range ps {
		ps[i] = NodeProfile{ProfileID: int64(i + 1), Enabled: true}
	}
	_, err = k.r.SetNodeProfiles(k.ctx, 1, ps)
	wantRoutingErr(t, err, "profiles", codeTooMany, MaxNodeProfiles)
	_, err = k.r.SetNodeProfiles(k.ctx, 1, []NodeProfile{{ProfileID: 1}, {ProfileID: 1}})
	wantRoutingErr(t, err, "profiles", codeProfileDuplicate, int64(1))
	_, err = k.r.SetNodeProfiles(k.ctx, 1, []NodeProfile{{ProfileID: 1}, {ProfileID: 9999}})
	wantRoutingErr(t, err, "profiles", codeProfileMissing, int64(9999))
	if _, err := k.r.SetNodeProfiles(k.ctx, 9999, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the profiles of no node: %v", err)
	}
}

// A node, an external proxy, a group or a profile goes only when nothing names it: the refusal
// says what does.
func TestRoutingInUse(t *testing.T) {
	k := newRoutingKit(t)
	a, b := k.node("A"), k.node("B")
	o := k.outbound(socksIn)
	g := k.group(EgressGroupInput{Name: "EU", Strategy: "fallback", Members: []string{fmt.Sprint("node:", b.ID), fmt.Sprint("ext:", o.ID)}, Enabled: true})
	p := k.profile("Main")
	toB := k.rule(p.ID, RoutingRuleInput{Enabled: false, Name: "to B", TargetKind: TargetNode, TargetID: b.ID})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetGroup, TargetID: g.ID})
	toExt := k.rule(p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetExt, TargetID: o.ID})
	k.assign(a.ID, NodeProfile{ProfileID: p.ID, Enabled: true})

	refs, err := RoutingRefsToNode(k.ctx, k.st.Q, b.ID)
	want := []RoutingRef{{Kind: refRule, ID: toB.ID, Name: "Main / to B"}, {Kind: refGroup, ID: g.ID, Name: "EU"}}
	if err != nil || !reflect.DeepEqual(refs, want) {
		t.Fatalf("refs to B: %+v %v", refs, err)
	}
	if refs, err := RoutingRefsToNode(k.ctx, k.st.Q, a.ID); err != nil || len(refs) != 0 {
		t.Fatalf("A's own profiles are no refs: %+v %v", refs, err)
	}
	var inUse *RoutingInUseError
	err = k.r.DeleteOutbound(k.ctx, o.ID)
	if !errors.As(err, &inUse) || !reflect.DeepEqual(inUse.Refs, []RoutingRef{{Kind: refRule, ID: toExt.ID, Name: "Main / #3"}, {Kind: refGroup, ID: g.ID, Name: "EU"}}) {
		t.Fatalf("the proxy: %v", err)
	}
	if err := k.r.DeleteGroup(k.ctx, g.ID); !errors.As(err, &inUse) || len(inUse.Refs) != 1 || inUse.Refs[0].Name != "Main / #2" {
		t.Fatalf("the group: %v", err)
	}
	if err := k.r.DeleteProfile(k.ctx, p.ID); !errors.As(err, &inUse) || !reflect.DeepEqual(inUse.Refs, []RoutingRef{{Kind: refNode, ID: a.ID, Name: "A"}}) {
		t.Fatalf("the profile: %v", err)
	}
	k.assign(a.ID)
	if err := k.r.DeleteProfile(k.ctx, p.ID); err != nil {
		t.Fatalf("a profile no node runs: %v", err)
	}
	for _, del := range []func() error{
		func() error { return k.r.DeleteGroup(k.ctx, g.ID) },
		func() error { return k.r.DeleteOutbound(k.ctx, o.ID) },
	} {
		if err := del(); err != nil {
			t.Fatalf("with its rules gone: %v", err)
		}
	}
	if err := k.r.DeleteProfile(k.ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a profile deleted twice: %v", err)
	}
}

// A rule that sends a node's traffic to another node gives that node its relay and the source
// its key there when the rule, the group or the assignment is saved; a node's own node is the
// way straight out and needs none. A chain the cascade does not take refuses the save.
func TestRoutingRelays(t *testing.T) {
	k := newRoutingKit(t)
	a, b, c := k.node("A"), k.node("B"), k.node("C")
	p := k.profile("Via B")
	k.rule(p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetNode, TargetID: b.ID})
	k.assign(a.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	if !k.relayKey(b.ID, a.ID) {
		t.Fatal("A has no key at B's relay")
	}
	// B runs the same profile: its rule to itself is the way straight out.
	k.assign(b.ID, NodeProfile{ProfileID: p.ID, Enabled: true})
	if k.relayKey(b.ID, b.ID) {
		t.Fatal("B has a key at its own relay")
	}
	// C's relay goes on to A: a rule of A to C would come back, A → C → A.
	if _, err := EnsureRelay(k.ctx, k.st.Q, c, k.now, nil); err != nil {
		t.Fatal(err)
	}
	k.exec("UPDATE node_relays SET exit_node_id = $1 WHERE node_id = $2", a.ID, c.ID)
	_, err := k.r.CreateRule(k.ctx, p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetNode, TargetID: c.ID})
	wantRoutingErr(t, err, "target_id", codeExitCycle, "A → C")
	// A disabled exit refuses an assignment that would lead to it, and a rule saved off waits.
	q := k.profile("Via C")
	toC := k.rule(q.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetNode, TargetID: c.ID})
	k.exec("UPDATE nodes SET enabled = 0 WHERE id = $1", c.ID)
	_, err = k.r.SetNodeProfiles(k.ctx, b.ID, []NodeProfile{{ProfileID: q.ID, Enabled: true}})
	wantRoutingErr(t, err, "profiles", codeExitOff, "B → C")
	if _, err := k.r.SetNodeProfiles(k.ctx, b.ID, []NodeProfile{{ProfileID: q.ID, Enabled: false}}); err != nil {
		t.Fatalf("a profile assigned off: %v", err)
	}
	toC.Enabled = false
	if _, err := k.r.UpdateRule(k.ctx, q.ID, toC.ID, ruleInput(toC)); err != nil {
		t.Fatalf("a rule turned off: %v", err)
	}
	// A group's member is judged when the group is saved, for every node whose rules use it.
	g := k.group(EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{"direct"}, Enabled: true})
	k.rule(p.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetGroup, TargetID: g.ID})
	_, err = k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{fmt.Sprint("node:", c.ID), "direct"}, Enabled: true})
	wantRoutingErr(t, err, "members", codeExitOff, "A → C")
	if _, err := k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{fmt.Sprint("node:", c.ID)}}); err != nil {
		t.Fatalf("a group turned off: %v", err)
	}
	if k.relayKey(c.ID, a.ID) {
		t.Fatal("a refused or disabled way gave A a key at C")
	}
}

// The nodes' sync reads a node's routing: the enabled rules of its enabled profiles in its
// order, and the groups and external proxies they reach, enabled or not, with the secrets.
func TestLoadNodeRouting(t *testing.T) {
	k := newRoutingKit(t)
	a, b := k.node("A"), k.node("B")
	o1 := k.outbound(socksIn)
	off := socksIn
	off.Name, off.Enabled, off.Secret = "Off", false, "other-pass"
	o2 := k.outbound(off)
	unused := socksIn
	unused.Name = "Unused"
	k.outbound(unused)
	g := k.group(EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{fmt.Sprint("ext:", o2.ID), fmt.Sprint("node:", b.ID)}})
	first, second, third := k.profile("First"), k.profile("Second"), k.profile("Third")
	r1 := k.rule(second.ID, RoutingRuleInput{Enabled: true, Match: RuleMatch{DstPorts: []string{"443"}}, TargetKind: TargetGroup, TargetID: g.ID})
	k.rule(second.ID, RoutingRuleInput{Enabled: false, TargetKind: TargetReject})
	r2 := k.rule(first.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetExt, TargetID: o1.ID})
	k.rule(third.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetNode, TargetID: b.ID})
	k.assign(a.ID, NodeProfile{ProfileID: second.ID, Enabled: true}, NodeProfile{ProfileID: third.ID}, NodeProfile{ProfileID: first.ID, Enabled: true})

	nr, err := LoadNodeRouting(k.ctx, k.st.Q, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{}
	for _, r := range nr.Rules {
		ids = append(ids, r.ID)
	}
	if !reflect.DeepEqual(ids, []int64{r1.ID, r2.ID}) || !reflect.DeepEqual(nr.Rules[0].Match.DstPorts, []string{"443"}) {
		t.Fatalf("rules %+v", nr.Rules)
	}
	if len(nr.Groups) != 1 || nr.Groups[g.ID].Name != "G" || len(nr.Outbounds) != 2 ||
		nr.Outbounds[o1.ID].Secret != "s3cret-pass" || nr.Outbounds[o2.ID].Secret != "other-pass" || nr.Outbounds[o2.ID].Enabled {
		t.Fatalf("groups %+v outbounds %+v", nr.Groups, nr.Outbounds)
	}
	if nr, err := LoadNodeRouting(k.ctx, k.st.Q, b.ID); err != nil || len(nr.Rules) != 0 || nr.Groups == nil || nr.Outbounds == nil {
		t.Fatalf("a node without routing: %+v %v", nr, err)
	}
	// The disabled group leads nowhere; the third profile is off.
	exits, err := RoutingExits(k.ctx, k.st.Q)
	if err != nil || len(exits) != 0 {
		t.Fatalf("exits %v %v", exits, err)
	}
	if _, err := k.r.UpdateGroup(k.ctx, g.ID, EgressGroupInput{Name: "G", Strategy: "fallback", Members: []string{fmt.Sprint("ext:", o2.ID), fmt.Sprint("node:", b.ID), fmt.Sprint("node:", a.ID)}, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	k.assign(b.ID, NodeProfile{ProfileID: second.ID, Enabled: true})
	exits, err = RoutingExits(k.ctx, k.st.Q)
	if want := map[int64][]int64{a.ID: {b.ID}, b.ID: {a.ID}}; err != nil || !reflect.DeepEqual(exits, want) {
		t.Fatalf("exits %v %v, want %v", exits, err, want)
	}
}

// The pages list the profiles with their rules in order and the nodes that run them.
func TestRoutingListProfiles(t *testing.T) {
	k := newRoutingKit(t)
	a := k.node("A")
	p, q := k.profile("P"), k.profile("Q")
	r1 := k.rule(q.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetReject})
	r2 := k.rule(q.ID, RoutingRuleInput{Enabled: true, TargetKind: TargetDirect})
	k.assign(a.ID, NodeProfile{ProfileID: q.ID, Enabled: true})
	k.now = k.now.Add(time.Hour)
	renamed, err := k.r.UpdateProfile(k.ctx, q.ID, RoutingProfileInput{Name: "Q2", Description: "about"})
	if err != nil || renamed.Name != "Q2" || len(renamed.Rules) != 2 || len(renamed.Nodes) != 1 || renamed.UpdatedAt != k.now.Unix() {
		t.Fatalf("renamed %+v %v", renamed, err)
	}
	list, err := k.r.ListProfiles(k.ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	if list[0].ID != p.ID || len(list[0].Rules) != 0 || len(list[0].Nodes) != 0 || list[0].Rules == nil {
		t.Fatalf("P %+v", list[0])
	}
	if got := list[1]; got.Rules[0].ID != r1.ID || got.Rules[1].ID != r2.ID || !reflect.DeepEqual(got.Nodes, []ProfileNode{{NodeID: a.ID, Enabled: true}}) {
		t.Fatalf("Q %+v", got)
	}
	if got, err := k.r.NodeProfiles(k.ctx, a.ID); err != nil || !reflect.DeepEqual(got, []NodeProfile{{ProfileID: q.ID, Enabled: true}}) {
		t.Fatalf("A's profiles %+v %v", got, err)
	}
	if _, err := k.r.GetProfile(k.ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no profile: %v", err)
	}
}
