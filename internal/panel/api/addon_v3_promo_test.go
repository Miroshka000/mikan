package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/auth"
)

// adminChange is a change by the admin on the main listener: a session of its own, for the
// CSRF token a change goes with.
func (w *v3World) adminChange(method, path, body string) addonAnswer {
	w.t.Helper()
	admin := w.count(`SELECT id FROM admins WHERE username = 'admin'`)
	cookie, sess, err := auth.NewSessions(w.st.Q, w.now, nil).Create(context.Background(), admin, "127.0.0.1", "test")
	if err != nil {
		w.t.Fatal(err)
	}
	return call(w.via(v3Peer, false), method, path, body, "Cookie", auth.CookieName+"="+cookie, "X-CSRF-Token", sess.CsrfToken)
}

// readPromo is promo:read over every code, with the classes asked for.
func readPromo(fields ...addonauth.FieldClass) map[string]v3store.StoredPermission {
	return map[string]v3store.StoredPermission{"promo:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: fields}}
}

// redemptionsPath is the history of the promo codes searched by q.
func redemptionsPath(q string) string {
	return "/api/v1/promocodes/redemptions?q=" + url.QueryEscape(q)
}

// redemptionsTotal is the total of an answer of the history, failing the test on anything
// but 200.
func redemptionsTotal(t *testing.T, name string, got addonAnswer) int {
	t.Helper()
	if got.status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, got.status, got.body)
	}
	var body struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(got.body), &body); err != nil {
		t.Fatalf("%s: %v (%s)", name, err, got.body)
	}
	return body.Total
}

// A search of the redemptions by a client's id or Telegram id tells whether that account is
// a client, whatever the answer leaves out: an addon searches so only with pii in promo:read,
// and is refused by the query's shape, a miss as a hit. By a part of the code it never does, or
// it would find the code a letter at a time; the admin as before.
func TestAddonV3RedemptionSearchByAccountNeedsPII(t *testing.T) {
	w := newV3World(t)
	user := w.addUser("ann")
	code := w.insertID(`INSERT INTO promo_codes (code, type, value, created_at) VALUES ('SPRING77', 'percent', 5, 1) RETURNING id`)
	w.exec(`INSERT INTO promo_redemptions (promo_id, user_id, tg_id, status, redeemed_at) VALUES ($1, $2, 555000111, 'applied', 1)`, code, user)

	w.grant(readPromo(), nil)
	for _, q := range []string{"555000111", "555000112", strconv.FormatInt(user, 10), "-555000111", " 555000111 ", "spr", "SPRING77", "-"} {
		got := w.addon(http.MethodGet, redemptionsPath(q), "")
		expect(t, "without pii q="+q, got, http.StatusForbidden, "scope_denied")
		if got.value != "promo:read" || strings.Contains(got.body, "SPRING") {
			t.Errorf("without pii q=%q: value %q, body %s", q, got.value, got.body)
		}
	}
	if total := redemptionsTotal(t, "without pii, all", w.addon(http.MethodGet, redemptionsPath(""), "")); total != 1 {
		t.Errorf("without pii, all: total %d, want 1", total)
	}

	w.grant(readPromo(addonauth.ClassPII), nil)
	got := w.addon(http.MethodGet, redemptionsPath("555000111"), "")
	if total := redemptionsTotal(t, "with pii", got); total != 1 || !strings.Contains(got.body, `"tg_id":555000111`) {
		t.Errorf("with pii: %s", got.body)
	}
	expect(t, "with pii, a part of the code", w.addon(http.MethodGet, redemptionsPath("spr"), ""), http.StatusForbidden, "scope_denied")
	if total := redemptionsTotal(t, "digits of the code", w.addon(http.MethodGet, redemptionsPath("77"), "")); total != 0 {
		t.Errorf("the digits of an id found %d redemptions by the code", total)
	}
	for _, q := range []string{"555000111", strconv.FormatInt(user, 10), "spr", "77"} {
		if total := redemptionsTotal(t, "admin q="+q, w.adminGet(redemptionsPath(q))); total != 1 {
			t.Errorf("admin q=%q: total %d, want 1", q, total)
		}
	}
}

// Whoever knows a promo code may use it, so promo:read tells an addon of the codes by id and name
// and never the code itself, in the list or in the redemptions; the admin sees it.
func TestAddonV3PromoCodeIsNotTold(t *testing.T) {
	w := newV3World(t)
	user := w.addUser("ann")
	code := w.insertID(`INSERT INTO promo_codes (code, name, type, value, max_uses, created_at) VALUES ('GIFT-X7Q2', 'a year', 'days', 365, 100, 1) RETURNING id`)
	w.exec(`INSERT INTO promo_redemptions (promo_id, user_id, tg_id, status, redeemed_at) VALUES ($1, $2, 5, 'applied', 1)`, code, user)
	w.grant(readPromo(addonauth.ClassPII), nil)
	for path, shown := range map[string]string{"/api/v1/promocodes": `"name":"a year"`, redemptionsPath(""): fmt.Sprintf(`"promo_id":%d`, code)} {
		got := w.addon(http.MethodGet, path, "")
		expect(t, path, got, http.StatusOK, "")
		if strings.Contains(got.body, "GIFT-X7Q2") || !strings.Contains(got.body, shown) {
			t.Errorf("%s: the addon reads %s", path, got.body)
		}
		if admin := w.adminGet(path); !strings.Contains(admin.body, "GIFT-X7Q2") {
			t.Errorf("%s: the admin reads %s", path, admin.body)
		}
	}
}

// writePromo is promo:write over every code: percent discounts up to 10%, up to 5 uses a
// code, 20 calls a day.
func writePromo() map[string]v3store.StoredPermission {
	return map[string]v3store.StoredPermission{"promo:write": {Objects: []addonauth.Selector{addonauth.SelectorAll},
		Limits: map[string]int64{"discount_pct_max": 10, "uses_per_code_max": 5, "codes_per_day": 20}}}
}

// Switching a code on is how it starts to give its discount: an addon switches on only a code
// within the caps of promo:write that a code it creates is held to, a percent discount up to
// discount_pct_max with max_uses set and up to uses_per_code_max (operations/catalog.yaml).
// A code past them is refused before the switch; switching off is not limited; the admin
// switches on any code as before.
func TestAddonV3EnablePromocodeWithinCaps(t *testing.T) {
	w := newV3World(t)
	code := func(name, kind string, value int64, maxUses any) int64 {
		return w.insertID(`INSERT INTO promo_codes (code, type, value, max_uses, enabled, created_at) VALUES ($1, $2, $3, $4, 0, 1) RETURNING id`,
			name, kind, value, maxUses)
	}
	free, year, fixed := code("FREE100", "percent", 100, nil), code("YEAR", "days", 365, nil), code("FIXED", "fixed", 1, 1)
	unlimited, many, fine := code("NOCAP", "percent", 5, nil), code("MANY", "percent", 5, 6), code("FINE", "percent", 10, 5)
	path := func(id int64) string { return fmt.Sprintf("/api/v1/promocodes/%d/enabled", id) }
	enabled := func(id int64) bool { return w.count(`SELECT enabled FROM promo_codes WHERE id = $1`, id) == 1 }

	w.grant(writePromo(), nil)
	refused := map[int64]string{free: "discount_pct_max", year: "discount_pct_max", fixed: "discount_pct_max",
		unlimited: "uses_per_code_max", many: "uses_per_code_max"}
	for id, budget := range refused {
		got := w.addon(http.MethodPost, path(id), `{"enabled":true}`)
		expect(t, fmt.Sprintf("code %d", id), got, http.StatusForbidden, "budget_exhausted")
		if got.value != budget || got.retryAfter != "" {
			t.Errorf("code %d: value %q, Retry-After %q, want %s and none", id, got.value, got.retryAfter, budget)
		}
	}
	if n := w.count(`SELECT count(*) FROM promo_codes WHERE enabled = 1`); n != 0 {
		t.Fatalf("refused calls switched %d codes on", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'promocode.enabled'`); n != 0 {
		t.Errorf("refused calls wrote %d audit lines", n)
	}
	// The gate spends a call's unit of codes_per_day before the handler runs (addonIdempotent)
	// and gives it back when the handler refuses: the refusals have cost nothing.
	if used := w.count(`SELECT COALESCE(sum(used), 0) FROM addon_budget_use WHERE budget = 'codes_per_day'`); used != 0 {
		t.Errorf("codes_per_day used %d after %d refusals, want 0", used, len(refused))
	}

	expect(t, "within the caps", w.addon(http.MethodPost, path(fine), `{"enabled":true}`), http.StatusOK, "")
	if !enabled(fine) {
		t.Error("the code within the caps is off")
	}
	w.exec(`UPDATE promo_codes SET enabled = 1 WHERE id = $1`, free)
	expect(t, "off past the caps", w.addon(http.MethodPost, path(free), `{"enabled":false}`), http.StatusOK, "")
	if enabled(free) {
		t.Error("switching off past the caps did not switch the code off")
	}
	// A deleted code is not found, whatever its caps would say.
	gone := code("GONE", "percent", 100, nil)
	w.exec(`UPDATE promo_codes SET deleted = 1 WHERE id = $1`, gone)
	expect(t, "deleted", w.addon(http.MethodPost, path(gone), `{"enabled":true}`), http.StatusNotFound, "not_found")

	// The caps are the addon's: the admin switches on any code.
	for _, id := range []int64{free, year, fixed, unlimited, many} {
		expect(t, fmt.Sprintf("admin, code %d", id), w.adminChange(http.MethodPost, path(id), `{"enabled":true}`), http.StatusOK, "")
		if !enabled(id) {
			t.Errorf("the admin's switch left code %d off", id)
		}
	}
	expect(t, "admin, no code", w.adminChange(http.MethodPost, path(1<<40), `{"enabled":true}`), http.StatusNotFound, "not_found")
}
