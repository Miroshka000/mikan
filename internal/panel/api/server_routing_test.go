package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/geo"
	"mikan/internal/panel/nodesync"
	"mikan/internal/panel/store/db"
)

// routingNodes are the nodes as the routing's pages see them: their health and the checks of
// a way out from them.
type routingNodes struct {
	NodeRuntime
	health map[int64]nodesync.HealthView
	probe  func(proxy string) (nodeapi.ProbeResult, error)
	ext    []nodeapi.ExtOutbound // what ProbeExt was given
	extRes nodeapi.ProbeResult
	extErr error
}

func (n *routingNodes) Health(id int64) (nodesync.HealthView, bool) {
	hv, ok := n.health[id]
	return hv, ok
}

func (n *routingNodes) Probe(_ context.Context, _ int64, proxy string) (nodeapi.ProbeResult, error) {
	return n.probe(proxy)
}

func (n *routingNodes) ProbeExt(_ context.Context, _ int64, e nodeapi.ExtOutbound) (nodeapi.ProbeResult, error) {
	n.ext = append(n.ext, e)
	return n.extRes, n.extErr
}

func (n *routingNodes) Retire(context.Context, int64) error { return nil }
func (n *routingNodes) NodesChanged()                       {}

// routingResolve leads proxy.example.com to the internet and inside.example.com to the
// panel's own server; any other name is not found.
func routingResolve(_ context.Context, host string) ([]netip.Addr, error) {
	switch host {
	case "proxy.example.com":
		return []netip.Addr{netip.MustParseAddr("203.0.113.10")}, nil
	case "inside.example.com":
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	return nil, errors.New("no such host")
}

type routingFixture struct {
	*hostFixture
	routing *domain.Routing
	nodes   *routingNodes
	changed *int // the nodes told to take their state anew
}

// newRoutingFixture is a panel with the routing on its store: its own node (1), the remote
// node "far" (2) and the remote node "third" (3). The nodes are faked: none answers yet, and
// none holds an outbound to check; names are resolved by routingResolve. tweak changes the
// deps before the panel is made.
func newRoutingFixture(t *testing.T, tweak ...func(*Deps)) *routingFixture {
	t.Helper()
	changed := 0
	nodes := &routingNodes{health: map[int64]nodesync.HealthView{}, probe: func(string) (nodeapi.ProbeResult, error) {
		return nodeapi.ProbeResult{}, &nodeapi.Error{Code: nodeapi.CodeNoSuchOutbound}
	}}
	var routing *domain.Routing
	f := newHostFixture(t, false, append([]func(*Deps){func(d *Deps) {
		routing = &domain.Routing{Store: d.Store, Now: d.Now, Resolve: routingResolve}
		d.Routing, d.Nodes, d.Changes = routing, nodes, statesChanged{n: &changed}
	}}, tweak...)...)
	if _, err := f.st.CreateNode(context.Background(), db.CreateNodeParams{Name: "third", Address: "203.0.113.6:31234", PublicHost: "203.0.113.6", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	return &routingFixture{hostFixture: f, routing: routing, nodes: nodes, changed: &changed}
}

// call sends body as JSON in the admin's session.
func (f *routingFixture) call(method, path string, body any) (int, string) {
	f.t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			f.t.Fatal(err)
		}
		raw = string(b)
	}
	return f.send(method, path, raw)
}

// ok is call that must answer want; its body decoded into out (nil: not read).
func (f *routingFixture) ok(method, path string, body any, want int, out any) {
	f.t.Helper()
	code, resp := f.call(method, path, body)
	if code != want {
		f.t.Fatalf("%s %s: %d %s, want %d", method, path, code, resp, want)
	}
	if out != nil {
		if err := json.Unmarshal([]byte(resp), out); err != nil {
			f.t.Fatalf("%s %s: %v in %s", method, path, err, resp)
		}
	}
}

// routingProblem is an answer of RFC 9457 as the API sends it.
type routingProblem struct {
	Status int             `json:"status"`
	Detail string          `json:"detail"`
	Errors []routingDetail `json:"errors"`
}

type routingDetail struct {
	Message  string `json:"message"`
	Location string `json:"location"`
	Value    any    `json:"value"`
}

// has says whether the answer carries code, as its own or a field's.
func (p routingProblem) has(code string) bool {
	return p.Detail == code || slices.ContainsFunc(p.Errors, func(e routingDetail) bool { return e.Message == code })
}

// refused is call that must answer status with code; it returns the answer.
func (f *routingFixture) refused(method, path string, body any, status int, code string) routingProblem {
	f.t.Helper()
	got, resp := f.call(method, path, body)
	var p routingProblem
	_ = json.Unmarshal([]byte(resp), &p)
	if got != status || !p.has(code) {
		f.t.Fatalf("%s %s: %d %s, want %d %s", method, path, got, resp, status, code)
	}
	return p
}

// statusOf is the status and the details of an error the handlers answer with.
func statusOf(t *testing.T, err error) (int, *huma.ErrorModel) {
	t.Helper()
	var m *huma.ErrorModel
	if !errors.As(err, &m) {
		t.Fatalf("%v is no answer of the API", err)
	}
	return m.Status, m
}

// The domain's refusals reach the page as the API's shapes: a field's 422 with the value the
// text names, a 409 that lists what still uses the thing, a 404.
func TestRoutingErrorAnswers(t *testing.T) {
	status, m := statusOf(t, routingError(&domain.RoutingError{Field: "match.domains", Code: "routing_match_domain", Value: "bad domain"}))
	if status != http.StatusUnprocessableEntity || len(m.Errors) != 1 || m.Errors[0].Location != "body.match.domains" ||
		m.Errors[0].Message != "routing_match_domain" || m.Errors[0].Value != "bad domain" {
		t.Fatalf("a refused field: %d %+v", status, m.Errors)
	}
	status, m = statusOf(t, routingError(&domain.RoutingError{Field: "members", Code: "routing_group_empty"}))
	if status != http.StatusUnprocessableEntity || m.Errors[0].Location != "body.members" || m.Errors[0].Value != nil {
		t.Fatalf("a refused field with no value: %d %+v", status, m.Errors)
	}
	refs := []domain.RoutingRef{{Kind: "rule", ID: 4, Name: "EU / youtube"}, {Kind: "node", ID: 2, Name: "far"}}
	status, m = statusOf(t, routingError(&domain.RoutingInUseError{Refs: refs}))
	if status != http.StatusConflict || m.Detail != "routing_in_use" || len(m.Errors) != 2 ||
		m.Errors[0].Message != "routing_ref_rule" || m.Errors[0].Value != "EU / youtube" || m.Errors[0].Location != "path.id" ||
		m.Errors[1].Message != "routing_ref_node" || m.Errors[1].Value != "far" {
		t.Fatalf("in use: %d %+v", status, m)
	}
	for _, err := range []error{domain.ErrNotFound, sql.ErrNoRows} {
		if status, _ := statusOf(t, routingError(err)); status != http.StatusNotFound {
			t.Fatalf("%v: %d", err, status)
		}
	}
	boom := errors.New("boom")
	if err := routingError(boom); err != boom {
		t.Fatalf("another error: %v", err)
	}
}

// What changes the routing is the admin's in a session: a key would set where the users'
// traffic goes. A read key reads it; the probe and the test change nothing and take a key.
func TestRoutingChangesNeedTheSession(t *testing.T) {
	f := newRoutingFixture(t)
	if code, _ := f.do(http.MethodGet, "/api/v1/routing/outbounds", "none"); code != http.StatusUnauthorized {
		t.Fatalf("no session: %d", code)
	}
	for _, path := range []string{"/api/v1/routing/outbounds", "/api/v1/routing/groups", "/api/v1/routing/profiles", "/api/v1/routing/geo", "/api/v1/nodes/2/routing"} {
		if code, body := f.do(http.MethodGet, path, "read"); code != http.StatusOK {
			t.Fatalf("a read key on %s: %d %s", path, code, body)
		}
	}
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/api/v1/routing/outbounds"}, {http.MethodPatch, "/api/v1/routing/outbounds/1"}, {http.MethodDelete, "/api/v1/routing/outbounds/1"},
		{http.MethodPost, "/api/v1/routing/groups"}, {http.MethodPatch, "/api/v1/routing/groups/1"}, {http.MethodDelete, "/api/v1/routing/groups/1"},
		{http.MethodPost, "/api/v1/routing/profiles"}, {http.MethodPatch, "/api/v1/routing/profiles/1"}, {http.MethodDelete, "/api/v1/routing/profiles/1"},
		{http.MethodPost, "/api/v1/routing/profiles/1/rules"}, {http.MethodPatch, "/api/v1/routing/profiles/1/rules/1"},
		{http.MethodDelete, "/api/v1/routing/profiles/1/rules/1"}, {http.MethodPut, "/api/v1/routing/profiles/1/rules/order"},
		{http.MethodPut, "/api/v1/nodes/2/routing"}, {http.MethodPatch, "/api/v1/routing/geo"}, {http.MethodPost, "/api/v1/routing/geo/refresh"},
	} {
		if code, body := f.do(c.method, c.path, "full"); code != http.StatusForbidden || !strings.Contains(body, "session_only") {
			t.Fatalf("a full key on %s %s: %d %s", c.method, c.path, code, body)
		}
	}
	for _, path := range []string{"/api/v1/nodes/2/routing/probe", "/api/v1/nodes/2/routing/test"} {
		if code, body := f.do(http.MethodPost, path, "full"); code == http.StatusForbidden {
			t.Fatalf("a full key on %s: %d %s", path, code, body)
		}
	}
	if *f.changed != 0 {
		t.Fatalf("refused changes told the nodes %d times", *f.changed)
	}
}

// A panel without geo bases (no data directory) shows both missing and downloads nothing.
func TestRoutingGeoWithoutBases(t *testing.T) {
	f := newRoutingFixture(t)
	var st struct {
		Geosite struct {
			Kind   string `json:"kind"`
			Loaded bool   `json:"loaded"`
		} `json:"geosite"`
		GeoIP struct {
			Kind   string `json:"kind"`
			Loaded bool   `json:"loaded"`
		} `json:"geoip"`
	}
	f.ok(http.MethodGet, "/api/v1/routing/geo", nil, http.StatusOK, &st)
	if st.Geosite.Kind != "geosite" || st.GeoIP.Kind != "geoip" || st.Geosite.Loaded || st.GeoIP.Loaded {
		t.Fatalf("status: %+v", st)
	}
	f.refused(http.MethodPost, "/api/v1/routing/geo/refresh", map[string]any{}, http.StatusConflict, "geo_unavailable")
	f.refused(http.MethodPatch, "/api/v1/routing/geo", map[string]any{"auto_update": true}, http.StatusConflict, "geo_unavailable")
	var names struct {
		Names []string `json:"names"`
	}
	code, body := f.call(http.MethodGet, "/api/v1/routing/geo/names?kind=geosite", nil)
	if code != http.StatusOK || json.Unmarshal([]byte(body), &names) != nil || names.Names == nil || len(names.Names) != 0 {
		t.Fatalf("names: %d %s", code, body)
	}
	if *f.changed != 0 || f.audited("routing.geo.refresh") != 0 {
		t.Fatal("nothing downloaded, yet the nodes or the journal were told")
	}
}

// The geo bases on a manager of their own: an address that is not https to the internet is
// refused with its field, a good one is kept and stays out of the journal, a kind the manager
// does not know is refused, and with nothing downloaded there is nothing to show or to tell
// the nodes.
func TestRoutingGeoSettings(t *testing.T) {
	f := newRoutingFixture(t, func(d *Deps) {
		d.RoutingGeo = geo.New(geo.Options{Dir: t.TempDir(), Settings: d.Settings, Now: d.Now})
	})
	var st geo.GeoStatus
	f.ok(http.MethodGet, "/api/v1/routing/geo", nil, http.StatusOK, &st)
	if st.Geosite.Loaded || st.GeoIP.Loaded || st.Geosite.URL != geo.DefaultGeositeURL || st.GeoIP.URL != geo.DefaultGeoIPURL || st.Refreshing {
		t.Fatalf("a manager with nothing downloaded: %+v", st)
	}
	for _, kind := range []string{"geosite", "geoip"} {
		code, body := f.call(http.MethodGet, "/api/v1/routing/geo/names?kind="+kind, nil)
		if code != http.StatusOK || strings.TrimSpace(body) != `{"names":[]}` {
			t.Fatalf("%s names with no base: %d %s", kind, code, body)
		}
	}
	for _, u := range []string{"http://example.com/geosite.dat", "https://127.0.0.1/geosite.dat", "https://localhost/geosite.dat", "https://user:pass@example.com/geosite.dat"} {
		p := f.refused(http.MethodPatch, "/api/v1/routing/geo", map[string]any{"geosite_url": u}, http.StatusUnprocessableEntity, "routing_geo_url")
		if p.Errors[0].Location != "body.geosite_url" || p.Errors[0].Value != u {
			t.Fatalf("%s: %+v", u, p.Errors)
		}
	}
	const mirror = "https://mirror.example.com/geo/geosite.dat?token=s3cr3t-of-the-mirror"
	f.ok(http.MethodPatch, "/api/v1/routing/geo", map[string]any{"geosite_url": mirror, "auto_update": false}, http.StatusOK, &st)
	if st.Geosite.URL != mirror || st.GeoIP.URL != geo.DefaultGeoIPURL || st.AutoUpdate {
		t.Fatalf("saved: %+v", st)
	}
	rows, err := f.st.ListAudit(context.Background(), db.ListAuditParams{BeforeID: 1 << 62, Lim: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if strings.Contains(r.Details.String, "mirror.example.com") {
			t.Fatalf("the journal keeps the address: %s %s", r.Action, r.Details.String)
		}
	}
	p := f.refused(http.MethodPost, "/api/v1/routing/geo/refresh", map[string]any{"kinds": []string{"geosite", "asn"}}, http.StatusUnprocessableEntity, "routing_geo_kind")
	if p.Errors[0].Location != "body.kinds" || p.Errors[0].Value != "asn" {
		t.Fatalf("an unknown kind: %+v", p.Errors)
	}
	if f.audited("routing.geo.update") != 1 || f.audited("routing.geo.refresh") != 0 || *f.changed != 0 {
		t.Fatalf("journal %d/%d, nodes told %d times", f.audited("routing.geo.update"), f.audited("routing.geo.refresh"), *f.changed)
	}
}
