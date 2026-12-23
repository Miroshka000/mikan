package app

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
)

// The Mini App offers the adapter by its own name and opens its invoice; the website sells nothing until
// the admin has it do so, and then sells by itself and through a relay.
func TestWebCheckoutOverV3(t *testing.T) {
	w, a := newTill(t)
	w.sell()
	w.enable()
	h, ctx, csrf := w.harness, t.Context(), map[string]string{"X-CSRF-Token": w.csrf}
	same := map[string]string{"Sec-Fetch-Site": "same-origin"}
	resp, body := h.do(http.MethodPost, "/"+subPath+"/tg/shop", map[string]any{"init_data": initData(tgToken, 555, h.now)}, same)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"addons":[{"provider":"addon:yookassa","name":"ЮKassa"}]`) {
		t.Fatalf("Mini App shop: %d %s", resp.StatusCode, body)
	}
	resp, body = h.do(http.MethodPost, "/"+subPath+"/tg/pay", map[string]any{"init_data": initData(tgToken, 555, h.now), "tariff_id": w.plan.ID, "provider": "addon:yookassa"}, same)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), checkoutPage+"yk-1") {
		t.Fatalf("Mini App pay: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(http.MethodPost, "/"+subPath+"/tg/pay", map[string]any{"init_data": initData(tgToken, 555, h.now), "tariff_id": w.plan.ID, "provider": "addon:ghost"}, same); resp.StatusCode != http.StatusConflict {
		t.Fatalf("an adapter that is not installed: %d %s", resp.StatusCode, body)
	}
	shop := "/" + subPath + "/shop"
	if resp, _ := h.do(http.MethodGet, shop, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("website shop enabled by default: %d", resp.StatusCode)
	}
	if resp, body := h.do(http.MethodPost, shop+"/offers", map[string]any{}, nil); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"offers":[]`) {
		t.Fatalf("website exposed offers by default: %d %s", resp.StatusCode, body)
	}
	disabledOrder := map[string]any{"checkout_key": strings.Repeat("f", 64), "tariff_id": w.plan.ID, "provider": "addon:yookassa", "email": "buyer@example.com"}
	if resp, body := h.do(http.MethodPost, shop+"/pay", disabledOrder, nil); resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "provider_off") {
		t.Fatalf("website opened invoice by default: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(http.MethodPatch, "/"+adminPath+"/api/v1/payments/settings", map[string]any{"website": true}, csrf); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"website":true`) {
		t.Fatalf("enable website sales: %d %s", resp.StatusCode, body)
	}
	if err := settings.Set(ctx, w.p.Settings, settings.KeyDefaultLang, "ru"); err != nil {
		t.Fatal(err)
	}

	t.Run("web checkout", func(t *testing.T) { testWebCheckout(t, w, a) })
	t.Run("relayed web checkout", func(t *testing.T) { testRelayedWebCheckout(t, w, a) })
}

func testWebCheckout(t *testing.T, w *payWorld, a *payAdapter) {
	t.Helper()
	h, ctx := w.harness, t.Context()
	before := len(a.asked()) // the invoices of the Mini App
	shop := "/" + subPath + "/shop"
	if resp, body := h.do(http.MethodGet, shop, nil, nil); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<body>sub</body>") {
		t.Fatalf("shop page: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(http.MethodPost, shop+"/offers", map[string]any{}, nil); resp.StatusCode != http.StatusOK ||
		!strings.Contains(string(body), `"providers":{"stars":false}`) || !strings.Contains(string(body), `"provider":"addon:yookassa"`) || !strings.Contains(string(body), `"receipt_email":true`) {
		t.Fatalf("public offers: %d %s", resp.StatusCode, body)
	}
	key := strings.Repeat("a", 64)
	order := map[string]any{"checkout_key": key, "tariff_id": w.plan.ID, "provider": "addon:yookassa"}
	if resp, body := h.do(http.MethodPost, shop+"/pay", order, nil); resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "invalid_email") {
		t.Fatalf("email required: %d %s", resp.StatusCode, body)
	}
	order["email"] = "buyer@example.com"
	if resp, body := h.do(http.MethodPost, shop+"/pay", order, map[string]string{"Sec-Fetch-Site": "cross-site"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-site: %d %s", resp.StatusCode, body)
	}
	pay := func() map[string]string {
		t.Helper()
		resp, body := h.do(http.MethodPost, shop+"/pay", order, nil)
		var got map[string]string
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &got) != nil || got["status"] != "pending" || !strings.HasPrefix(got["url"], checkoutPage+"yk-") {
			t.Fatalf("pay: %d %s", resp.StatusCode, body)
		}
		return got
	}
	expectInvoiceError := func() {
		t.Helper()
		resp, body := h.do(http.MethodPost, shop+"/pay", order, nil)
		if resp.StatusCode != http.StatusBadGateway || !strings.Contains(string(body), "invoice_failed") {
			t.Fatalf("expected an invoice failure: %d %s", resp.StatusCode, body)
		}
	}
	type checkoutStatus struct {
		Status    string `json:"status"`
		URL       string `json:"url"`
		Token     string `json:"token"`
		Retryable bool   `json:"retryable"`
	}
	status := func(key string) checkoutStatus {
		t.Helper()
		resp, body := h.do(http.MethodPost, shop+"/status", map[string]string{"checkout_key": key}, nil)
		var got checkoutStatus
		if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &got) != nil {
			t.Fatalf("status: %d %s", resp.StatusCode, body)
		}
		return got
	}
	w.provider.failInvoice.Store(true)
	expectInvoiceError()
	if got := status(key); got.Status != "failed" || !got.Retryable || got.URL != "" {
		t.Fatalf("before reopening the invoice: %+v", got)
	}
	delete(order, "email") // The browser can resume after a reload using the saved order fields.

	// The provider succeeds on the next attempt, but PostgreSQL refuses the URL.
	setConstraint := func(query string) {
		t.Helper()
		if _, err := h.st.DB.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	setConstraint("ALTER TABLE payments ADD CONSTRAINT test_no_web_payment_url CHECK (pay_url NOT LIKE '" + checkoutPage + "yk-%') NOT VALID")
	expectInvoiceError()
	setConstraint("ALTER TABLE payments DROP CONSTRAINT test_no_web_payment_url")

	first := pay()
	reference := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	if first["reference"] != reference {
		t.Fatalf("checkout return reference: %v", first)
	}
	if again := pay(); again["url"] != first["url"] {
		t.Fatalf("retry created a different invoice: %v, %v", first, again)
	}
	order["email"] = "other@example.com"
	if resp, body := h.do(http.MethodPost, shop+"/pay", order, nil); resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "checkout_conflict") {
		t.Fatalf("changed email on replay: %d %s", resp.StatusCode, body)
	}
	order["email"] = "buyer@example.com"
	asked := a.asked()[before:]
	if len(asked) != 3 {
		t.Fatalf("the adapter got %d invoice requests, want 3", len(asked))
	}
	if key := asked[0].Key; key == "" || asked[1].Key != key || asked[2].Key != key {
		t.Fatal("failed invoice retries did not reuse the original payment idempotency key")
	}
	if got := status(key); got.Status != "pending" || got.Token != "" || got.Retryable {
		t.Fatalf("before payment: %v", got)
	}
	setWebsite := func(enabled bool) {
		t.Helper()
		api := "/" + adminPath + "/api/v1/payments/settings"
		if resp, body := h.do(http.MethodPatch, api, map[string]bool{"website": enabled}, map[string]string{"X-CSRF-Token": h.csrf}); resp.StatusCode != http.StatusOK {
			t.Fatalf("set website sales to %t: %d %s", enabled, resp.StatusCode, body)
		}
	}
	setWebsite(false)
	if resp, _ := h.do(http.MethodGet, shop, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("disabled storefront page: %d", resp.StatusCode)
	}
	if resp, _ := h.do(http.MethodGet, shop+"?checkout="+reference, nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("return to an existing order after disabling website sales: %d", resp.StatusCode)
	}
	if resp, _ := h.do(http.MethodPost, shop+"/status", map[string]string{"checkout_key": strings.Repeat("b", 64)}, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong key: %d", resp.StatusCode)
	}
	w.provider.paid(extOf(first["url"]))
	h.p.Billing.Reconcile(ctx)
	got := status(key)
	if got.Status != "applied" || got.Token == "" {
		t.Fatalf("after payment: %v", got)
	}
	u, err := h.st.Q.GetUserBySubToken(ctx, got.Token)
	if err != nil || u.Source != domain.UserFromWeb || u.Contact != "buyer@example.com" || u.Note != "Покупка на сайте" || !strings.HasPrefix(u.Name, "Заказ с сайта ") {
		t.Fatalf("web subscriber: source %s, contact %q, error %v", u.Source, u.Contact, err)
	}
	if _, err := h.st.Q.GetTgLink(ctx, u.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("subscriber has a Telegram link before linking: %v", err)
	}
	setWebsite(true)

	order["checkout_key"] = strings.Repeat("c", 64)
	order["token"] = strings.Repeat("z", 24)
	for _, action := range []string{"offers", "pay"} {
		if resp, body := h.do(http.MethodPost, shop+"/"+action, order, nil); resp.StatusCode != http.StatusNotFound || !strings.Contains(string(body), "not_yours") {
			t.Fatalf("wrong renewal token at %s: %d %s", action, resp.StatusCode, body)
		}
	}
	delete(order, "email")
	order["token"] = u.SubToken
	w.provider.paid(extOf(pay()["url"]))
	h.p.Billing.Reconcile(ctx)
	renewed, err := h.st.Q.GetUser(ctx, u.ID)
	if err != nil || renewed.SubToken != u.SubToken || renewed.ExpiresAt.Int64 <= u.ExpiresAt.Int64 {
		t.Fatalf("renewal: expiry %v, error %v", renewed.ExpiresAt, err)
	}
	if got := status(order["checkout_key"].(string)); got.Status != "applied" || got.Token != "" {
		t.Fatalf("renewal status: %v", got)
	}
	if resp, body := h.do(http.MethodPost, fmt.Sprintf("/%s/api/v1/users/%d/reissue", adminPath, u.ID), nil, map[string]string{"X-CSRF-Token": h.csrf}); resp.StatusCode != http.StatusOK {
		t.Fatalf("reissue: %d %s", resp.StatusCode, body)
	}
	if got := status(key); got.Status != "applied" || got.Token != "" {
		t.Fatalf("rotated token is accessible from the old checkout: %v", got)
	}

	expiredKey := strings.Repeat("d", 64)
	order["checkout_key"] = expiredKey
	order["email"] = "buyer@example.com"
	delete(order, "token")
	w.provider.failInvoice.Store(true)
	expectInvoiceError()
	payload := fmt.Sprintf("web_%x", sha256.Sum256([]byte(expiredKey)))
	_, err = h.st.DB.ExecContext(ctx, "UPDATE payments SET created_at = $1, status = 'pending' WHERE payload = $2", time.Now().Add(-48*time.Hour).Unix(), payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.st.DB.ExecContext(ctx, `INSERT INTO web_invoice_leases (payment_id, lease_until)
		SELECT id, $1 FROM payments WHERE payload = $2`, time.Now().Add(time.Minute).Unix(), payload); err != nil {
		t.Fatal(err)
	}
	h.p.Billing.Reconcile(ctx)
	if got := status(expiredKey); got.Status != "pending" || !got.Retryable {
		t.Fatalf("reconcile expired an invoice still being opened: %+v", got)
	}
	if resp, body := h.do(http.MethodPost, shop+"/pay", order, nil); resp.StatusCode != http.StatusConflict || !strings.Contains(string(body), "invoice_in_progress") {
		t.Fatalf("retry while invoice is being opened: %d %s", resp.StatusCode, body)
	}
	if _, err := h.st.DB.ExecContext(ctx, `UPDATE web_invoice_leases SET lease_until = $1
		WHERE payment_id = (SELECT id FROM payments WHERE payload = $2)`, time.Now().Add(-time.Minute).Unix(), payload); err != nil {
		t.Fatal(err)
	}
	calls := len(a.asked())
	resp, body := h.do(http.MethodPost, shop+"/pay", order, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"status":"expired"`) {
		t.Fatalf("expired checkout: %d %s", resp.StatusCode, body)
	}
	if got := status(expiredKey); got.Status != "expired" || got.URL != "" || got.Retryable || len(a.asked()) != calls {
		t.Fatalf("expired invoice was reopened or its status was not saved: %v", got)
	}
	const renewal = 3 // was ordered without an address for the receipt
	for i, o := range a.asked()[before:] {
		if !strings.Contains(o.ReturnURL, "/shop?checkout=") || (o.ReceiptEmail != "buyer@example.com" && (i != renewal || o.ReceiptEmail != "")) {
			t.Errorf("the adapter was asked for %+v", o)
		}
	}
}

func testRelayedWebCheckout(t *testing.T, w *payWorld, a *payAdapter) {
	t.Helper()
	h, ctx := w.harness, t.Context()
	set := settings.New(h.st.Q)
	if err := settings.Set(ctx, set, settings.KeySubDomain, "edge.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(ctx, set, settings.KeySubExternal, true); err != nil {
		t.Fatal(err)
	}

	api := "/" + adminPath + "/api/v1/api-keys"
	resp, body := h.do(http.MethodPost, api, map[string]any{"name": "edge", "scope": "subscription", "password": password}, map[string]string{"X-CSRF-Token": h.csrf})
	var key struct {
		Key string `json:"key"`
	}
	if resp.StatusCode != http.StatusCreated || json.Unmarshal(body, &key) != nil || key.Key == "" {
		t.Fatalf("create relay key: %d %s", resp.StatusCode, body)
	}
	shop := "/" + subPath + "/relay/shop"
	if resp, _ := h.do(http.MethodGet, shop, nil, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unauthenticated relay: %d", resp.StatusCode)
	}
	headers := map[string]string{"Authorization": "Bearer " + key.Key, "Origin": "https://edge.example.com", "X-Mikan-Client-IP": "192.0.2.1"}
	if resp, body := h.do(http.MethodGet, shop, nil, headers); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<body>sub</body>") {
		t.Fatalf("relayed shop: %d %s", resp.StatusCode, body)
	}
	if resp, body := h.do(http.MethodPost, shop+"/offers", map[string]any{}, headers); resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "addon:yookassa") {
		t.Fatalf("relayed offers: %d %s", resp.StatusCode, body)
	}
	checkoutKey := strings.Repeat("e", 64)
	order := map[string]any{"checkout_key": checkoutKey, "tariff_id": w.plan.ID, "email": "edge-buyer@example.com", "provider": "addon:yookassa"}
	resp, body = h.do(http.MethodPost, shop+"/pay", order, headers)
	var opened struct{ URL string }
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &opened) != nil || !strings.HasPrefix(opened.URL, checkoutPage+"yk-") {
		t.Fatalf("relayed payment: %d %s", resp.StatusCode, body)
	}
	// The buyer comes back to the edge, and the provider sends its notifications to the panel.
	asked := a.asked()
	if last := asked[len(asked)-1]; last.ReceiptEmail != "edge-buyer@example.com" || !strings.HasPrefix(last.ReturnURL, "https://edge.example.com/"+subPath+"/shop?checkout=") ||
		!strings.HasPrefix(last.WebhookURL, "https://203.0.113.10:21355/"+subPath+"/pay/addon/yookassa/") {
		t.Fatalf("the adapter was asked for %+v", last)
	}

	w.provider.paid(extOf(opened.URL))
	h.p.Billing.Reconcile(ctx)
	resp, body = h.do(http.MethodPost, shop+"/status", map[string]string{"checkout_key": checkoutKey}, headers)
	var purchase struct {
		Status string `json:"status"`
		Token  string `json:"token"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &purchase) != nil || purchase.Status != "applied" || purchase.Token == "" {
		t.Fatalf("relayed checkout status: %d %s", resp.StatusCode, body)
	}
	user, err := h.st.Q.GetUserBySubToken(ctx, purchase.Token)
	if err != nil || user.Contact != order["email"] {
		t.Fatalf("relayed purchase contact: %q, %v", user.Contact, err)
	}

	// A polled key gets more requests than the catalog. Both have their own IP budget.
	for _, tc := range []struct {
		path string
		max  int
	}{
		{"offers", 60},
		{"status", 120},
	} {
		headers["X-Mikan-Client-IP"] = "192.0.2.2"
		for n := range tc.max + 1 {
			resp, _ := h.do(http.MethodPost, shop+"/"+tc.path, map[string]string{"checkout_key": checkoutKey}, headers)
			if n < tc.max && resp.StatusCode != http.StatusOK {
				t.Fatalf("%s request %d: %d", tc.path, n+1, resp.StatusCode)
			}
			if n == tc.max && (resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "") {
				t.Fatalf("%s should be rate-limited: %d", tc.path, resp.StatusCode)
			}
		}
	}
}

// extOf is the provider's name of the invoice paid at page.
func extOf(page string) string { return strings.TrimPrefix(page, checkoutPage) }
