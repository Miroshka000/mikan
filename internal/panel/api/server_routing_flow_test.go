package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/db"
)

// The routing's pages on the domain as it is: what is saved, what is refused and what the
// nodes and the journal hear of it.

const (
	outboundsPath = "/api/v1/routing/outbounds"
	groupsPath    = "/api/v1/routing/groups"
	profilesPath  = "/api/v1/routing/profiles"
	extSecret     = "pa55-w0rd-of-the-proxy"
)

func pathOf(base string, id int64) string { return base + "/" + strconv.FormatInt(id, 10) }

func rulesPath(profile int64) string { return pathOf(profilesPath, profile) + "/rules" }

func nodeRoutingPath(node int64) string { return fmt.Sprintf("/api/v1/nodes/%d/routing", node) }

// extInput is a SOCKS5 proxy at proxy.example.com with a login and secret as its password.
func extInput(name, secret string) map[string]any {
	return map[string]any{"name": name, "type": "socks5", "server": "proxy.example.com", "port": 1080,
		"config": map[string]any{"username": "user", "udp": true}, "secret": secret, "enabled": true}
}

func (f *routingFixture) newOutbound(name string) domain.EgressOutbound {
	f.t.Helper()
	var o domain.EgressOutbound
	f.ok(http.MethodPost, outboundsPath, extInput(name, extSecret), http.StatusCreated, &o)
	return o
}

func (f *routingFixture) newProfile(name string) domain.RoutingProfile {
	f.t.Helper()
	var p domain.RoutingProfile
	f.ok(http.MethodPost, profilesPath, map[string]any{"name": name}, http.StatusCreated, &p)
	return p
}

func (f *routingFixture) newRule(profile int64, rule map[string]any) domain.RoutingRule {
	f.t.Helper()
	var r domain.RoutingRule
	f.ok(http.MethodPost, rulesPath(profile), rule, http.StatusCreated, &r)
	return r
}

// assign makes the profiles node runs ps, all enabled.
func (f *routingFixture) assign(node int64, ps ...int64) NodeRoutingView {
	f.t.Helper()
	list := []domain.NodeProfile{}
	for _, p := range ps {
		list = append(list, domain.NodeProfile{ProfileID: p, Enabled: true})
	}
	var v NodeRoutingView
	f.ok(http.MethodPut, nodeRoutingPath(node), map[string]any{"profiles": list}, http.StatusOK, &v)
	return v
}

// details are the refs of a 409 as the page lists them.
func details(p routingProblem) []string {
	var out []string
	for _, e := range p.Errors {
		out = append(out, fmt.Sprintf("%s=%v", e.Message, e.Value))
	}
	slices.Sort(out)
	return out
}

// fakeGeo is a panel's geo bases: the geosite categories it knows, and its files.
type fakeGeo struct {
	sites  map[string]bool
	assets map[string]nodeapi.GeoAsset
}

func (g *fakeGeo) Loaded(kind string) bool {
	_, ok := g.assets[kind]
	return ok
}

func (g *fakeGeo) Known(kind, name string) bool {
	return kind == nodeapi.GeoSite && g.sites[strings.SplitN(name, "@", 2)[0]]
}

func (g *fakeGeo) MatchSite(name, host string) bool        { return false }
func (g *fakeGeo) MatchIP(code string, ip netip.Addr) bool { return false }

func (g *fakeGeo) Asset(kind string) (nodeapi.GeoAsset, bool) {
	a, ok := g.assets[kind]
	return a, ok
}

// An external proxy's secret goes in and never comes out, neither in an answer nor in the
// journal: a change that leaves it empty keeps it, clear_secret drops it. The nodes hear of
// every change.
func TestRoutingOutboundSecretStaysIn(t *testing.T) {
	f := newRoutingFixture(t)
	ctx := context.Background()
	code, body := f.call(http.MethodPost, outboundsPath, extInput("EU socks", extSecret))
	if code != http.StatusCreated || strings.Contains(body, extSecret) || !strings.Contains(body, `"has_secret":true`) {
		t.Fatalf("create: %d %s", code, body)
	}
	o := f.newOutbound("US socks")
	if code, body := f.call(http.MethodGet, outboundsPath, nil); code != http.StatusOK || strings.Contains(body, extSecret) {
		t.Fatalf("list: %d %s", code, body)
	}
	// The form sends the proxy back without its secret: the saved one stays.
	in := extInput("US socks", "")
	in["port"] = 1081
	var got domain.EgressOutbound
	f.ok(http.MethodPatch, pathOf(outboundsPath, o.ID), in, http.StatusOK, &got)
	if !got.HasSecret || got.Port != 1081 {
		t.Fatalf("an update without the secret: %+v", got)
	}
	if saved, err := f.routing.OutboundSecret(ctx, o.ID); err != nil || saved.Secret != extSecret {
		t.Fatalf("the secret after an update without it: %q %v", saved.Secret, err)
	}
	// No login, no password: the saved one goes.
	in = extInput("US socks", "")
	in["config"], in["clear_secret"] = map[string]any{}, true
	f.ok(http.MethodPatch, pathOf(outboundsPath, o.ID), in, http.StatusOK, &got)
	if got.HasSecret {
		t.Fatalf("clear_secret kept it: %+v", got)
	}
	rows, err := f.st.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if strings.Contains(r.Details.String, extSecret) || strings.Contains(r.Details.String, "proxy.example.com") {
			t.Fatalf("the journal keeps the proxy's settings: %s %s", r.Action, r.Details.String)
		}
	}
	if f.audited("routing.outbound.create") != 2 || f.audited("routing.outbound.update") != 2 || *f.changed != 4 {
		t.Fatalf("journal %d/%d, nodes told %d times", f.audited("routing.outbound.create"), f.audited("routing.outbound.update"), *f.changed)
	}
	f.ok(http.MethodDelete, pathOf(outboundsPath, o.ID), nil, http.StatusNoContent, nil)
	f.refused(http.MethodDelete, pathOf(outboundsPath, o.ID), nil, http.StatusNotFound, "not_found")
	f.refused(http.MethodPatch, pathOf(outboundsPath, o.ID), extInput("US socks", extSecret), http.StatusNotFound, "not_found")
}

// What a proxy or a group's check dials must lead to the internet: a private address, a local
// name or a name that leads into the panel's own network is refused before anything is saved.
func TestRoutingRefusesInsideAddresses(t *testing.T) {
	f := newRoutingFixture(t)
	for _, server := range []string{"127.0.0.1", "10.1.2.3", "localhost", "inside.example.com"} {
		in := extInput("inside", extSecret)
		in["server"] = server
		p := f.refused(http.MethodPost, outboundsPath, in, http.StatusUnprocessableEntity, "routing_ext_server")
		if p.Errors[0].Location != "body.server" {
			t.Fatalf("%s: %+v", server, p.Errors)
		}
	}
	for _, u := range []string{"http://10.0.0.1/", "https://inside.example.com/generate_204", "http://localhost:8080/"} {
		g := map[string]any{"name": "auto", "strategy": "url-test", "members": []string{"direct"}, "test_url": u, "enabled": true}
		p := f.refused(http.MethodPost, groupsPath, g, http.StatusUnprocessableEntity, "routing_group_test_url")
		if p.Errors[0].Location != "body.test_url" {
			t.Fatalf("%s: %+v", u, p.Errors)
		}
	}
	if code, body := f.call(http.MethodGet, outboundsPath, nil); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
		t.Fatalf("refused proxies were saved: %s", body)
	}
	if *f.changed != 0 {
		t.Fatal("refused changes told the nodes")
	}
}

// Profiles and their rules: saved, changed, ordered and deleted; empty lists are lists.
func TestRoutingProfilesAndRules(t *testing.T) {
	f := newRoutingFixture(t)
	for _, path := range []string{outboundsPath, groupsPath, profilesPath} {
		if code, body := f.call(http.MethodGet, path, nil); code != http.StatusOK || strings.TrimSpace(body) != "[]" {
			t.Fatalf("%s with none: %d %s", path, code, body)
		}
	}
	p := f.newProfile("EU")
	var renamed domain.RoutingProfile
	f.ok(http.MethodPatch, pathOf(profilesPath, p.ID), map[string]any{"name": "Europe", "description": "the EU's sites"}, http.StatusOK, &renamed)
	if renamed.Name != "Europe" || renamed.Rules == nil || renamed.Nodes == nil {
		t.Fatalf("renamed: %+v", renamed)
	}
	f.refused(http.MethodPost, profilesPath, map[string]any{"name": "Europe"}, http.StatusUnprocessableEntity, "routing_name_taken")
	r1 := f.newRule(p.ID, map[string]any{"enabled": true, "name": "ads", "match": map[string]any{"domain_suffixes": []string{"Ads.Example.com"}}, "target_kind": "reject"})
	r2 := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"ip_cidrs": []string{"203.0.113.0/24"}}, "target_kind": "direct"})
	if r1.Match.DomainSuffixes[0] != "ads.example.com" || r2.Sort != r1.Sort+1 {
		t.Fatalf("rules: %+v %+v", r1, r2)
	}
	bad := f.refused(http.MethodPost, rulesPath(p.ID), map[string]any{"enabled": true, "match": map[string]any{"domains": []string{"ok.example.com", "not a domain"}}, "target_kind": "reject"},
		http.StatusUnprocessableEntity, "routing_match_domain")
	if bad.Errors[0].Location != "body.match.domains" || bad.Errors[0].Value != "not a domain" {
		t.Fatalf("a bad domain: %+v", bad.Errors)
	}
	off := map[string]any{"enabled": false, "name": "ads", "match": map[string]any{"domain_suffixes": []string{"ads.example.com"}}, "target_kind": "reject"}
	var changed domain.RoutingRule
	f.ok(http.MethodPatch, pathOf(rulesPath(p.ID), r1.ID), off, http.StatusOK, &changed)
	if changed.Enabled {
		t.Fatalf("switched off: %+v", changed)
	}
	other := f.newProfile("US")
	f.refused(http.MethodPatch, pathOf(rulesPath(other.ID), r1.ID), off, http.StatusNotFound, "not_found")
	f.ok(http.MethodPut, rulesPath(p.ID)+"/order", map[string]any{"ids": []int64{r2.ID, r1.ID}}, http.StatusNoContent, nil)
	f.ok(http.MethodDelete, pathOf(rulesPath(p.ID), r2.ID), nil, http.StatusNoContent, nil)
	var list []domain.RoutingProfile
	f.ok(http.MethodGet, profilesPath, nil, http.StatusOK, &list)
	if len(list) != 2 || len(list[0].Rules) != 1 || list[0].Rules[0].ID != r1.ID || list[0].Rules[0].Enabled {
		t.Fatalf("profiles: %+v", list)
	}
	f.ok(http.MethodDelete, pathOf(profilesPath, other.ID), nil, http.StatusNoContent, nil)
	for action, n := range map[string]int{"routing.profile.create": 2, "routing.profile.update": 1, "routing.profile.delete": 1,
		"routing.rule.create": 2, "routing.rule.update": 1, "routing.rule.order": 1, "routing.rule.delete": 1} {
		if got := f.audited(action); got != n {
			t.Errorf("%s: %d in the journal, want %d", action, got, n)
		}
	}
	if *f.changed != 9 {
		t.Fatalf("the nodes were told %d times, want 9", *f.changed)
	}
}

// What a rule, a group or a node still names is not deleted: the 409 lists who names it, and
// the node of a rule stays with everything it had.
func TestRoutingInUse(t *testing.T) {
	f := newRoutingFixture(t)
	o := f.newOutbound("EU socks")
	var g domain.EgressGroup
	f.ok(http.MethodPost, groupsPath, map[string]any{"name": "EU-auto", "strategy": "fallback",
		"members": []string{"ext:" + strconv.FormatInt(o.ID, 10), "node:3", "direct"}, "enabled": true}, http.StatusCreated, &g)
	p := f.newProfile("EU")
	f.newRule(p.ID, map[string]any{"enabled": true, "name": "youtube", "match": map[string]any{"domain_suffixes": []string{"youtube.com"}}, "target_kind": "ext", "target_id": o.ID})
	f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{}, "target_kind": "group", "target_id": g.ID})
	f.assign(2, p.ID)

	pr := f.refused(http.MethodDelete, pathOf(outboundsPath, o.ID), nil, http.StatusConflict, "routing_in_use")
	if want := []string{"routing_ref_group=EU-auto", "routing_ref_rule=EU / youtube"}; !slices.Equal(details(pr), want) {
		t.Fatalf("an external proxy in use: %v, want %v", details(pr), want)
	}
	pr = f.refused(http.MethodDelete, pathOf(groupsPath, g.ID), nil, http.StatusConflict, "routing_in_use")
	if want := []string{"routing_ref_rule=EU / #2"}; !slices.Equal(details(pr), want) {
		t.Fatalf("a group in use: %v, want %v", details(pr), want)
	}
	pr = f.refused(http.MethodDelete, pathOf(profilesPath, p.ID), nil, http.StatusConflict, "routing_in_use")
	if want := []string{"routing_ref_node=far"}; !slices.Equal(details(pr), want) {
		t.Fatalf("a profile in use: %v, want %v", details(pr), want)
	}
	// A node a group goes out through is not deleted, and nothing of it changes on the way.
	relay, err := f.st.GetNodeRelay(context.Background(), 3)
	if err != nil {
		t.Fatalf("node 3 has no relay for node 2's group: %v", err)
	}
	pr = f.refused(http.MethodDelete, "/api/v1/nodes/3", nil, http.StatusConflict, "routing_in_use")
	if want := []string{"routing_ref_group=EU-auto"}; !slices.Equal(details(pr), want) {
		t.Fatalf("a node in use: %v, want %v", details(pr), want)
	}
	if after, err := f.st.GetNodeRelay(context.Background(), 3); err != nil || after != relay {
		t.Fatalf("the refused deletion changed node 3's relay: %+v %v", after, err)
	}
	if f.audited("node.delete") != 0 || f.audited("routing.outbound.delete") != 0 {
		t.Fatal("refused deletions went to the journal")
	}
}

// A node is deleted once the routing names it no more; a rule's target on its own counts.
func TestDeleteNodeTheRoutingNames(t *testing.T) {
	f := newRoutingFixture(t)
	p := f.newProfile("EU")
	r := f.newRule(p.ID, map[string]any{"enabled": false, "match": map[string]any{}, "target_kind": "node", "target_id": 3})
	pr := f.refused(http.MethodDelete, "/api/v1/nodes/3", nil, http.StatusConflict, "routing_in_use")
	if want := []string{"routing_ref_rule=EU / #1"}; !slices.Equal(details(pr), want) {
		t.Fatalf("a rule's node: %v, want %v", details(pr), want)
	}
	f.ok(http.MethodDelete, pathOf(rulesPath(p.ID), r.ID), nil, http.StatusNoContent, nil)
	f.ok(http.MethodDelete, "/api/v1/nodes/3", nil, http.StatusNoContent, nil)
}

// A node the routing names is deleted when the admin asks to take it out (detach, #475): it
// leaves its groups, and a rule whose way out it was leads to reject, on or off as it was. A
// group it was the last member of is left with none, and its rules block on the nodes. The
// rest of the routing stays as it was, and the journal names what changed.
func TestDeleteNodeDetachesTheRouting(t *testing.T) {
	f := newRoutingFixture(t)
	o := f.newOutbound("EU socks")
	ext := "ext:" + strconv.FormatInt(o.ID, 10)
	var shared, alone domain.EgressGroup
	f.ok(http.MethodPost, groupsPath, map[string]any{"name": "EU-auto", "strategy": "fallback",
		"members": []string{"node:3", ext}, "enabled": true}, http.StatusCreated, &shared)
	f.ok(http.MethodPost, groupsPath, map[string]any{"name": "third-only", "strategy": "fallback",
		"members": []string{"node:3"}, "enabled": true}, http.StatusCreated, &alone)
	p := f.newProfile("EU")
	suffix := func(s string) map[string]any { return map[string]any{"domain_suffixes": []string{s}} }
	toNode := f.newRule(p.ID, map[string]any{"enabled": true, "name": "youtube", "match": suffix("youtube.com"), "target_kind": "node", "target_id": 3})
	offToNode := f.newRule(p.ID, map[string]any{"enabled": false, "match": suffix("x.example"), "target_kind": "node", "target_id": 3})
	toShared := f.newRule(p.ID, map[string]any{"enabled": true, "match": suffix("a.example"), "target_kind": "group", "target_id": shared.ID})
	toAlone := f.newRule(p.ID, map[string]any{"enabled": true, "match": suffix("b.example"), "target_kind": "group", "target_id": alone.ID})
	direct := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{}, "target_kind": "direct"})
	f.assign(2, p.ID)

	// Without detach the refusal names it all, as before, and nothing changes.
	pr := f.refused(http.MethodDelete, "/api/v1/nodes/3", nil, http.StatusConflict, "routing_in_use")
	if want := []string{"routing_ref_group=EU-auto", "routing_ref_group=third-only", "routing_ref_rule=EU / #2", "routing_ref_rule=EU / youtube"}; !slices.Equal(details(pr), want) {
		t.Fatalf("a node in use: %v, want %v", details(pr), want)
	}
	changed := *f.changed
	f.ok(http.MethodDelete, "/api/v1/nodes/3?detach=true", nil, http.StatusNoContent, nil)
	if *f.changed == changed {
		t.Fatal("the nodes were not told")
	}
	if _, err := f.st.GetNode(context.Background(), 3); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("the node is still there: %v", err)
	}

	var profiles []domain.RoutingProfile
	f.ok(http.MethodGet, profilesPath, nil, http.StatusOK, &profiles)
	rules := map[int64]domain.RoutingRule{}
	for _, r := range profiles[0].Rules {
		rules[r.ID] = r
	}
	// The node's rules lead to reject, each on or off as it was.
	for _, was := range []domain.RoutingRule{toNode, offToNode} {
		if r := rules[was.ID]; r.Enabled != was.Enabled || r.TargetKind != domain.TargetReject || r.TargetID != 0 || len(r.Match.DomainSuffixes) != 1 {
			t.Fatalf("a rule to the node: %+v", r)
		}
	}
	if r := rules[toNode.ID]; r.Name != "youtube" || r.Sort != toNode.Sort {
		t.Fatalf("the rule to the node lost its name or place: %+v", r)
	}
	// The rest stay as they were, the rule to the group the node was the last of too.
	for _, want := range []domain.RoutingRule{toShared, toAlone, direct} {
		if r := rules[want.ID]; !r.Enabled || r.TargetKind != want.TargetKind || r.TargetID != want.TargetID {
			t.Fatalf("a rule the node was not the way out of changed: %+v, was %+v", r, want)
		}
	}
	var groups []domain.EgressGroup
	f.ok(http.MethodGet, groupsPath, nil, http.StatusOK, &groups)
	members := map[int64][]string{}
	for _, g := range groups {
		members[g.ID] = g.Members
	}
	if !slices.Equal(members[shared.ID], []string{ext}) || len(members[alone.ID]) != 0 {
		t.Fatalf("the groups' members: %v", members)
	}
	// What went to the node goes nowhere else: its rule and the empty group's both block,
	// while a rule switched off lets its traffic on to the next one, as before.
	for host, want := range map[string]struct {
		rule     int64
		outbound string
	}{"www.youtube.com": {toNode.ID, "REJECT"}, "b.example": {toAlone.ID, "REJECT"}, "x.example": {direct.ID, "DIRECT"}} {
		var res domain.RouteTestResult
		f.ok(http.MethodPost, "/api/v1/nodes/2/routing/test", map[string]any{"host": host, "port": 443, "network": "tcp"}, http.StatusOK, &res)
		if res.RuleID != want.rule || res.Outbound != want.outbound {
			t.Fatalf("%s: rule %d to %s, want rule %d to %s", host, res.RuleID, res.Outbound, want.rule, want.outbound)
		}
	}
	if f.audited("node.delete") != 1 {
		t.Fatal("the deletion is not in the journal")
	}
	rows, err := f.st.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	var entry struct {
		Dropped []domain.RoutingRef `json:"routing_dropped"`
	}
	for _, r := range rows {
		if r.Action == "node.delete" {
			if err := json.Unmarshal([]byte(r.Details.String), &entry); err != nil {
				t.Fatal(err)
			}
		}
	}
	var names []string
	for _, r := range entry.Dropped {
		names = append(names, r.Kind+"="+r.Name)
	}
	// It names what the refusal named, which the admin saw.
	slices.Sort(names)
	if want := []string{"group=EU-auto", "group=third-only", "rule=EU / #2", "rule=EU / youtube"}; !slices.Equal(names, want) {
		t.Fatalf("the journal: %v, want %v", names, want)
	}
}

// A node's rules that send its traffic through another node give that node a relay and the
// source its key there, or are refused with the chain's code and the two nodes' names; the
// node itself is its own way out, with no key.
func TestRoutingRelayChains(t *testing.T) {
	f := newRoutingFixture(t)
	ctx := context.Background()
	p := f.newProfile("EU")
	f.assign(2, p.ID)
	toThird := map[string]any{"enabled": true, "match": map[string]any{}, "target_kind": "node", "target_id": 3}
	// Node 3's relay goes on through node 2: node 2's traffic would come back to it.
	f.ok(http.MethodPatch, "/api/v1/nodes/3/cascade", map[string]any{"outbound": "node", "exit_node_id": 2}, http.StatusOK, nil)
	pr := f.refused(http.MethodPost, rulesPath(p.ID), toThird, http.StatusUnprocessableEntity, "routing_exit_cycle")
	if pr.Errors[0].Location != "body.target_id" || pr.Errors[0].Value != "far → third" {
		t.Fatalf("a cycle: %+v", pr.Errors)
	}
	f.ok(http.MethodPatch, "/api/v1/nodes/3/cascade", map[string]any{"outbound": "direct"}, http.StatusOK, nil)
	f.newRule(p.ID, toThird)
	users, err := f.st.ListRelayUsers(ctx, 3)
	if err != nil || !slices.ContainsFunc(users, func(u db.RelayUser) bool { return u.SrcNodeID == 2 }) {
		t.Fatalf("node 2 has no key at node 3's relay: %+v %v", users, err)
	}
	f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{}, "target_kind": "node", "target_id": 2})
	if users, err := f.st.ListRelayUsers(ctx, 2); err != nil || slices.ContainsFunc(users, func(u db.RelayUser) bool { return u.SrcNodeID == 2 }) {
		t.Fatalf("node 2 got a key at itself: %+v %v", users, err)
	}
	n, err := f.st.GetNode(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.UpdateNode(ctx, db.UpdateNodeParams{Name: n.Name, Address: n.Address, PublicHost: n.PublicHost, Enabled: 0, UpdatedAt: 2, ID: n.ID}); err != nil {
		t.Fatal(err)
	}
	pr = f.refused(http.MethodPost, rulesPath(p.ID), toThird, http.StatusUnprocessableEntity, "routing_exit_off")
	if pr.Errors[0].Value != "far → third" {
		t.Fatalf("a node switched off: %+v", pr.Errors)
	}
}

// cascadePath is node id's cascade.
func cascadePath(id int64) string { return fmt.Sprintf("/api/v1/nodes/%d/cascade", id) }

// A node's relay takes the node's rules, a new relay unless a loop or too long a chain comes of
// it: the cascade shows the switch, and whether the node runs a release that knows it. Switched
// on into a loop it is refused at body.rules with the two nodes' names, and nothing is written
// or journaled; a patch of the switch alone makes the relay of a node that has none.
func TestRelayTakesTheRules(t *testing.T) {
	f := newRoutingFixture(t)
	ctx := context.Background()
	ru := map[string]any{"domain_suffixes": []string{"example.ru"}}
	toThird, toFar := f.newProfile("to third"), f.newProfile("to far")
	f.newRule(toThird.ID, map[string]any{"enabled": true, "match": ru, "target_kind": "node", "target_id": 3})
	f.newRule(toFar.ID, map[string]any{"enabled": true, "match": ru, "target_kind": "node", "target_id": 2})
	// Third's relay, made for far, takes its rules; far's, made then for third, would send
	// third's traffic back to third, and does not.
	f.assign(2, toThird.ID)
	f.assign(3, toFar.ID)
	var far, third CascadeView
	f.ok(http.MethodGet, cascadePath(2), nil, http.StatusOK, &far)
	f.ok(http.MethodGet, cascadePath(3), nil, http.StatusOK, &third)
	if far.Relay == nil || far.Relay.Rules || third.Relay == nil || !third.Relay.Rules {
		t.Fatalf("far's relay %+v, third's %+v", far.Relay, third.Relay)
	}
	journaled := f.audited("node.cascade")
	pr := f.refused(http.MethodPatch, cascadePath(2), map[string]any{"rules": true}, http.StatusUnprocessableEntity, "routing_exit_cycle")
	if pr.Errors[0].Location != "body.rules" || pr.Errors[0].Value != "far → third" {
		t.Fatalf("a loop: %+v", pr.Errors)
	}
	if r, err := f.st.GetNodeRelay(ctx, 2); err != nil || r.Rules != 0 || f.audited("node.cascade") != journaled {
		t.Fatalf("a refused switch: %+v %v, journal %d", r, err, f.audited("node.cascade"))
	}
	f.ok(http.MethodPatch, cascadePath(3), map[string]any{"rules": false}, http.StatusOK, &third)
	f.ok(http.MethodPatch, cascadePath(2), map[string]any{"rules": true}, http.StatusOK, &far)
	if third.Relay.Rules || !far.Relay.Rules || f.audited("node.cascade") != journaled+2 {
		t.Fatalf("third's relay %+v, far's %+v, journal %d", third.Relay, far.Relay, f.audited("node.cascade"))
	}
	rows, err := f.st.ListAudit(ctx, db.ListAuditParams{BeforeID: 1 << 62, Lim: 1})
	if err != nil || len(rows) != 1 || !strings.Contains(rows[0].Details.String, `"rules":true`) {
		t.Fatalf("the journal: %+v %v", rows, err)
	}
	// The panel's own node has no relay: the switch alone makes it.
	var own CascadeView
	f.ok(http.MethodPatch, cascadePath(1), map[string]any{"rules": false}, http.StatusOK, &own)
	if own.Relay == nil || own.Relay.Rules {
		t.Fatalf("the panel's node: %+v", own.Relay)
	}
	// A remote node that reported a release from before the switch runs without it; the
	// panel's own node runs the panel's build, and a node that has not reported is not known to.
	old := nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: "0.5.3.1"}}
	f.nodes.health[1], f.nodes.health[2] = old, old
	f.ok(http.MethodGet, cascadePath(2), nil, http.StatusOK, &far)
	f.ok(http.MethodGet, cascadePath(1), nil, http.StatusOK, &own)
	f.ok(http.MethodGet, cascadePath(3), nil, http.StatusOK, &third)
	if !far.Relay.RulesOutdated || own.Relay.RulesOutdated || third.Relay.RulesOutdated {
		t.Fatalf("outdated: far %v, own %v, third %v", far.Relay.RulesOutdated, own.Relay.RulesOutdated, third.Relay.RulesOutdated)
	}
}

// A rule of GEOSITE or GEOIP needs the base on the panel, and a name the base has.
func TestRoutingGeoRules(t *testing.T) {
	f := newRoutingFixture(t)
	p := f.newProfile("EU")
	youtube := map[string]any{"enabled": true, "match": map[string]any{"geosites": []string{"youtube"}}, "target_kind": "reject"}
	pr := f.refused(http.MethodPost, rulesPath(p.ID), youtube, http.StatusUnprocessableEntity, "routing_geo_missing")
	if pr.Errors[0].Value != "geosite" {
		t.Fatalf("no base: %+v", pr.Errors)
	}
	f.routing.Geo = &fakeGeo{sites: map[string]bool{"youtube": true}, assets: map[string]nodeapi.GeoAsset{nodeapi.GeoSite: {SHA256: "ab", Size: 2}}}
	f.newRule(p.ID, youtube)
	pr = f.refused(http.MethodPost, rulesPath(p.ID), map[string]any{"enabled": true, "match": map[string]any{"geosites": []string{"no-such-list"}}, "target_kind": "reject"},
		http.StatusUnprocessableEntity, "routing_geo_unknown")
	if pr.Errors[0].Value != "no-such-list" {
		t.Fatalf("an unknown category: %+v", pr.Errors)
	}
	pr = f.refused(http.MethodPost, rulesPath(p.ID), map[string]any{"enabled": true, "match": map[string]any{"geoips": []string{"ru"}}, "target_kind": "reject"},
		http.StatusUnprocessableEntity, "routing_geo_missing")
	if pr.Errors[0].Value != "geoip" {
		t.Fatalf("no geoip base: %+v", pr.Errors)
	}
}

// A node's list of profiles names each once, and only profiles that are there.
func TestNodeRoutingProfilesOnceAndThere(t *testing.T) {
	f := newRoutingFixture(t)
	p := f.newProfile("EU")
	twice := []domain.NodeProfile{{ProfileID: p.ID, Enabled: true}, {ProfileID: p.ID}}
	pr := f.refused(http.MethodPut, nodeRoutingPath(2), map[string]any{"profiles": twice}, http.StatusUnprocessableEntity, "routing_profile_duplicate")
	if pr.Errors[0].Location != "body.profiles" || pr.Errors[0].Value != float64(p.ID) {
		t.Fatalf("twice: %+v", pr.Errors)
	}
	missing := []domain.NodeProfile{{ProfileID: p.ID, Enabled: true}, {ProfileID: p.ID + 7, Enabled: true}}
	pr = f.refused(http.MethodPut, nodeRoutingPath(2), map[string]any{"profiles": missing}, http.StatusUnprocessableEntity, "routing_profile_missing")
	if pr.Errors[0].Value != float64(p.ID+7) {
		t.Fatalf("missing: %+v", pr.Errors)
	}
	if *f.changed != 1 {
		t.Fatalf("refused lists told the nodes: %d", *f.changed)
	}
	v := f.assign(2, p.ID)
	if len(v.Profiles) != 1 || v.Profiles[0].ProfileID != p.ID || f.audited("node.routing.update") != 1 {
		t.Fatalf("assigned: %+v", v)
	}
}

// What the panel sees wrong with a node's routing besides what the node says: it does not
// answer, it is older than the routing while it has profiles, or it lacks a base its rules
// need.
func TestNodeRoutingWarnings(t *testing.T) {
	f := newRoutingFixture(t)
	f.routing.Geo = &fakeGeo{sites: map[string]bool{"youtube": true}, assets: map[string]nodeapi.GeoAsset{nodeapi.GeoSite: {SHA256: "ab", Size: 2}}}
	p := f.newProfile("EU")
	f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"geosites": []string{"youtube"}}, "target_kind": "reject"})
	codes := func(v NodeRoutingView) []string {
		out := []string{}
		for _, w := range v.Warnings {
			out = append(out, strings.TrimSuffix(w.Code+":"+w.Kind, ":"))
		}
		return out
	}
	if got := codes(f.assign(2, p.ID)); !slices.Equal(got, []string{warnNodeOffline}) {
		t.Fatalf("offline: %v", got)
	}
	view := func(hv nodesync.HealthView) []string {
		f.nodes.health[2] = hv
		var v NodeRoutingView
		f.ok(http.MethodGet, nodeRoutingPath(2), nil, http.StatusOK, &v)
		return codes(v)
	}
	if got := view(nodesync.HealthView{OK: true}); !slices.Equal(got, []string{warnNodeOutdated}) {
		t.Fatalf("outdated: %v", got)
	}
	routing := &nodeapi.RoutingStatus{Geo: map[string]string{}}
	if got := view(nodesync.HealthView{OK: true, Health: nodeapi.Health{Routing: routing}}); !slices.Equal(got, []string{warnGeoPending + ":geosite"}) {
		t.Fatalf("pending: %v", got)
	}
	routing.Geo[nodeapi.GeoSite] = "ab"
	if got := view(nodesync.HealthView{OK: true, Health: nodeapi.Health{Routing: routing}}); len(got) != 0 {
		t.Fatalf("the base is there: %v", got)
	}
	// A profile switched off on the node needs nothing of it.
	f.ok(http.MethodPut, nodeRoutingPath(2), map[string]any{"profiles": []domain.NodeProfile{{ProfileID: p.ID}}}, http.StatusOK, nil)
	if got := view(nodesync.HealthView{OK: true}); len(got) != 0 {
		t.Fatalf("a profile switched off: %v", got)
	}
}

// The probe of an external proxy hands the node the whole proxy, secret and all, and the
// answer leaves the secret out should the node's words carry it.
func TestRoutingProbeOfAnExternalProxy(t *testing.T) {
	f := newRoutingFixture(t)
	o := f.newOutbound("EU socks")
	at := time.Unix(1_800_000_000, 0).UTC()
	f.nodes.extRes = nodeapi.ProbeResult{Error: "socks5: auth user:" + extSecret + " refused", CheckedAt: at}
	target := nodeapi.ExtName(o.ID)
	code, body := f.call(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": target})
	if code != http.StatusOK || strings.Contains(body, extSecret) || !strings.Contains(body, "***") {
		t.Fatalf("probe: %d %s", code, body)
	}
	if len(f.nodes.ext) != 1 || f.nodes.ext[0].Secret != extSecret || f.nodes.ext[0].Name != target || f.nodes.ext[0].Server != "proxy.example.com" {
		t.Fatalf("the node got %+v", f.nodes.ext)
	}
	f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": nodeapi.ExtName(o.ID + 50)}, http.StatusUnprocessableEntity, "routing_target_missing")
	f.nodes.extErr = &nodeapi.Error{Code: nodeapi.CodeInvalidExt, Message: "server"}
	p := f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": target}, http.StatusUnprocessableEntity, "routing_ext_invalid")
	if p.Errors[0].Location != "body.target" || p.Errors[0].Value != target {
		t.Fatalf("a proxy the node would not build: %+v", p.Errors)
	}
	f.nodes.extErr = &nodeapi.StatusError{Method: http.MethodPost, Path: "/v1/probe/ext", Status: http.StatusNotFound}
	f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": target}, http.StatusConflict, "node_too_old")
}

// An older node takes an external proxy over XHTTP for a value it does not know: the panel
// does not ask it to check one, and the routing view says why it leaves one out.
func TestRoutingXHTTPOnAnOlderNode(t *testing.T) {
	f := newRoutingFixture(t)
	var o domain.EgressOutbound
	f.ok(http.MethodPost, outboundsPath, map[string]any{"name": "EU xhttp", "type": "vless", "server": "proxy.example.com", "port": 443,
		"config": map[string]any{"tls": true, "sni": "proxy.example.com", "network": "xhttp", "path": "/xh", "host": "CDN.example.com", "mode": "stream-up"},
		"secret": "b1c2d3e4-0000-4000-8000-000000000001", "enabled": true}, http.StatusCreated, &o)
	if c := o.Config; c.Network != "xhttp" || c.Path != "/xh" || c.Host != "cdn.example.com" || c.Mode != "stream-up" {
		t.Fatalf("saved %+v", c)
	}
	socks := f.newOutbound("EU socks")
	target, older := nodeapi.ExtName(o.ID), "0.5.4.0-rc.2"
	f.nodes.health[2] = nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: older}}
	f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": target}, http.StatusConflict, "node_too_old")
	f.ok(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": nodeapi.ExtName(socks.ID)}, http.StatusOK, nil)
	f.nodes.health[2] = nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: nodeapi.ExtXHTTPSince}}
	f.ok(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": target}, http.StatusOK, nil)
	if len(f.nodes.ext) != 2 || f.nodes.ext[1].Network != "xhttp" || f.nodes.ext[1].Mode != "stream-up" {
		t.Fatalf("the nodes got %+v", f.nodes.ext)
	}

	codes := func(version string, skipped ...nodeapi.RoutingSkip) []string {
		f.nodes.health[2] = nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: version, Routing: &nodeapi.RoutingStatus{Skipped: skipped}}}
		var v NodeRoutingView
		f.ok(http.MethodGet, nodeRoutingPath(2), nil, http.StatusOK, &v)
		out := []string{}
		for _, w := range v.Warnings {
			out = append(out, w.Code)
		}
		return out
	}
	left := nodeapi.RoutingSkip{Name: target, Reason: nodeapi.SkipInvalid}
	if got := codes(older, left); !slices.Equal(got, []string{warnXHTTPOutdated}) {
		t.Fatalf("an older node: %v", got)
	}
	for what, got := range map[string][]string{
		"a node that knows XHTTP":        codes(nodeapi.ExtXHTTPSince, left),
		"another proxy left out":         codes(older, nodeapi.RoutingSkip{Name: nodeapi.ExtName(socks.ID), Reason: nodeapi.SkipInvalid}),
		"left out for another reason":    codes(older, nodeapi.RoutingSkip{Name: target, Reason: nodeapi.SkipExtPrivate}),
		"a node that left nothing out":   codes(older),
		"a build with no release number": codes("dev", left),
	} {
		if len(got) != 0 {
			t.Errorf("%s: %v", what, got)
		}
	}
}

// The route test follows a connection through the node's rules as the node orders them.
func TestRoutingRouteTest(t *testing.T) {
	f := newRoutingFixture(t)
	o := f.newOutbound("EU socks")
	p := f.newProfile("EU")
	r := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"domain_suffixes": []string{"example.com"}}, "target_kind": "ext", "target_id": o.ID})
	f.assign(2, p.ID)
	test := func(host string, port int) domain.RouteTestResult {
		var res domain.RouteTestResult
		f.ok(http.MethodPost, nodeRoutingPath(2)+"/test", map[string]any{"host": host, "port": port, "network": "tcp"}, http.StatusOK, &res)
		return res
	}
	if res := test("WWW.Example.com", 443); res.Stage != domain.StageRouting || res.RuleID != r.ID || res.Outbound != nodeapi.ExtName(o.ID) || len(res.Trace) != 1 {
		t.Fatalf("a rule's site: %+v", res)
	}
	if res := test("www.example.com", 25); res.Stage != domain.StageSMTP {
		t.Fatalf("port 25: %+v", res)
	}
	if res := test("example.org", 443); res.Stage != domain.StageDefault || res.RuleID != 0 {
		t.Fatalf("another site: %+v", res)
	}
}

// The route test of transit follows what another node passes through the node's relay: the
// node's transit rules, then the relay's route, and it says whether the relay takes the rules
// and whether the node's release knows them, by the version it reported: the panel's own node
// runs the panel's build. A test of transit names no client and needs the node's relay, or it
// is refused at body.transit.
func TestRoutingRouteTestTransit(t *testing.T) {
	f := newRoutingFixture(t)
	p := f.newProfile("EU")
	r := f.newRule(p.ID, map[string]any{"enabled": true, "match": map[string]any{"domain_suffixes": []string{"example.com"}}, "target_kind": "node", "target_id": 3})
	f.assign(2, p.ID)
	transit := map[string]any{"host": "www.example.com", "port": 443, "network": "tcp", "transit": true}
	test := func(node int64) domain.RouteTestResult {
		var res domain.RouteTestResult
		f.ok(http.MethodPost, nodeRoutingPath(node)+"/test", transit, http.StatusOK, &res)
		return res
	}
	pr := f.refused(http.MethodPost, nodeRoutingPath(2)+"/test", transit, http.StatusUnprocessableEntity, "routing_test_no_relay")
	if pr.Errors[0].Location != "body.transit" {
		t.Fatalf("a node with no relay: %+v", pr.Errors)
	}
	var cascade CascadeView
	f.ok(http.MethodPatch, cascadePath(2), map[string]any{"rules": true}, http.StatusOK, &cascade)
	if res := test(2); res.Stage != domain.StageRouting || res.RuleID != r.ID || res.Outbound != nodeapi.ExitName(3) || !res.RelayRules || res.RulesOutdated {
		t.Fatalf("a transit rule: %+v", res)
	}
	// The next node: its relay, made for far's rule, sends it straight out.
	if res := test(3); res.Stage != domain.StageDefault || res.Outbound != "DIRECT" || len(res.Trace) != 0 {
		t.Fatalf("the next node: %+v", res)
	}
	client := map[string]any{"host": "www.example.com", "port": 443, "network": "tcp", "transit": true, "user_id": 1}
	pr = f.refused(http.MethodPost, nodeRoutingPath(2)+"/test", client, http.StatusUnprocessableEntity, "routing_test_transit")
	if pr.Errors[0].Location != "body.transit" {
		t.Fatalf("transit of a client: %+v", pr.Errors)
	}
	old := nodesync.HealthView{OK: true, Health: nodeapi.Health{Version: "0.5.3.1"}}
	f.nodes.health[1], f.nodes.health[2] = old, old
	if res := test(2); res.Stage != domain.StageDefault || len(res.Trace) != 0 || !res.RelayRules || !res.RulesOutdated {
		t.Fatalf("a node of an older release: %+v", res)
	}
	f.ok(http.MethodPatch, cascadePath(1), map[string]any{"rules": true}, http.StatusOK, &cascade)
	if res := test(1); !res.RelayRules || res.RulesOutdated {
		t.Fatalf("the panel's own node: %+v", res)
	}
}
