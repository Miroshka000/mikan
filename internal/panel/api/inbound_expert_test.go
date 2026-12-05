package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// expertNode is the fixture's remote node (2) in expert mode.
func expertNode(t *testing.T, f *hostFixture) int64 {
	t.Helper()
	if err := f.st.SetNodeMode(context.Background(), db.SetNodeModeParams{ID: 2, Mode: domain.NodeModeExpert, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	return 2
}

// The expert fields of an inbound are the admin's session's: a full key may not set the
// client configs of every format (they send clients anywhere, as the client endpoint does)
// or an own certificate (its key outlasts any access), and a reader that may not see secrets
// gets the client configs hidden in the template as well as out of the view.
func TestInboundExpertFieldsNeedSession(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds, d.Nodes = domain.NewInbounds(d.Store, nil, d.Now), nil
	})
	node := strconv.FormatInt(expertNode(t, f), 10)
	code, body := f.send(http.MethodPost, "/api/v1/inbounds", `{"type": "anytls", "node_id": `+node+`, "client_formats": {"clash": {"password": "CLASH-PASS"}}}`)
	if code != http.StatusCreated {
		t.Fatalf("create in the session: %d %s", code, body)
	}
	var in InboundView
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/inbounds/" + strconv.FormatInt(in.ID, 10)

	for _, r := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/inbounds", `{"type": "anytls", "node_id": ` + node + `, "client_formats": {"uri": "anytls://x@{server}:{port}"}}`},
		{http.MethodPost, "/api/v1/inbounds", `{"type": "anytls", "node_id": ` + node + `, "cert_pem": "-----BEGIN CERTIFICATE-----", "key_pem": "-----BEGIN PRIVATE KEY-----"}`},
		{http.MethodPatch, path, `{"client_formats": {"clash": {"server": "elsewhere.example.com"}}}`},
		{http.MethodPatch, path, `{"clear_client_formats": true}`},
		{http.MethodPatch, path, `{"key_pem": "-----BEGIN PRIVATE KEY-----"}`},
		{http.MethodPatch, path, `{"clear_cert": true}`},
	} {
		req := httptest.NewRequest(r.method, r.path, strings.NewReader(r.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer mk_FullKeyFullKeyFullKeyFullKey0123456789")
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "session_only") {
			t.Errorf("a full key %s %s: %d %s", r.method, r.body, rec.Code, rec.Body.String())
		}
	}
	// A false switch asks for nothing.
	req := httptest.NewRequest(http.MethodPatch, path, strings.NewReader(`{"clear_cert": false, "display_name": "Key-named"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer mk_FullKeyFullKeyFullKeyFullKey0123456789")
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("a full key's ordinary change: %d %s", rec.Code, rec.Body.String())
	}

	view := func(as string) InboundView {
		t.Helper()
		code, body := f.do(http.MethodGet, "/api/v1/inbounds", as)
		if code != http.StatusOK {
			t.Fatalf("list as %q: %d %s", as, code, body)
		}
		var all []InboundView
		if err := json.Unmarshal([]byte(body), &all); err != nil {
			t.Fatal(err)
		}
		for _, v := range all {
			if v.ID == in.ID {
				return v
			}
		}
		t.Fatalf("inbound %d not listed as %q", in.ID, as)
		return InboundView{}
	}
	if v := view(""); v.ClientFormats == nil || v.ClientFormats.Clash["password"] != "CLASH-PASS" {
		t.Fatalf("the session's view: %+v", v.ClientFormats)
	}
	if v := view("read"); v.ClientFormats != nil || strings.Contains(v.Config, "CLASH-PASS") || !strings.Contains(v.Config, proto.Hidden) {
		t.Fatalf("a read key's view: formats %+v, config:\n%s", v.ClientFormats, v.Config)
	}
}

// A node profile's secrets are hidden from a reader that may not see them, and a profile
// that comes back with them hidden is refused rather than saved with Hidden for a key.
func TestNodeProfileSecretsHidden(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds, d.Nodes = domain.NewInbounds(d.Store, nil, d.Now), nil
	})
	code, body := f.send(http.MethodPost, "/api/v1/node-profiles",
		`{"name": "SS", "items": [{"type": "shadowsocks", "fields": {"cipher": "2022-blake3-aes-128-gcm", "password": "MTIzNDU2Nzg5MDEyMzQ1Ng=="}}]}`)
	if code != http.StatusCreated {
		t.Fatalf("create: %d %s", code, body)
	}
	var prof NodeProfileView
	if err := json.Unmarshal([]byte(body), &prof); err != nil {
		t.Fatal(err)
	}
	code, body = f.do(http.MethodGet, "/api/v1/node-profiles", "read")
	if code != http.StatusOK || strings.Contains(body, "MTIzNDU2Nzg5MDEyMzQ1Ng==") || !strings.Contains(body, proto.Hidden) {
		t.Fatalf("a read key's profiles: %d %s", code, body)
	}
	code, body = f.send(http.MethodPatch, "/api/v1/node-profiles/"+strconv.FormatInt(prof.ID, 10),
		`{"items": [{"type": "shadowsocks", "fields": {"cipher": "2022-blake3-aes-128-gcm", "password": "`+proto.Hidden+`"}}]}`)
	if code != http.StatusUnprocessableEntity || !strings.Contains(body, "profile_secret_hidden") {
		t.Fatalf("a profile back with its secret hidden: %d %s", code, body)
	}
}

// failingDryRun is a node that refuses every template.
type failingDryRun struct{}

func (failingDryRun) Validate(context.Context, int64, nodeapi.ValidateRequest) error {
	return errors.New("refused")
}

// A node's change is stored before the defaults it asks for: when creating them fails, the
// change is still audited.
func TestNodeUpdateAuditedWhenDefaultsFail(t *testing.T) {
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds, d.Nodes = domain.NewInbounds(d.Store, failingDryRun{}, d.Now), nil
	})
	node := expertNode(t, f)
	code, body := f.send(http.MethodPatch, "/api/v1/nodes/"+strconv.FormatInt(node, 10), `{"mode": "auto", "create_defaults": true}`)
	if code == http.StatusOK {
		t.Fatalf("defaults made through a node that refuses them: %s", body)
	}
	n, err := f.st.GetNode(context.Background(), node)
	if err != nil {
		t.Fatal(err)
	}
	if n.Mode != domain.NodeModeAuto || f.audited("node.update") != 1 || f.audited("node.seed_defaults") != 0 {
		t.Fatalf("mode %q, node.update audited %d times, node.seed_defaults %d", n.Mode, f.audited("node.update"), f.audited("node.seed_defaults"))
	}
}
