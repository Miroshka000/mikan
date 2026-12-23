package api

import (
	"encoding/json"
	"net/http"
	"slices"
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

// A payment from the balance is offered by mikan's own addon alone.
func TestShopOffersTheBalanceToOfficialAlone(t *testing.T) {
	w, mine := newShopWorld(t)
	methods := func(path string) []string {
		t.Helper()
		got := w.addon(http.MethodGet, path, "", v3auth.InteractionHeader, shopItx)
		if got.status != http.StatusOK {
			t.Fatalf("%s: %d %s", path, got.status, got.body)
		}
		var out struct {
			Methods []struct{ Method string }
			Items   []struct {
				User   int64
				Prices []struct{ Method string }
			}
		}
		if err := json.Unmarshal([]byte(got.body), &out); err != nil {
			t.Fatal(err)
		}
		found := []string{}
		for _, m := range out.Methods {
			found = append(found, m.Method)
		}
		for _, o := range out.Items {
			if o.User != mine && o.User != 0 {
				t.Errorf("an offer for subscription %d", o.User)
			}
			for _, p := range o.Prices {
				found = append(found, p.Method)
			}
		}
		slices.Sort(found)
		return slices.Compact(found)
	}
	offers := "/api/v1/accounts/" + shopAccount + "/offers"
	if shop, of := methods("/api/v1/shop"), methods(offers); len(shop) != 0 || len(of) != 0 {
		t.Errorf("a community addon is offered %v and %v", shop, of)
	}
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/subs', tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
	for _, path := range []string{"/api/v1/shop", offers} {
		if got := strings.Join(methods(path), ","); got != billing.Balance {
			t.Errorf("%s offers mikan's addon %q", path, got)
		}
	}
}
