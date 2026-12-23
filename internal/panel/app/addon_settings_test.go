package app

import (
	"net/http"
	"strings"
	"testing"
)

// The way of the settings from the admin's form to the addon (spec §12.5): the panel keeps what he
// saved, unchecked while the addon takes no work, and the addon reads it at its own listener.
func TestAdminPanelSavesAnAddonsSettings(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.DataDir = true, t.TempDir() })
	_, bundle := frameBundle(t)
	token := h.runFrameAddon("refs", bundle)
	const manifest = `{"manifest": 3, "ref": "local/refs", "version": "1.0.0", "name": {"en": "Referrals"}, "description": {"en": "Referrals"},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "external"},
		"settings": {"type": "object", "properties": {"days": {"type": "integer", "title": {"en": "Days"}}}}}`
	if _, err := h.st.DB.Exec(`WITH m AS (INSERT INTO addon_manifests (sha256, body, ref, version, created_at)
			VALUES (encode(sha256(convert_to($1, 'UTF8')), 'hex'), convert_to($1, 'UTF8'), 'local/refs', '1.0.0', 1) RETURNING sha256)
		UPDATE addon_grants_v3 SET manifest_sha256 = m.sha256 FROM m`, manifest); err != nil {
		t.Fatal(err)
	}
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	path := "/" + adminPath + "/api/v1/addon-installs/refs/settings"
	resp, body := h.do(http.MethodPut, path, map[string]any{"rev": 0, "values": map[string]any{"days": 7}}, map[string]string{"X-CSRF-Token": h.csrf})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"verified":"unchecked"`) {
		t.Fatalf("the save: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(http.MethodGet, path, nil, nil); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"values":{"days":7}`) {
		t.Errorf("the form: %d %s", resp.StatusCode, body)
	}
	got := h.addon(http.MethodGet, "/api/v1/addon/settings", "", "Bearer "+token)
	if want := `{"values":{"days":7},"secrets":{},"rev":1,"verified":"unchecked"}` + "\n"; got.Code != http.StatusOK || got.Body.String() != want {
		t.Errorf("the addon reads %d %s, want %s", got.Code, got.Body, want)
	}
}
