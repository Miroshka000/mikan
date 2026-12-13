package app

import (
	"net/http"
	"strings"
	"testing"
)

func TestSMProxyCrypt2Settings(t *testing.T) {
	k := newKeyHarness(t)
	for _, mode := range []string{"crypt2", "off"} {
		resp, raw := k.do(http.MethodPatch, k.api+"/settings", map[string]any{"smproxy_crypt": mode}, k.csrf)
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(raw), `"smproxy_crypt":"`+mode+`"`) {
			t.Fatalf("save %s: %d %s", mode, resp.StatusCode, raw)
		}
	}
	resp, _ := k.do(http.MethodPatch, k.api+"/settings", map[string]any{"smproxy_crypt": "api"}, k.csrf)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatal("invalid mode accepted")
	}
	resp, _ = k.asKey(k.full, http.MethodPatch, "/settings", map[string]any{"smproxy_crypt": "crypt2"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatal("setting must remain session-only")
	}
}
