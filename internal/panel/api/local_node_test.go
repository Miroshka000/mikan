package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
)

// A panel installed alone tells the UI so (local_node, in the admin's me), and refuses with
// no_local_node, a 409 the UI words, what would go to its own node: its health asked without
// an id, an inbound or a check without a node, a scan around it. node 1 here is an own node
// the database has all the same (a backup's); a remote node is as before.
func TestPanelWithoutLocalNode(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.LocalNodeOff, d.Nodes = true, nil
		d.Inbounds = domain.NewInbounds(d.Store, nil, d.Now)
		d.Inbounds.SetLocalNodeOff(true)
	})
	code, body := f.send(http.MethodGet, "/api/v1/auth/me", "")
	var me MeBody
	if code != http.StatusOK || json.Unmarshal([]byte(body), &me) != nil || me.LocalNode {
		t.Fatalf("me: %d %s", code, body)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/node", ""},
		{http.MethodGet, "/api/v1/node?id=1", ""},
		{http.MethodPost, "/api/v1/inbounds", `{"preset": "anytls"}`},
		{http.MethodPost, "/api/v1/inbounds", `{"preset": "anytls", "node_id": 1}`},
		{http.MethodPost, "/api/v1/inbounds/validate", `{"config": "type: anytls"}`},
		{http.MethodPost, "/api/v1/inbounds/scan-targets", ""},
		{http.MethodPost, "/api/v1/nodes/1/defaults", ""},
		{http.MethodPost, "/api/v1/nodes/1/check", ""},
	} {
		code, body := f.send(c.method, c.path, c.body)
		if code != http.StatusConflict || !strings.Contains(body, `"no_local_node"`) {
			t.Errorf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if code, body := f.send(http.MethodGet, "/api/v1/node?id=2", ""); code != http.StatusOK {
		t.Errorf("a remote node's health: %d %s", code, body)
	}
	if code, body := f.send(http.MethodPost, "/api/v1/inbounds", `{"preset": "anytls", "node_id": 2}`); code != http.StatusCreated {
		t.Errorf("an inbound on a remote node: %d %s", code, body)
	}
}

// The panel's own node, and one panel installed alone has not: me says which, and only the
// own node's inbounds hold the subscription's port on the panel's server. The panel's own
// port is the panel's with its node or without.
func TestLocalNodeFlagAndTheSubPort(t *testing.T) {
	ctx := context.Background()
	for _, off := range []bool{false, true} {
		f := newHostFixture(t, false, func(d *Deps) { d.LocalNodeOff = off })
		code, body := f.send(http.MethodGet, "/api/v1/auth/me", "")
		var me MeBody
		if code != http.StatusOK || json.Unmarshal([]byte(body), &me) != nil || me.LocalNode == off {
			t.Errorf("off %v: me %d %s", off, code, body)
		}
		// 8443/tcp is the own node's VLESS Vision, a default inbound.
		h := &handlers{d: f.deps}
		refused, err := h.checkSubPort(ctx, 8443)
		if err != nil || (refused != nil) == off {
			t.Errorf("off %v: the sub port on the own node's inbound: %+v %v", off, refused, err)
		}
		if err := settings.Set(ctx, f.deps.Settings, settings.KeyPanelPort, 21355); err != nil {
			t.Fatal(err)
		}
		refused, err = h.checkSubPort(ctx, 21355)
		if err != nil || refused == nil || refused.Message != "sub_port_panel" {
			t.Errorf("off %v: the sub port on the panel's port: %+v %v", off, refused, err)
		}
	}
}
