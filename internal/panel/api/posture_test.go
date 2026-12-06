package api

import (
	"context"
	"encoding/json"
	"mikan/internal/frontpage"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
	"mikan/internal/scan"
)

// postureLines are the changes as "inbound code detail", the node's own with no inbound.
func postureLines(changes []PostureChange) []string {
	var out []string
	for _, c := range changes {
		line := strings.TrimSpace(c.Inbound + " " + c.Code)
		switch c.Code {
		case "site":
			line += " " + c.Params["sni"] + "@" + c.Params["dest"]
		case "port":
			line += " " + c.Params["to"]
		case "front_page", "panel_page":
			line += " " + c.Params["page"]
		case "fragment":
			line += " " + c.Params["mode"]
		}
		if c.Manual {
			line += " (manual)"
		}
		out = append(out, line)
	}
	return out
}

func postureInbound(t *testing.T, id int64, name, preset, port, dest string) db.Inbound {
	t.Helper()
	in := exposureInbound(t, name, preset, port, dest)
	in.ID = id
	return in
}

// behind puts the inbound behind the router, as the preset leaves it.
func behind(t *testing.T, in db.Inbound) db.Inbound {
	t.Helper()
	tpl, err := proto.Parse(in.Config)
	if err != nil {
		t.Fatal(err)
	}
	if err := proto.SetSNI443(tpl, true); err != nil {
		t.Fatal(err)
	}
	in.Config = string(tpl.JSON())
	return in
}

// The panel's own node as a fresh panel leaves it and an admin then fills it: four REALITY
// protocols on four ports with one site, one of them on 443, Hysteria2 next to them. The
// secure preset puts them behind one 443, the panel's own names first, then the sites next
// to the server, weak ones never; with no site left the protocol stays where it is and the
// admin is told.
func TestSecurePresetOfThePanelsNode(t *testing.T) {
	p := posture{own: []string{"my.example.com", "sub.example.com"}, panelPort: 21355, page: "", pagePick: "cats", nodes: []postureNode{{
		node: db.Node{ID: 1, Name: "main", Enabled: 1, ApiLockdown: 0, OwnPorts: []int64{22}},
		inbounds: []db.Inbound{
			postureInbound(t, 1, "xhttp", "vless_reality_xhttp", "443", presets.DefaultDest),
			postureInbound(t, 2, "vision", "vless_reality_vision", "8443", presets.DefaultDest),
			postureInbound(t, 3, "grpc", "vless_reality_grpc", "2053", "news.example.org:443"),
			postureInbound(t, 4, "pq", "vless_reality_xhttp_pq", "2096", "news.example.org:443"),
			postureInbound(t, 5, "hy", "hysteria2", "2083", ""),
		},
		spare:   []string{"20000", "20001"},
		scanned: true,
		sites: []scan.Result{
			{Dest: "home.duckdns.org:443", SNI: "home.duckdns.org", OK: true},
			{Dest: "broken.example.net:443", SNI: "broken.example.net"},
			{Dest: "shop.example.net:443", SNI: "shop.example.net", OK: true},
		},
	}}}
	// The two on the stock site take the panel's own names. Of the two that share a stranger's
	// site the first keeps it; the second has no name of the panel's own left, and the preset
	// takes no stranger's site by itself: it stays on its port and the admin is told.
	got := postureLines(p.secure())
	want := []string{
		"panel_page cats",
		"fragment record",
		"xhttp site my.example.com@127.0.0.1:21355",
		"xhttp port 20000",
		"xhttp through_443",
		"vision site sub.example.com@127.0.0.1:21355",
		"vision through_443",
		"grpc stranger_site (manual)",
		"grpc through_443",
		"pq no_site (manual)",
		"router_on",
		"udp_ports (manual)",
		"front_page cats",
		"ssh_open (manual)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the secure preset:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}
	// The split hello counts among the changes, as the rest of the preset does.
	if name, secure, standard := p.current(); name != postureStandard || secure != 10 || standard != 0 {
		t.Fatalf("a fresh node is on the standard preset: %s, %d to secure, %d to standard", name, secure, standard)
	}

	// With more names of the panel's own, the one without a name gets the next, and the one on
	// a stranger's site moves to the last: the server shows its own certificate only.
	more := p
	more.own = []string{"my.example.com", "sub.example.com", "third.example.com", "fourth.example.com"}
	got = postureLines(more.secure())
	for _, line := range []string{"pq site third.example.com@127.0.0.1:21355", "pq through_443", "grpc site fourth.example.com@127.0.0.1:21355", "grpc through_443"} {
		if !slices.Contains(got, line) {
			t.Fatalf("four names of the panel's own: no %q in %v", line, got)
		}
	}
	if slices.ContainsFunc(got, func(l string) bool {
		return strings.Contains(l, "no_site") || strings.Contains(l, "stranger_site") || strings.Contains(l, "example.net")
	}) {
		t.Fatalf("four names of the panel's own: %v", got)
	}

	// The admin asked for the sites next to the server: the one left takes the neighbour that
	// is neither weak nor broken, and goes behind 443 with the rest.
	p.neighbors = true
	got = postureLines(p.secure())
	if !slices.Contains(got, "pq site shop.example.net@shop.example.net:443") || !slices.Contains(got, "pq through_443") || slices.Contains(got, "pq no_site (manual)") {
		t.Fatalf("with the neighbours: %v", got)
	}
	// With no site found the protocol stays on its port, and the rest still share 443.
	p.nodes[0].sites = nil
	got = postureLines(p.secure())
	if !slices.Contains(got, "pq no_site (manual)") || slices.Contains(got, "pq through_443") || !slices.Contains(got, "router_on") {
		t.Fatalf("no site for the last protocol: %v", got)
	}
	// Before sites are looked for the need is a change of its own, with no site named.
	p.nodes[0].scanned = false
	if got = postureLines(p.secure()); !slices.Contains(got, "pq site @") {
		t.Fatalf("a site still to find: %v", got)
	}
}

// panelSite gives a REALITY inbound one of the panel's own names, as the preset's "site"
// change leaves it: the panel's HTTPS on loopback, asked for by that name.
func panelSite(t *testing.T, in db.Inbound, panelPort int, name string) db.Inbound {
	t.Helper()
	tpl, err := proto.Parse(in.Config)
	if err != nil {
		t.Fatal(err)
	}
	rc, ok := tpl["reality-config"].(map[string]any)
	if !ok {
		t.Fatalf("%s: no REALITY", in.Name)
	}
	rc["dest"], rc["server-names"] = "127.0.0.1:"+strconv.Itoa(panelPort), []string{name}
	in.Config = string(tpl.JSON())
	return in
}

// The panel's own node of TestSecurePresetOfThePanelsNode, with a router that tells REALITY
// protocols apart by key: the four share the panel's two names, none stays on its port or on
// a stranger's site, and the router is told to tell them apart. A node the preset went through
// that way has nothing left but the admin's own lines.
func TestSecurePresetSharesThePanelsNames(t *testing.T) {
	p := posture{own: []string{"my.example.com", "sub.example.com"}, panelPort: 21355, pagePick: "cats", nodes: []postureNode{{
		node: db.Node{ID: 1, Name: "main", Enabled: 1, OwnPorts: []int64{22}},
		inbounds: []db.Inbound{
			postureInbound(t, 1, "xhttp", "vless_reality_xhttp", "443", presets.DefaultDest),
			postureInbound(t, 2, "vision", "vless_reality_vision", "8443", presets.DefaultDest),
			postureInbound(t, 3, "grpc", "vless_reality_grpc", "2053", "news.example.org:443"),
			postureInbound(t, 4, "pq", "vless_reality_xhttp_pq", "2096", "news.example.org:443"),
			postureInbound(t, 5, "hy", "hysteria2", "2083", ""),
		},
		spare:   []string{"20000", "20001"},
		scanned: true,
		byKey:   true,
	}}}
	got := postureLines(p.secure())
	want := []string{
		"panel_page cats",
		"fragment record",
		"xhttp site my.example.com@127.0.0.1:21355",
		"xhttp port 20000",
		"xhttp through_443",
		"vision site sub.example.com@127.0.0.1:21355",
		"vision through_443",
		"grpc site my.example.com@127.0.0.1:21355",
		"grpc through_443",
		"pq site my.example.com@127.0.0.1:21355",
		"pq through_443",
		"router_on",
		"router_by_key",
		"udp_ports (manual)",
		"front_page cats",
		"ssh_open (manual)",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("the secure preset, names shared:\n got  %s\n want %s", strings.Join(got, "\n      "), strings.Join(want, "\n      "))
	}

	site := func(id int64, name, preset, port, sni string) db.Inbound {
		return behind(t, panelSite(t, postureInbound(t, id, name, preset, port, presets.DefaultDest), 21355, sni))
	}
	done := posture{own: p.own, panelPort: 21355, page: "cats", pagePick: "cats", fragment: "record", nodes: []postureNode{{
		node: db.Node{ID: 1, Name: "main", Enabled: 1, OwnPorts: []int64{22}, SniRouter: 1, SniByKey: 1, FrontPage: "cats"},
		inbounds: []db.Inbound{
			site(1, "xhttp", "vless_reality_xhttp", "20000", "my.example.com"),
			site(2, "vision", "vless_reality_vision", "8443", "sub.example.com"),
			site(3, "grpc", "vless_reality_grpc", "2053", "my.example.com"),
			site(4, "pq", "vless_reality_xhttp_pq", "2096", "my.example.com"),
			postureInbound(t, 5, "hy", "hysteria2", "2083", ""),
		},
		byKey: true,
	}}}
	if got := postureLines(done.secure()); !slices.Equal(got, []string{"udp_ports (manual)", "ssh_open (manual)"}) {
		t.Fatalf("after the preset: %v", got)
	}
	if name, _, _ := done.current(); name != postureSecure {
		t.Fatalf("after the preset the node is on %s", name)
	}
	// The router of a node that cannot tell them apart gives a shared name to one of them:
	// the others are left to the admin, as before.
	done.nodes[0].byKey = false
	if got := postureLines(done.secure()); !slices.Contains(got, "grpc no_site (manual)") || !slices.Contains(got, "pq no_site (manual)") {
		t.Fatalf("names shared on a node that cannot tell them apart: %v", got)
	}
}

// A node the preset has been through has nothing left; taking it apart again is the
// standard preset's work.
func TestPresetsOnASecureNode(t *testing.T) {
	site := func(id int64, name, preset, port, dest string) db.Inbound {
		return behind(t, postureInbound(t, id, name, preset, port, dest))
	}
	// The clients split their hello already: into packets, which the preset leaves as it is.
	p := posture{page: "maintenance", pagePick: "cats", fragment: "tcp", nodes: []postureNode{{
		node: db.Node{ID: 2, Name: "far", Address: "203.0.113.7:25305", Enabled: 1, SniRouter: 1, ApiLockdown: 1, FrontPage: "maintenance"},
		inbounds: []db.Inbound{
			site(1, "xhttp", "vless_reality_xhttp", "20000", "shop.example.net:443"),
			site(2, "vision", "vless_reality_vision", "8443", "news.example.org:443"),
			postureInbound(t, 3, "hy", "hysteria2", "443", ""),
		},
	}}}
	// Hysteria2 over UDP is named, and is not a change: nothing puts it behind a TCP port.
	if got := postureLines(p.secure()); !slices.Equal(got, []string{"udp_ports (manual)"}) {
		t.Fatalf("nothing left to do: %v", got)
	}
	if name, _, standard := p.current(); name != postureSecure || standard != 3 {
		t.Fatalf("current %s, %d to standard", name, standard)
	}
	if got, want := postureLines(p.standard()), []string{"xhttp direct", "vision direct", "router_off"}; !slices.Equal(got, want) {
		t.Fatalf("back to standard: %v", got)
	}
	// A remote node with its API open and no page gets both; one switched off is left alone.
	p.nodes[0].node.ApiLockdown, p.nodes[0].node.FrontPage = 0, ""
	if got, want := postureLines(p.secure()), []string{"udp_ports (manual)", "api_lockdown", "front_page maintenance"}; !slices.Equal(got, want) {
		t.Fatalf("a remote node: %v", got)
	}
	// The automatic moves of a port and of a site are turned off, for every protocol that has them.
	p.nodes[0].node.ApiLockdown, p.nodes[0].node.FrontPage = 1, "maintenance"
	p.nodes[0].inbounds[0].AutoSni, p.nodes[0].inbounds[2].AutoPort = 1, 1
	if got, want := postureLines(p.secure()), []string{"xhttp auto_off", "hy auto_off", "udp_ports (manual)"}; !slices.Equal(got, want) {
		t.Fatalf("the automatic moves: %v", got)
	}
	p.nodes[0].inbounds[0].AutoSni, p.nodes[0].inbounds[2].AutoPort = 0, 0
	p.nodes[0].node.Enabled = 0
	if got := postureLines(p.secure()); len(got) != 0 {
		t.Fatalf("a node switched off: %v", got)
	}
}

// A protocol the router cannot take holds TCP 443: the preset says so and leaves the node's
// ports as they are.
func TestSecurePresetWithPort443Held(t *testing.T) {
	ss := postureInbound(t, 1, "ss", "shadowsocks_2022", "443", "")
	p := posture{page: "cats", fragment: "record", nodes: []postureNode{{
		node:     db.Node{ID: 1, Name: "main", Enabled: 1, FrontPage: "cats"},
		inbounds: []db.Inbound{ss, postureInbound(t, 2, "vision", "vless_reality_vision", "8443", "news.example.org:443")},
		spare:    []string{"20000"},
	}}}
	if got, want := postureLines(p.secure()), []string{"ss port_443_busy (manual)", "ss disable"}; !slices.Equal(got, want) {
		t.Fatalf("443 held by Shadowsocks: %v", got)
	}
	// Turning the silent protocol off is offered, never counted: the admin decides.
	if all := p.secure(); !all[1].Optional || pending(all) != 0 {
		t.Fatalf("an offer counted as a change: %+v", all)
	}
	// The same when the panel itself listens on 443 of its own server.
	p.nodes[0].inbounds = p.nodes[0].inbounds[1:]
	p.panelPort = 443
	if got, want := postureLines(p.secure()), []string{"port_443_panel (manual)"}; !slices.Equal(got, want) {
		t.Fatalf("443 held by the panel: %v", got)
	}
}

// The changes the admin was shown are written through the same doors a change by hand
// goes: the inbound behind the router, the node's router and page, the panel's page. One
// that is refused says why and the rest are written; an API key takes no preset.
func TestSecurityPresetApply(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t, false, func(d *Deps) { d.Inbounds, d.Nodes = domain.NewInbounds(d.Store, nil, d.Now), nil })
	code, body := f.do(http.MethodGet, "/api/v1/security/presets", "")
	if code != http.StatusOK || !strings.Contains(body, `"current":"standard"`) {
		t.Fatalf("a fresh panel: %d %s", code, body)
	}
	ins, err := f.st.ListNodeInbounds(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	var own PostureChange
	for _, in := range ins {
		if tpl, err := proto.Parse(in.Config); err == nil && in.Enabled != 0 && proto.Reality(tpl) && own.InboundID == 0 {
			own = PostureChange{Node: 1, InboundID: in.ID, Inbound: in.Name, Code: "through_443"}
		}
	}
	if own.InboundID == 0 {
		t.Fatal("the panel's node has no REALITY inbound to start with")
	}
	auto := own
	auto.Code = "auto_off"
	if _, _, err := f.deps.Inbounds.Update(ctx, own.InboundID, domain.InboundPatch{AutoPort: ptrTo(true), AutoSNI: ptrTo(true)}); err != nil {
		t.Fatal(err)
	}
	req, _ := json.Marshal(map[string]any{"changes": []PostureChange{
		own,
		auto,
		{Node: 1, Code: "router_on"},
		{Node: 1, Code: "front_page", Params: map[string]string{"page": "cats"}},
		{Node: 2, Code: "front_page", Params: map[string]string{"page": "nope"}},
		{Code: "panel_page", Params: map[string]string{"page": "cats"}},
		{Code: "fragment", Params: map[string]string{"mode": "record"}},
		{Node: 1, Code: "ssh_open", Manual: true},
	}})
	code, body = f.send(http.MethodPost, "/api/v1/security/presets/secure/apply", string(req))
	if code != http.StatusOK {
		t.Fatalf("%d %s", code, body)
	}
	var got struct{ Changes []PostureChange }
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	for _, c := range got.Changes {
		if bad := c.Node == 2; (c.Error != "") != bad {
			t.Errorf("%s on node %d: error %q", c.Code, c.Node, c.Error)
		}
	}
	node, err := f.st.GetNode(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	row, err := f.st.GetInbound(ctx, own.InboundID)
	if err != nil {
		t.Fatal(err)
	}
	tpl, _ := proto.Parse(row.Config)
	page, _ := f.deps.Settings.String(ctx, settings.KeySiteTemplate)
	if fragment, _ := f.deps.Settings.String(ctx, settings.KeyTLSFragment); fragment != "record" {
		t.Fatalf("the clients' split hello: %q", fragment)
	}
	if row.AutoPort != 0 || row.AutoSni != 0 {
		t.Fatalf("the automatic moves stayed on: port %d, site %d", row.AutoPort, row.AutoSni)
	}
	if node.SniRouter == 0 || node.FrontPage != "cats" || !proto.SNI443(tpl) || page != "cats" {
		t.Fatalf("after the preset: router %d, page %q, behind 443 %v, the panel's page %q", node.SniRouter, node.FrontPage, proto.SNI443(tpl), page)
	}
	if far, _ := f.st.GetNode(ctx, 2); far.FrontPage != "" {
		t.Fatalf("a page that does not exist was written: %q", far.FrontPage)
	}
	if f.audited("security.preset") != 1 {
		t.Fatal("the preset is not in the audit log")
	}
	// A line the panel never makes is refused whole.
	if code, body := f.send(http.MethodPost, "/api/v1/security/presets/secure/apply", `{"changes":[{"node":1,"code":"ssh_open"}]}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("an unknown change: %d %s", code, body)
	}
	if code, _ := f.do(http.MethodPost, "/api/v1/security/presets/standard/plan", "full"); code != http.StatusForbidden {
		t.Fatalf("an API key asked for a plan: %d", code)
	}
	code, body = f.do(http.MethodPost, "/api/v1/security/presets/standard/plan", "")
	if code != http.StatusOK || !strings.Contains(body, `"code":"direct"`) || !strings.Contains(body, `"code":"router_off"`) {
		t.Fatalf("back to standard: %d %s", code, body)
	}
}

// The admin's own front page: saved by the admin's session alone, a page and not anything
// else, and from then on a page the panel and a node may be set to.
func TestSitePage(t *testing.T) {
	ctx := context.Background()
	f := newHostFixture(t, false, func(d *Deps) { d.Nodes = nil })
	t.Cleanup(func() { frontpage.SetCustom(nil); frontpage.SetSite(nil) })
	code, body := f.do(http.MethodGet, "/api/v1/settings/site-page", "")
	if code != http.StatusOK || !strings.Contains(body, `"size":0`) || !strings.Contains(body, `"seed":"`) {
		t.Fatalf("before a page: %d %s", code, body)
	}
	if code, body := f.send(http.MethodPatch, "/api/v1/settings", `{"site_template":"custom"}`); code != http.StatusUnprocessableEntity || !strings.Contains(body, "bad_front_page") {
		t.Fatalf("a page that is not there was chosen: %d %s", code, body)
	}
	if code, body := f.send(http.MethodPatch, "/api/v1/nodes/2", `{"front_page":"custom"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("a node took a page that is not there: %d %s", code, body)
	}
	page := "<!DOCTYPE html><html lang=\"en\"><head><title>Bakery on the corner</title></head><body><h1>Fresh bread</h1></body></html>"
	put := func(doc, html string) (int, string) {
		req, _ := json.Marshal(map[string]string{"doc": doc, "html": html})
		return f.send(http.MethodPut, "/api/v1/settings/site-page", string(req))
	}
	for name, bad := range map[string][2]string{
		"not a page":     {`{}`, strings.Repeat("just some words, no markup at all. ", 4)},
		"a broken doc":   {`{"v":`, page},
		"a page too big": {`{}`, page + strings.Repeat("<!-- padding -->", frontpage.MaxCustom/16)},
		"not a page ":    {`{}`, strings.Repeat("x", 80)},
	} {
		if code, body := put(bad[0], bad[1]); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if frontpage.Page(frontpage.Custom) != nil {
		t.Fatal("a refused page was kept")
	}
	if code, body := put(`{"v":1}`, page); code != http.StatusOK || !strings.Contains(body, `"doc":"{\"v\":1}"`) {
		t.Fatalf("%d %s", code, body)
	}
	if got := string(frontpage.Page(frontpage.Custom)); got != page {
		t.Fatalf("the page the panel shows: %q", got)
	}
	if saved, _ := f.deps.Settings.String(ctx, settings.KeySiteHTML); saved != page || f.audited("settings.site_page") != 1 {
		t.Fatalf("saved %q, audited %d", saved, f.audited("settings.site_page"))
	}
	if code, body := f.send(http.MethodPatch, "/api/v1/settings", `{"site_template":"custom"}`); code != http.StatusOK {
		t.Fatalf("the panel's page: %d %s", code, body)
	}
	if code, body := f.send(http.MethodPatch, "/api/v1/nodes/2", `{"front_page":"custom"}`); code != http.StatusOK {
		t.Fatalf("a node's page: %d %s", code, body)
	}
	// A site of several files: each path once and one a site may have, pages that are pages,
	// a first page among them.
	files := func(list ...SiteFileBody) (int, string) {
		req, _ := json.Marshal(map[string]any{"doc": `{"v":2}`, "html": page, "files": list})
		return f.send(http.MethodPut, "/api/v1/settings/site-page", string(req))
	}
	index := SiteFileBody{Path: "index.html", Type: "text/html", Data: []byte(page)}
	about := SiteFileBody{Path: "about.html", Type: "text/html", Data: []byte(page)}
	font := SiteFileBody{Path: "fonts/inter-latin.3f9a2c.woff2", Type: "font/woff2", Data: []byte("wOF2")}
	for name, bad := range map[string][]SiteFileBody{
		"no first page":      {about, font},
		"a path twice":       {index, index},
		"a path that climbs": {index, {Path: "../etc/passwd", Type: "font/woff2", Data: []byte("x")}},
		"a hidden file":      {index, {Path: ".env", Type: "font/woff2", Data: []byte("x")}},
		"a page not a page":  {index, {Path: "about.html", Type: "text/html", Data: []byte("just words")}},
		"a font named html":  {index, {Path: "x.html", Type: "font/woff2", Data: []byte("wOF2")}},
		"an empty file":      {index, {Path: "img/a.png", Type: "image/png"}},
	} {
		if code, body := files(bad...); code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := files(index, about, font); code != http.StatusOK || !strings.Contains(body, `"pages":2`) {
		t.Fatalf("a site of three files: %d %s", code, body)
	}
	if got := frontpage.Site(); len(got) != 3 {
		t.Fatalf("the site the panel shows: %d files", len(got))
	}
	if raw, _ := f.deps.Settings.String(ctx, settings.KeySiteFiles); !strings.Contains(raw, "fonts/inter-latin.3f9a2c.woff2") {
		t.Fatalf("the files as kept: %.80s", raw)
	}
	// Saved again as one page, the files of before are gone.
	if code, body := put(`{"v":2}`, page); code != http.StatusOK || !strings.Contains(body, `"pages":1`) || frontpage.HasSite() {
		t.Fatalf("back to one page: %d %s, a site left: %v", code, body, frontpage.HasSite())
	}
	// An API key reads nothing it could not already, and writes no page.
	req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/site-page", strings.NewReader(`{"doc":"","html":"`+strings.Repeat("x", 80)+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer mk_FullKeyFullKeyFullKeyFullKey0123456789")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an API key wrote the page: %d %s", rec.Code, rec.Body.String())
	}
}

func ptrTo[T any](v T) *T { return &v }

// The panel's own node answers its TLS protocols that name no SNI by the panel's domain
// (domain.EndpointName): the secure preset puts the first of two such protocols behind the
// router and leaves the second, which would ask for the same name, to the admin.
func TestSecurePresetNamesTheLocalNodeTLSByThePanelDomain(t *testing.T) {
	p := posture{own: []string{"panel.example.com"}, panelPort: 21355, page: "cats", pagePick: "cats", fragment: "record", nodes: []postureNode{{
		node: db.Node{ID: 1, Name: "main", Enabled: 1},
		inbounds: []db.Inbound{
			postureInbound(t, 1, "tls-vision", presets.PresetTLSVision, "3443", ""),
			postureInbound(t, 2, "tls-xhttp", presets.PresetTLSXHTTP, "2443", ""),
		},
		endpoint: "panel.example.com",
	}}}
	got := postureLines(p.secure())
	for _, want := range []string{"tls-vision through_443", "tls-xhttp same_name (manual)", "router_on"} {
		if !slices.Contains(got, want) {
			t.Errorf("no %q in %v", want, got)
		}
	}
	if slices.Contains(got, "tls-xhttp through_443") {
		t.Errorf("both TLS protocols behind the router under one name: %v", got)
	}
}
