package api

import (
	"net/http"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// What the addon reports of itself is kept for the admin, plain text on one line in the languages
// he has, and a change of its status or code goes to the journal once (§12.4).
func TestAddonReportsItsStatus(t *testing.T) {
	w := newV3World(t)
	report := func(body string) addonAnswer { return w.addon(http.MethodPost, addonStatusPath, body) }
	lines := func() int64 { return w.count(`SELECT count(*) FROM audit_log WHERE action = 'addon.status'`) }
	expect(t, "the report", report(`{"status": "degraded", "code": "partner_api_down", "message": {"ru": "Партнёр\nне отвечает", "en": "", "de": "Aus"}, "since": 5}`), http.StatusNoContent, "")
	got := w.runtime().Report
	if got.Status != v3auth.ReportDegraded || got.Code != "partner_api_down" || len(got.Message) != 1 || got.Message["ru"] != "Партнёр не отвечает" || !got.At.Equal(w.now()) {
		t.Errorf("kept %+v", got)
	}
	line := lastAuditLine(t, w.st)
	if line.Action != "addon.status" || line.AdminID.Valid || line.TargetID.String != v3IID {
		t.Errorf("the journal has %+v", line)
	}
	for _, want := range []string{`"actor":"addon:` + v3IID + `"`, `"status":"degraded"`, `"code":"partner_api_down"`} {
		if !strings.Contains(line.Details.String, want) {
			t.Errorf("the line has no %s: %s", want, line.Details.String)
		}
	}
	if strings.Contains(line.Details.String, "Партнёр") {
		t.Errorf("the addon's text is in the journal: %s", line.Details.String)
	}

	soon := report(`{"status": "ok"}`)
	expect(t, "a report a moment later", soon, http.StatusTooManyRequests, "rate_limited")
	if soon.value != "status_reports" || soon.retryAfter != "10" {
		t.Errorf("value %q, Retry-After %q", soon.value, soon.retryAfter)
	}
	w.clock.Add(10)
	expect(t, "the same trouble in other words", report(`{"status": "degraded", "code": "partner_api_down", "message": {"en": "Still down"}}`), http.StatusNoContent, "")
	if n := lines(); n != 1 {
		t.Errorf("%d lines for one trouble", n)
	}
	w.clock.Add(10)
	expect(t, "it is over", report(`{"status": "ok"}`), http.StatusNoContent, "")
	if got := w.runtime().Report; got.Status != v3auth.ReportOK || got.Code != "" || len(got.Message) != 0 || lines() != 2 {
		t.Errorf("kept %+v, %d lines", got, lines())
	}
}

// A report over the limits of inbox.yaml is refused with a pointer to the field at fault, and
// nothing of it is kept.
func TestAddonStatusIsBounded(t *testing.T) {
	w := newV3World(t)
	for _, c := range []struct{ name, body, pointer string }{
		{"a status nobody knows", `{"status": "great"}`, "/status"},
		{"an empty status", `{"status": ""}`, "/status"},
		{"a trouble without a code", `{"status": "degraded"}`, "/code"},
		{"a code of 65 characters", `{"status": "degraded", "code": "` + strings.Repeat("a", 65) + `"}`, "/code"},
		{"a code with a space", `{"status": "ok", "code": "all good"}`, "/code"},
		{"a message of 501 characters", `{"status": "degraded", "code": "down", "message": {"ru": "` + strings.Repeat("я", 501) + `"}}`, "/message/ru"},
	} {
		got := w.addon(http.MethodPost, addonStatusPath, c.body)
		expect(t, c.name, got, http.StatusUnprocessableEntity, "problems_invalid")
		if got.value != c.pointer {
			t.Errorf("%s: at %q, want %q", c.name, got.value, c.pointer)
		}
	}
	for name, body := range map[string]string{
		"no status":              `{"code": "down"}`,
		"a status of a number":   `{"status": 1}`,
		"a code of a number":     `{"status": "degraded", "code": 5}`,
		"a message that is text": `{"status": "degraded", "code": "down", "message": "down"}`,
		"a text of a number":     `{"status": "degraded", "code": "down", "message": {"ru": 5}}`,
		"no JSON":                `{`,
	} {
		if got := w.addon(http.MethodPost, addonStatusPath, body); got.status != http.StatusUnprocessableEntity && got.status != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want it refused", name, got.status, got.body)
		}
	}
	expect(t, "a body past 16 KiB", w.addon(http.MethodPost, addonStatusPath, `{"status": "ok", "pad": "`+strings.Repeat("x", addonShortBodyMax)+`"}`),
		http.StatusRequestEntityTooLarge, "body_too_large")
	if got := w.runtime().Report; got.Status != "" {
		t.Errorf("a refused report is kept: %+v", got)
	}
	expect(t, "at the limits", w.addon(http.MethodPost, addonStatusPath, `{"status": "degraded", "code": "`+strings.Repeat("a", 64)+`", "message": {"ru": "`+strings.Repeat("я", 500)+`"}}`),
		http.StatusNoContent, "")
}

// The report is the addon's, by its live token on its own listener.
func TestAddonStatusIsTheAddonListeners(t *testing.T) {
	w := newV3World(t)
	const body = `{"status": "ok"}`
	expect(t, "the admin", w.admin(http.MethodPost, addonStatusPath, body), http.StatusUnauthorized, "wrong_listener")
	expect(t, "no token", call(w.via(v3Peer, true), http.MethodPost, addonStatusPath, body), http.StatusUnauthorized, "unauthorized")
}
