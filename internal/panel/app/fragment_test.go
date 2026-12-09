package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/sub/apps"
)

// The admin's default way of splitting the TLS hello reaches every address that says
// nothing of its own: Happ with a known xray gets a mask of the connection (finalmask), one
// whose xray is unknown the freedom outbound, a Clash app whose core takes them
// fragment-opts (Citrus by its release, Kabosu when it lists fragment in X-Mikan-Features),
// stock mihomo nothing. Off, nothing is split.
func TestTLSFragmentSetting(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := domain.Seed(ctx, h.st, h.now); err != nil {
		t.Fatal(err)
	}
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{settings.KeyPublicHost: "203.0.113.10", settings.KeyPanelPort: 21355} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	tariffs, err := h.st.Q.ListTariffs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return h.now }
	u, err := domain.NewUsers(h.st, domain.NewPool(h.st, clock), noChanges{}, clock).Create(ctx, domain.CreateInput{Name: "a", TariffID: tariffs[1].ID})
	if err != nil {
		t.Fatal(err)
	}
	api := "/" + adminPath + "/api/v1"
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	csrf := map[string]string{"X-CSRF-Token": h.csrf}
	var s struct {
		TLSFragment string `json:"tls_fragment"`
	}
	resp, body := h.do(http.MethodGet, api+"/settings", nil, nil)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &s) != nil || s.TLSFragment != "off" {
		t.Fatalf("default: %d %s", resp.StatusCode, body)
	}
	fetchWith := func(hd map[string]string) string {
		t.Helper()
		resp, body := h.do(http.MethodGet, "/"+subPath+"/"+u.SubToken, nil, hd)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%v: %d", hd, resp.StatusCode)
		}
		return string(body)
	}
	fetch := func(ua string) string {
		t.Helper()
		return fetchWith(map[string]string{"User-Agent": ua})
	}
	kabosu := func(features string) map[string]string {
		return map[string]string{"User-Agent": "kabosu://", apps.OwnHeader: "kabosu/0.3.0", apps.FeaturesHeader: features}
	}
	const (
		masked    = "Happ/4.7.0/Android/1"
		unknown   = "Happ/4.7.0/iOS/1"
		clashfest = "mihomo/1.19.34 ClashFest/1.4.2 (xdrive; fragment)"
		citrus    = "clash.meta/v1.0.0-beta.4 citrus/v1.0.0-beta.4"
		stock     = "mihomo/1.19.34"
	)
	for _, ua := range []string{masked, unknown, clashfest, citrus, stock} {
		if p := fetch(ua); strings.Contains(p, "tlshello") {
			t.Fatalf("%s splits with the setting off:\n%.600s", ua, p)
		}
	}
	if p := fetchWith(kabosu("groups, conn, fragment")); strings.Contains(p, "tlshello") {
		t.Fatalf("Kabosu splits with the setting off:\n%.600s", p)
	}
	if resp, body := h.do(http.MethodPatch, api+"/settings", map[string]any{"tls_fragment": "fast"}, csrf); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("an unknown way accepted: %d %s", resp.StatusCode, body)
	}
	resp, body = h.do(http.MethodPatch, api+"/settings", map[string]any{"tls_fragment": "record"}, csrf)
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &s) != nil || s.TLSFragment != "record" {
		t.Fatalf("set: %d %s", resp.StatusCode, body)
	}
	// The seeded protocols are REALITY ones: Xray and the Clash apps that can split theirs.
	if p := fetch(masked); !strings.Contains(p, `"type": "fragment"`) || strings.Contains(p, `"fragment-record"`) {
		t.Fatalf("Happ of a known xray:\n%.1500s", p)
	}
	if p := fetch(unknown); strings.Contains(p, `"type": "fragment"`) || !strings.Contains(p, `"fragment-record"`) {
		t.Fatalf("Happ of an unknown xray:\n%.1500s", p)
	}
	if p := fetch(clashfest); !strings.Contains(p, "fragment-opts:") {
		t.Fatalf("ClashFest:\n%.1500s", p)
	}
	if p := fetch(citrus); !strings.Contains(p, "fragment-opts:") {
		t.Fatalf("Citrus 1.0.0-beta.4:\n%.1500s", p)
	}
	if p := fetchWith(kabosu("groups, conn, fragment")); !strings.Contains(p, "fragment-opts:") {
		t.Fatalf("Kabosu that lists fragment:\n%.1500s", p)
	}
	if p := fetchWith(kabosu("groups, conn")); strings.Contains(p, "fragment-opts") {
		t.Fatalf("Kabosu that does not list fragment:\n%.1500s", p)
	}
	if p := fetch(stock); strings.Contains(p, "fragment-opts") {
		t.Fatalf("stock mihomo:\n%.1500s", p)
	}
	if resp, _ := h.do(http.MethodPatch, api+"/settings", map[string]any{"tls_fragment": "off"}, csrf); resp.StatusCode != http.StatusOK {
		t.Fatalf("off: %d", resp.StatusCode)
	}
	if p := fetch(masked); strings.Contains(p, `"tlshello"`) {
		t.Fatalf("split after off:\n%.600s", p)
	}
}
