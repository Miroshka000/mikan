package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/db"
)

// A profile's rules take the order the page sends, which must name each of them once: a stale
// page gets routing_rule_order_mismatch and changes nothing.
func TestRoutingRuleOrder(t *testing.T) {
	f := newRoutingFixture(t)
	ctx := context.Background()
	p, err := f.st.CreateRoutingProfile(ctx, db.CreateRoutingProfileParams{Name: "EU", At: 1})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for range 3 {
		r, err := f.st.CreateRoutingRule(ctx, db.CreateRoutingRuleParams{ProfileID: p.ID, Enabled: true, MatchJson: "{}", TargetKind: domain.TargetDirect, At: 1})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, r.ID)
	}
	order := func(id int64) string { return fmt.Sprintf("/api/v1/routing/profiles/%d/rules/order", id) }
	for _, bad := range [][]int64{{ids[0], ids[1]}, {ids[0], ids[1], ids[1]}, {ids[0], ids[1], ids[2], 999}} {
		f.refused(http.MethodPut, order(p.ID), map[string]any{"ids": bad}, http.StatusUnprocessableEntity, "routing_rule_order_mismatch")
	}
	f.refused(http.MethodPut, order(p.ID+100), map[string]any{"ids": []int64{}}, http.StatusNotFound, "not_found")
	if *f.changed != 0 {
		t.Fatal("a refused order told the nodes")
	}
	f.ok(http.MethodPut, order(p.ID), map[string]any{"ids": []int64{ids[2], ids[0], ids[1]}}, http.StatusNoContent, nil)
	got, err := f.st.ListProfileRoutingRuleIDs(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{ids[2], ids[0], ids[1]}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if row, err := f.st.GetRoutingProfile(ctx, p.ID); err != nil || row.UpdatedAt != f.deps.Now().Unix() {
		t.Fatalf("the profile was not touched: %+v %v", row, err)
	}
	if *f.changed != 1 || f.audited("routing.rule.order") != 1 {
		t.Fatalf("the new order told the nodes %d times", *f.changed)
	}
}

// The routing of a node that is not there is no one's.
func TestNodeRoutingOfNoNode(t *testing.T) {
	f := newRoutingFixture(t)
	f.refused(http.MethodPut, "/api/v1/nodes/99/routing", map[string]any{"profiles": []domain.NodeProfile{}}, http.StatusNotFound, "not_found")
	f.refused(http.MethodGet, "/api/v1/nodes/99/routing", nil, http.StatusNotFound, "not_found")
	if *f.changed != 0 {
		t.Fatal("a refused list told the nodes")
	}
}

// The node's side of its routing: a node that does not answer is offline whatever it runs; one
// that answers says how its rules went.
func TestNodeRoutingStatus(t *testing.T) {
	f := newRoutingFixture(t)
	var v NodeRoutingView
	f.ok(http.MethodGet, "/api/v1/nodes/2/routing", nil, http.StatusOK, &v)
	if len(v.Warnings) != 1 || v.Warnings[0].Code != warnNodeOffline || v.Status != nil || v.Profiles == nil {
		t.Fatalf("a node that does not answer: %+v", v)
	}
	status := &nodeapi.RoutingStatus{Rules: 3, Skipped: []nodeapi.RoutingSkip{{Rule: 7, Reason: nodeapi.SkipGeoMissing}}}
	f.nodes.health[2] = nodesync.HealthView{OK: true, Health: nodeapi.Health{Routing: status}}
	v = NodeRoutingView{}
	f.ok(http.MethodGet, "/api/v1/nodes/2/routing", nil, http.StatusOK, &v)
	if len(v.Warnings) != 0 || v.Status == nil || v.Status.Rules != 3 || len(v.Status.Skipped) != 1 {
		t.Fatalf("a node that answers: %+v", v)
	}
	// An older node says nothing of the routing: with no profile of its own nothing is wrong.
	f.nodes.health[2] = nodesync.HealthView{OK: true}
	v = NodeRoutingView{}
	f.ok(http.MethodGet, "/api/v1/nodes/2/routing", nil, http.StatusOK, &v)
	if len(v.Warnings) != 0 || v.Status != nil {
		t.Fatalf("an older node without profiles: %+v", v)
	}
}

// geoKinds are what the enabled rules of the profiles a node runs name: a profile the node
// runs switched off, and a rule switched off, need no base.
func TestGeoKinds(t *testing.T) {
	site := domain.RoutingRule{Enabled: true, Match: domain.RuleMatch{Geosites: []string{"youtube"}}}
	ip := domain.RoutingRule{Enabled: true, Match: domain.RuleMatch{GeoIPs: []string{"ru"}}}
	offIP := ip
	offIP.Enabled = false
	all := []domain.RoutingProfile{
		{ID: 1, Rules: []domain.RoutingRule{site, offIP}},
		{ID: 2, Rules: []domain.RoutingRule{ip}},
		{ID: 3, Rules: []domain.RoutingRule{ip}},
	}
	for _, c := range []struct {
		mine     []domain.NodeProfile
		site, ip bool
	}{
		{nil, false, false},
		{[]domain.NodeProfile{{ProfileID: 1, Enabled: true}}, true, false},
		{[]domain.NodeProfile{{ProfileID: 1, Enabled: true}, {ProfileID: 2}}, true, false},
		{[]domain.NodeProfile{{ProfileID: 3, Enabled: true}}, false, true},
	} {
		need := geoKinds(all, c.mine)
		if need[nodeapi.GeoSite] != c.site || need[nodeapi.GeoIP] != c.ip {
			t.Fatalf("%+v: %v", c.mine, need)
		}
	}
}

// The probe checks a way out the node's config holds; one it does not is the admin's to fix
// (routing_probe_target), a node older than the check or one that does not answer is not.
func TestRoutingProbe(t *testing.T) {
	f := newRoutingFixture(t)
	at := time.Unix(1_800_000_000, 0).UTC()
	answers := map[string]error{
		"GRP-1":  nil,
		"NODE-3": &nodeapi.Error{Code: noSuchOutbound, Message: "not an outbound of this node"},
		"GRP-2":  &nodeapi.StatusError{Method: http.MethodGet, Path: "/v1/probe", Status: http.StatusNotFound},
		"GRP-3":  fmt.Errorf("%w: dial tcp: i/o timeout", nodeapi.ErrUnavailable),
	}
	f.nodes.probe = func(proxy string) (nodeapi.ProbeResult, error) {
		err, ok := answers[proxy]
		if !ok {
			return nodeapi.ProbeResult{}, errors.New("unexpected " + proxy)
		}
		return nodeapi.ProbeResult{OK: true, IP: "198.51.100.4", Colo: "AMS", CheckedAt: at, LatencyMs: 87}, err
	}
	probe := func(target string) (int, string) {
		return f.call(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": target})
	}
	var v ProbeView
	f.ok(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": "GRP-1"}, http.StatusOK, &v)
	if !v.OK || v.IP != "198.51.100.4" || v.LatencyMs != 87 || !v.CheckedAt.Equal(at) {
		t.Fatalf("a group's probe: %+v", v)
	}
	p := f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": "NODE-3"}, http.StatusUnprocessableEntity, "routing_probe_target")
	if p.Errors[0].Location != "body.target" || p.Errors[0].Value != "NODE-3" {
		t.Fatalf("not in the config: %+v", p.Errors)
	}
	f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": "GRP-2"}, http.StatusConflict, "node_too_old")
	f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": "GRP-3"}, http.StatusBadGateway, "node_unavailable")
	// The pattern lets an id through that is no int64: the target is no way out of the node.
	f.refused(http.MethodPost, "/api/v1/nodes/2/routing/probe", map[string]any{"target": "GRP-9999999999999999999"}, http.StatusUnprocessableEntity, "routing_probe_target")
	f.refused(http.MethodPost, "/api/v1/nodes/99/routing/probe", map[string]any{"target": "GRP-1"}, http.StatusNotFound, "not_found")
	if code, _ := probe("WARP"); code != http.StatusUnprocessableEntity {
		t.Fatalf("WARP is no target of the probe: %d", code)
	}
	if *f.changed != 0 {
		t.Fatal("a probe told the nodes")
	}
}

// The route test takes an address or a name as the rules see them, and nothing else.
func TestRouteTestHost(t *testing.T) {
	for in, want := range map[string]string{
		"Example.COM.":       "example.com",
		" www.example.com ":  "www.example.com",
		"пример.рф":          "xn--e1afmkfd.xn--p1ai",
		"203.0.113.7":        "203.0.113.7",
		"::ffff:203.0.113.7": "203.0.113.7",
		"2001:db8::1":        "2001:db8::1",
	} {
		if got, ok := routeTestHost(in); !ok || got != want {
			t.Fatalf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"*.example.com", ".example.com", "fe80::1%eth0", "exa mple.com", "example.com/path", "203.0.113.7:443"} {
		if got, ok := routeTestHost(in); ok {
			t.Fatalf("%q was taken as %q", in, got)
		}
	}
	f := newRoutingFixture(t)
	body := map[string]any{"host": "*.example.com", "port": 443, "network": "tcp"}
	p := f.refused(http.MethodPost, "/api/v1/nodes/2/routing/test", body, http.StatusUnprocessableEntity, "routing_test_host")
	if p.Errors[0].Location != "body.host" || p.Errors[0].Value != "*.example.com" {
		t.Fatalf("a bad host: %+v", p.Errors)
	}
	f.refused(http.MethodPost, "/api/v1/nodes/99/routing/test", map[string]any{"host": "example.com", "port": 443, "network": "tcp"}, http.StatusNotFound, "not_found")
}
