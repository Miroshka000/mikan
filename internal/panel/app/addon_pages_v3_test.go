package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The admin panel opens the page of an addon by what the API tells of it (spec §8.6): the address of
// the frame has the page once the addon uploaded it, and a call of the page is told that the addon
// takes no work.
func TestAdminPanelOpensAnAddonsPage(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.DataDir = true, t.TempDir() })
	archive, bundle := frameBundle(t)
	token := h.runFrameAddon("refs", bundle)
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	base := "/" + adminPath + "/api/v1/addon-installs/refs/pages"
	type pages struct {
		Ready           bool
		FrameURL        string `json:"frame_url"`
		RecommendDomain bool   `json:"recommend_domain"`
	}
	read := func() (view pages) {
		t.Helper()
		resp, body := h.do(http.MethodGet, base, nil, nil)
		if err := json.Unmarshal(body, &view); resp.StatusCode != http.StatusOK || err != nil {
			t.Fatalf("the pages: %d %s", resp.StatusCode, body)
		}
		return view
	}
	if view := read(); view.Ready || view.FrameURL != "" || !view.RecommendDomain {
		t.Errorf("before the upload: %+v", view)
	}
	if got := h.addon(http.MethodPut, "/api/v1/addon/ui/bundle", string(archive), "Bearer "+token); got.Code != http.StatusNoContent {
		t.Fatalf("upload: %d %s", got.Code, got.Body)
	}
	view := read()
	if got := frame(h.p.Handler, strings.TrimPrefix(h.ts.URL, "https://"), view.FrameURL); !view.Ready || got.Code != http.StatusOK || got.Body.String() != framePage {
		t.Errorf("the frame at %q: %d %q", view.FrameURL, got.Code, got.Body)
	}
	resp, body := h.do(http.MethodPost, base+"/settings/rpc", map[string]any{"method": "summary", "lang": "en"}, map[string]string{"X-CSRF-Token": h.csrf})
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") != "5" || !strings.Contains(string(body), `"addon_unavailable"`) {
		t.Errorf("a call: %d %s", resp.StatusCode, body)
	}
}

// A panel that runs no addons of v3 has no pages of theirs, though its database keeps some.
func TestAdminPanelHasNoPagesWithoutAddonsV3(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.DataDir = t.TempDir() })
	_, bundle := frameBundle(t)
	h.runFrameAddon("refs", bundle)
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatal("login")
	}
	resp, body := h.do(http.MethodGet, "/"+adminPath+"/api/v1/addon-installs/refs/pages", nil, nil)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), `"addon_no_pages"`) {
		t.Errorf("the pages: %d %s", resp.StatusCode, body)
	}
}
