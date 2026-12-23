package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/netfetch"
)

// A suspension ends the requests the panel makes for an addon, and before the host has told what it runs
// nobody has a way out.
func TestPanelMakesTheRequestsOfAddons(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.AddonsV3, o.EgressPolicy = true, t.TempDir() })
	if h.p.addonFetches == nil || h.p.addonHooks().Fetches != h.p.addonFetches {
		t.Fatal("a change of a grant does not reach the requests on their way")
	}
	_, err := h.p.addonFetches.Fetch(t.Context(), "crm", &netfetch.Request{Method: "GET", URL: "https://api.acme.dev/"}, nil)
	var refused *netfetch.Error
	if !errors.As(err, &refused) || refused.Code != addonauth.CodeEgressDenied || refused.Value != "host" {
		t.Errorf("without a policy: %v", err)
	}
	for _, lang := range []string{"ru", "en"} {
		if text := failedChecksText(lang, "crm", "<b>"); !strings.Contains(text, "crm") || !strings.Contains(text, "<code>&lt;b&gt;</code>") || strings.Contains(text, "%!") {
			t.Errorf("%s: %s", lang, text)
		}
	}
}
