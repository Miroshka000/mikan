package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/settings"
)

const (
	shopItx     = "itx_BQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fICEiIyQ"
	shopAccount = "acc_Q5TZ2M4K7W3C5R7B6N2D"
	shopTgID    = 700700
	shopOther   = 700701
)

// newShopWorld is a panel that sells a plan from the balance alone, with a client in a live
// interaction with the addon.
func newShopWorld(t *testing.T) (w *v3World, mine int64) {
	t.Helper()
	w = newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"accounts:read": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}, "catalog:read": {}}, nil)
	cfg := billing.Config{Enabled: true, AllowNew: true, Balance: billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "card"}}
	if err := settings.Set(t.Context(), settings.New(w.st.Q), billing.KeyConfig, cfg); err != nil {
		t.Fatal(err)
	}
	mine = w.addUser("anna")
	w.exec(`UPDATE tariffs SET on_sale = 1, price_rub = 19900 WHERE id = (SELECT tariff_id FROM users WHERE id = $1)`, mine)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, mine, shopTgID)
	w.exec(`INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at) VALUES ($1, $2, $3, $4, 'bot', 1, $5)`,
		secure.SHA256Hex(shopItx), v3IID, shopAccount, shopTgID, w.now().Add(time.Hour).Unix())
	return w, mine
}

// The operations of an account take a live interaction with that very account, and a subscription of
// another account is as one that does not exist.
func TestAccountShopRefusals(t *testing.T) {
	w, mine := newShopWorld(t)
	theirs := w.addUser("boris")
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, theirs, shopOther)
	itx := []string{v3auth.InteractionHeader, shopItx}
	base := "/api/v1/accounts/" + shopAccount
	for _, c := range []struct {
		name, path string
		headers    []string
		status     int
		code       string
	}{
		{"offers without an interaction", base + "/offers", nil, http.StatusForbidden, "interaction_required"},
		{"promo codes without an interaction", base + "/promocodes", nil, http.StatusForbidden, "interaction_required"},
		{"another account", "/api/v1/accounts/acc_AAAAAAAAAAAAAAAAAAAA/offers", itx, http.StatusNotFound, "object_denied"},
		{"another's subscription", base + "/offers?user=" + strconv.FormatInt(theirs, 10), itx, http.StatusNotFound, "object_denied"},
		{"no such subscription", base + "/offers?user=99999999", itx, http.StatusNotFound, "object_denied"},
		{"an unknown kind", base + "/offers?kind=gift", itx, http.StatusUnprocessableEntity, "validation failed"},
		{"one's own subscription", base + "/offers?user=" + strconv.FormatInt(mine, 10), itx, http.StatusOK, ""},
		{"promo codes", base + "/promocodes", itx, http.StatusOK, ""},
	} {
		expect(t, c.name, w.addon(http.MethodGet, c.path, "", c.headers...), c.status, c.code)
	}
	w.grant(map[string]v3store.StoredPermission{"catalog:read": {}}, nil)
	expect(t, "no accounts:read", w.addon(http.MethodGet, base+"/offers", "", itx...), http.StatusForbidden, "scope_denied")
}

// A payment from the balance is offered by every addon: one that is not mikan's own has the panel ask
// the subscriber first (create-account-invoice).
func TestShopOffersTheBalance(t *testing.T) {
	w, _ := newShopWorld(t)
	itx := []string{v3auth.InteractionHeader, shopItx}
	for _, path := range []string{"/api/v1/shop", "/api/v1/accounts/" + shopAccount + "/offers"} {
		if got := w.addon(http.MethodGet, path, "", itx...); got.status != http.StatusOK || !strings.Contains(got.body, `"method":"balance"`) {
			t.Errorf("%s: %d %s", path, got.status, got.body)
		}
	}
}
