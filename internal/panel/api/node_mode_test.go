package api

import (
	"crypto/x509"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"mikan/internal/nodetls"
	"mikan/internal/panel/domain"
	"mikan/internal/proto"
)

func TestInboundSchemaEndpoint(t *testing.T) {
	f := newHostFixture(t, false)
	code, body := f.do(http.MethodGet, "/api/v1/inbounds/schema", "")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/inbounds/schema: %d %s", code, body)
	}
	var got []proto.ProtocolSchema
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(proto.Schema()) {
		t.Fatalf("schema count = %d, want %d", len(got), len(proto.Schema()))
	}
}

func TestNodeModeAndSchemaInboundAPI(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	panel, _ := nodetls.Generate("mikan-panel", x509.ExtKeyUsageClientAuth, now)
	f := newHostFixture(t, false, func(d *Deps) {
		d.Inbounds = domain.NewInbounds(d.Store, nil, d.Now)
		d.Nodes = nil
		d.PanelCert = func() (nodetls.Pair, error) { return panel, nil }
	})

	// Reject invalid mode.
	if code, body := f.send(http.MethodPost, "/api/v1/nodes", `{"name":"bad","host":"198.51.100.30","mode":"wizard"}`); code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid mode create: %d %s", code, body)
	}

	// Create manual node: no default inbounds, missing_defaults populated.
	code, body := f.send(http.MethodPost, "/api/v1/nodes", `{"name":"man","host":"198.51.100.31","mode":"manual"}`)
	if code != http.StatusCreated {
		t.Fatalf("create manual node: %d %s", code, body)
	}
	var createdNode struct {
		Node NodeInfo `json:"node"`
	}
	if err := json.Unmarshal([]byte(body), &createdNode); err != nil {
		t.Fatal(err)
	}
	if createdNode.Node.Mode != domain.NodeModeManual {
		t.Fatalf("created node mode = %q, want manual", createdNode.Node.Mode)
	}
	if len(createdNode.Node.MissingDefaults) != len(domain.MissingDefaultPresets(nil)) {
		t.Fatalf("missing defaults = %v, want %d", createdNode.Node.MissingDefaults, len(domain.MissingDefaultPresets(nil)))
	}

	// Switch node to auto with create_defaults=true.
	nodePath := "/api/v1/nodes/" + strconv.FormatInt(createdNode.Node.ID, 10)
	code, body = f.send(http.MethodPatch, nodePath, `{"mode":"auto","create_defaults":true}`)
	if code != http.StatusOK {
		t.Fatalf("patch node auto: %d %s", code, body)
	}
	var patched NodeInfo
	if err := json.Unmarshal([]byte(body), &patched); err != nil {
		t.Fatal(err)
	}
	if patched.Mode != domain.NodeModeAuto || len(patched.MissingDefaults) != 0 {
		t.Fatalf("after create_defaults: mode=%q missing=%v", patched.Mode, patched.MissingDefaults)
	}

	// Settings default_node_mode & node_mode_wizard_done roundtrip.
	code, body = f.send(http.MethodPatch, "/api/v1/settings", `{"default_node_mode":"manual","node_mode_wizard_done":true}`)
	if code != http.StatusOK {
		t.Fatalf("patch settings: %d %s", code, body)
	}
	var sv SettingsView
	if err := json.Unmarshal([]byte(body), &sv); err != nil {
		t.Fatal(err)
	}
	if sv.DefaultNodeMode != domain.NodeModeManual || !sv.ModeWizardDone {
		t.Fatalf("settings after patch: %+v", sv)
	}

	// Create schema-based inbound (Sudoku) and update while preserving redacted secret placeholder.
	code, body = f.send(http.MethodPost, "/api/v1/inbounds", `{
		"node_id": 1,
		"type": "sudoku",
		"display_name": "Sudoku Manual",
		"fields": {"padding-min": 3, "padding-max": 8}
	}`)
	if code != http.StatusCreated {
		t.Fatalf("create sudoku schema inbound: %d %s", code, body)
	}
	var in InboundView
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		t.Fatal(err)
	}
	if in.DisplayName != "Sudoku Manual" || in.SubName != "Sudoku Manual" {
		t.Fatalf("inbound display/sub name = %q/%q, want Sudoku Manual", in.DisplayName, in.SubName)
	}
	origKey, _ := in.Fields["key"].(string)
	if origKey == "" || origKey == proto.Hidden {
		t.Fatalf("expected non-empty secret key in admin InboundView.Fields, got %v", in.Fields["key"])
	}

	code, body = f.send(http.MethodPatch, "/api/v1/inbounds/"+strconv.FormatInt(in.ID, 10), `{
		"fields": {"key": "<hidden>", "padding-min": 4}
	}`)
	if code != http.StatusOK {
		t.Fatalf("patch sudoku inbound: %d %s", code, body)
	}
	var updatedIn InboundView
	if err := json.Unmarshal([]byte(body), &updatedIn); err != nil {
		t.Fatal(err)
	}
	if updatedIn.Fields["padding-min"] != float64(4) && updatedIn.Fields["padding-min"] != 4 {
		t.Fatalf("expected padding-min=4, got %v", updatedIn.Fields["padding-min"])
	}
	if updatedIn.Fields["key"] != origKey {
		t.Fatalf("expected <hidden> patch to preserve key %q, got %v", origKey, updatedIn.Fields["key"])
	}

	// Node Profiles CRUD + apply API.
	code, body = f.send(http.MethodPost, "/api/v1/node-profiles", `{
		"name": "EU Standard",
		"description": "Quick bundle",
		"items": [{"preset": "vless_reality_xhttp"}]
	}`)
	if code != http.StatusCreated {
		t.Fatalf("create profile: %d %s", code, body)
	}
	var np NodeProfileView
	if err := json.Unmarshal([]byte(body), &np); err != nil {
		t.Fatal(err)
	}
	code, body = f.send(http.MethodPost, "/api/v1/node-profiles/"+strconv.FormatInt(np.ID, 10)+"/apply", `{"node_ids":[1]}`)
	if code != http.StatusOK {
		t.Fatalf("apply profile: %d %s", code, body)
	}

	// Sub Snippets CRUD + slug validation API.
	code, body = f.send(http.MethodPost, "/api/v1/sub-snippets", `{
		"slug": "ru-direct",
		"name": "RU Direct",
		"core": "mihomo",
		"body": "- DOMAIN-SUFFIX,ru,DIRECT"
	}`)
	if code != http.StatusCreated {
		t.Fatalf("create snippet: %d %s", code, body)
	}
	var sn SubSnippetView
	if err := json.Unmarshal([]byte(body), &sn); err != nil {
		t.Fatal(err)
	}
	if sn.Placeholder != "{{snippet:ru-direct}}" {
		t.Fatalf("placeholder = %q", sn.Placeholder)
	}
}
