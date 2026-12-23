package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
)

// opened is a permission over what selectors open.
func opened(selectors ...addonauth.Selector) v3store.StoredPermission {
	return v3store.StoredPermission{Objects: selectors}
}

// moneyList is an answer of a list of money.
type moneyList struct {
	Items []struct {
		ID      int64  `json:"id"`
		Account string `json:"account"`
		TgID    int64  `json:"tg_id"`
	} `json:"items"`
	Next    *string           `json:"next_cursor"`
	Totals  []json.RawMessage `json:"totals"`
	Pending int64             `json:"pending"`
	Total   int64             `json:"total"`
}

func (l moneyList) ids() []int64 {
	ids := []int64{}
	for _, i := range l.Items {
		ids = append(ids, i.ID)
	}
	return ids
}

func answered[T any](t *testing.T, name string, got addonAnswer) T {
	t.Helper()
	var out T
	if got.status != http.StatusOK {
		t.Fatalf("%s: %d %s", name, got.status, got.body)
	}
	if err := json.Unmarshal([]byte(got.body), &out); err != nil {
		t.Fatalf("%s: %v (%s)", name, err, got.body)
	}
	return out
}

// moneyWorld is openWorld with money. Its accounts: 42 wrote to the addon, 43 long ago, 50 has the
// tagged subscription, 60 has none.
type moneyWorld struct {
	*openWorld
	payment, topup map[string]int64
}

func newMoneyWorld(t *testing.T) *moneyWorld {
	t.Helper()
	w := &moneyWorld{openWorld: newOpenWorld(t), payment: map[string]int64{}, topup: map[string]int64{}}
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, 50, 1)`, w.ids["tagged"])
	w.exec(`INSERT INTO tg_chats (tg_id, username, created_at, updated_at) VALUES (50, 'vip_name', 1, 1)`)
	for _, p := range []struct {
		name, user string
		tg         int64
	}{
		{"mine", "", 60}, {"contact", "", 42}, {"stale", "", 43}, {"tagged", "tagged", 60}, {"tagged account", "", 50},
		// A subscription is judged before who paid for it, and what others paid for a subscription of
		// a contact or of the installation's own is neither the contact's nor the installation's.
		{"tagged account for plain", "plain", 50}, {"for a contact", "contact", 60}, {"for own", "own", 60}, {"foreign", "foreign", 44},
	} {
		var user any
		if p.user != "" {
			user = w.ids[p.user]
		}
		w.payment[p.name] = w.insertID(`INSERT INTO payments (provider, payload, pay_url, revert, tg_id, kind, user_id, tariff_id, tariff_name, amount, currency, status, created_at, applied_at)
			VALUES ('stars', $1, 'https://pay.example/secret', '{"snapshot":1}', $2, 'new', $3, $4, 'Month', 100, 'XTR', 'applied', 1, $5) RETURNING id`,
			"payload-"+p.name, p.tg, user, w.tariff, w.now().Unix())
	}
	for name, tg := range map[string]int64{"mine": 60, "contact": 42, "tagged account": 50, "foreign": 44} {
		w.topup[name] = w.insertID(`INSERT INTO topups (tg_id, amount, currency, photo, status, created_at) VALUES ($1, 500, 'RUB', 'photo-file-id', 'pending', 1) RETURNING id`, tg)
	}
	w.topup["draft"] = w.insertID(`INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES (60, 500, 'RUB', 'draft', 1) RETURNING id`)
	w.own(v3auth.ResourcePayment, w.payment["mine"])
	w.own(v3auth.ResourceTopup, w.topup["mine"])
	w.own(v3auth.ResourceTopup, w.topup["draft"])
	return w
}

func idsOf(of map[string]int64, names ...string) []int64 {
	ids := []int64{}
	for _, n := range names {
		ids = append(ids, of[n])
	}
	return newest(ids)
}

// The lists of money have what the grant opens and the sums over all of it only under all: what was
// paid in the last 30 days and the top-ups that wait are no addon's with less (РА10).
func TestAddonMoneyLists(t *testing.T) {
	w := newMoneyWorld(t)
	const own, contacts, segment, all = addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorSegment, addonauth.SelectorAll
	vip := v3auth.Segment{Tags: []string{"vip"}}
	every := []string{"mine", "contact", "stale", "tagged", "tagged account", "tagged account for plain", "for a contact", "for own", "foreign"}
	for _, c := range []struct {
		name      string
		scope     string
		selectors []addonauth.Selector
		segment   v3auth.Segment
		want      []int64
	}{
		{"own payments", "billing.payments:read", []addonauth.Selector{own}, v3auth.Segment{}, idsOf(w.payment, "mine")},
		{"payments of contacts", "billing.payments:read", []addonauth.Selector{contacts}, v3auth.Segment{}, idsOf(w.payment, "contact")},
		{"payments of a segment", "billing.payments:read", []addonauth.Selector{segment}, vip, idsOf(w.payment, "tagged", "tagged account")},
		{"payments of an empty segment", "billing.payments:read", []addonauth.Selector{segment}, v3auth.Segment{}, []int64{}},
		{"payments by three", "billing.payments:read", []addonauth.Selector{own, contacts, segment}, vip, idsOf(w.payment, "mine", "contact", "tagged", "tagged account")},
		{"all payments", "billing.payments:read", []addonauth.Selector{all}, v3auth.Segment{}, idsOf(w.payment, every...)},
		{"own top-ups", "billing.topups:read", []addonauth.Selector{own}, v3auth.Segment{}, idsOf(w.topup, "mine")},
		{"top-ups of a segment", "billing.topups:read", []addonauth.Selector{segment}, vip, idsOf(w.topup, "tagged account")},
		{"all top-ups", "billing.topups:read", []addonauth.Selector{all}, v3auth.Segment{}, idsOf(w.topup, "mine", "contact", "tagged account", "foreign")},
	} {
		path := map[string]string{"billing.payments:read": "/api/v1/payments", "billing.topups:read": "/api/v1/topups"}[c.scope]
		w.give(c.scope, c.segment, nil, c.selectors...)
		got, cursor := []int64{}, ""
		for {
			l := answered[moneyList](t, c.name, w.addon(http.MethodGet, path+"?limit=2"+cursor, ""))
			got = append(got, l.ids()...)
			if sums := len(l.Totals) > 0 || l.Pending > 0; sums != slices.Contains(c.selectors, all) {
				t.Errorf("%s: totals %s, pending %d", c.name, l.Totals, l.Pending)
			}
			if l.Next == nil || len(got) > len(every) {
				break
			}
			cursor = "&cursor=" + *l.Next
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// An account is named by its handle always and by its Telegram id with pii alone, and nothing of an
// invoice leaves the panel: no payload, no link to pay, no snapshot, no screenshot.
func TestAddonMoneyNamesTheAccount(t *testing.T) {
	w := newMoneyWorld(t)
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES (60, 987654, 1) ON CONFLICT (tg_id) DO UPDATE SET amount = 987654`)
	for scope, path := range map[string]string{"billing.payments:read": "/api/v1/payments", "billing.topups:read": "/api/v1/topups"} {
		for _, fields := range [][]addonauth.FieldClass{nil, {addonauth.ClassPII}} {
			w.give(scope, v3auth.Segment{}, fields, addonauth.SelectorOwn)
			got := w.addon(http.MethodGet, path, "")
			l := answered[moneyList](t, path, got)
			if len(l.Items) != 1 || !strings.HasPrefix(l.Items[0].Account, "acc_") || (l.Items[0].TgID == 60) != (fields != nil) {
				t.Errorf("%s with %v: %s", path, fields, got.body)
			}
			for _, secret := range []string{"payload", "pay_url", "pay.example", "snapshot", "photo", "balance", "987654"} {
				if strings.Contains(got.body, secret) {
					t.Errorf("%s with %v shows %s: %s", path, fields, secret, got.body)
				}
			}
		}
	}
}

// The pages of money, codes and redemptions take no cursor of another list and no page past 500, and
// the admin's take no cursor; before bounds an addon's page as the admin's.
func TestAddonMoneyPages(t *testing.T) {
	w := newMoneyWorld(t)
	w.grant(map[string]v3store.StoredPermission{"billing.payments:read": opened(addonauth.SelectorAll), "billing.topups:read": opened(addonauth.SelectorAll),
		"promo:read": opened(addonauth.SelectorAll)}, nil)
	_, foreign := listPage{list: "list-users", iid: v3IID, limit: 1}.cut([]int64{9, 8})
	for _, path := range []string{"/api/v1/payments", "/api/v1/topups", "/api/v1/promocodes", "/api/v1/promocodes/redemptions"} {
		for _, query := range []string{"?cursor=" + *foreign, "?limit=501"} {
			if got := w.addon(http.MethodGet, path+query, ""); got.status != http.StatusUnprocessableEntity {
				t.Errorf("%s%s: %d %s", path, query, got.status, got.body)
			}
		}
		if got := w.adminGet(path + "?cursor=" + *foreign); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s, the admin's cursor: %d %s", path, got.status, got.body)
		}
	}
	for _, path := range []string{"/api/v1/promocodes?offset=1", "/api/v1/promocodes/redemptions?offset=1"} {
		if got := w.addon(http.MethodGet, path, ""); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", path, got.status, got.body)
		}
	}
	l := answered[moneyList](t, "before", w.addon(http.MethodGet, fmt.Sprintf("/api/v1/payments?before=%d", w.payment["contact"]), ""))
	if !slices.Equal(l.ids(), idsOf(w.payment, "mine")) {
		t.Errorf("before the second payment: %v", l.ids())
	}
}

func addonPromo(t *testing.T, code string, over map[string]any) string {
	t.Helper()
	return with(t, map[string]any{"code": code, "name": "", "description": "", "type": "percent", "value": 10, "currency": "", "max_uses": 5, "per_user_limit": 1,
		"discount_ttl": 0, "min_order": 0, "max_discount": 0, "tariff_ids": []int64{}, "first_purchase_only": false, "new_users_only": false, "enabled": true}, over)
}

// ownPromo is promo:read and promo:write over the codes of the installation, within the caps of
// writePromo.
func ownPromo() map[string]v3store.StoredPermission {
	write := writePromo()[scopePromoWrite]
	write.Objects = []addonauth.Selector{addonauth.SelectorOwn}
	return map[string]v3store.StoredPermission{scopePromoRead: opened(addonauth.SelectorOwn), scopePromoWrite: write}
}

// An addon makes and changes codes within the caps of promo:write alone, and one refused leaves
// nothing; the codes it made are its own.
func TestAddonPromocodeWithinCaps(t *testing.T) {
	w := newV3World(t)
	w.grant(ownPromo(), nil)
	created := w.addon(http.MethodPost, "/api/v1/promocodes", addonPromo(t, "MINE", nil))
	expect(t, "within the caps", created, http.StatusOK, "")
	id := madeID(t, created)
	path := fmt.Sprintf("/api/v1/promocodes/%d", id)
	before := w.row("promo_codes", id)
	for _, c := range []struct {
		name, at, budget string
		over             map[string]any
	}{
		{"a greater percent", "body.value", budgetDiscountPctMax, map[string]any{"value": 11}},
		{"a fixed sum", "body.type", budgetDiscountPctMax, map[string]any{"type": "fixed", "value": 1, "currency": "RUB"}},
		{"days", "body.type", budgetDiscountPctMax, map[string]any{"type": "days", "value": 1}},
		{"traffic", "body.type", budgetDiscountPctMax, map[string]any{"type": "traffic", "value": 1 << 30}},
		{"no max_uses", "body.max_uses", budgetUsesPerCodeMax, map[string]any{"max_uses": nil}},
		{"more uses", "body.max_uses", budgetUsesPerCodeMax, map[string]any{"max_uses": 6}},
		{"switched off", "body.value", budgetDiscountPctMax, map[string]any{"value": 100, "enabled": false}},
	} {
		for _, call := range []struct{ method, path, code string }{{http.MethodPost, "/api/v1/promocodes", "NEXT"}, {http.MethodPut, path, "MINE"}} {
			got := w.addon(call.method, call.path, addonPromo(t, call.code, c.over))
			expect(t, call.method+" "+c.name, got, http.StatusForbidden, "budget_exhausted")
			if got.value != c.budget || got.retryAfter != "" || !strings.Contains(got.body, `"`+c.at+`"`) {
				t.Errorf("%s %s: value %q, Retry-After %q, want %s at %s: %s", call.method, c.name, got.value, got.retryAfter, c.budget, c.at, got.body)
			}
		}
	}
	if w.row("promo_codes", id) != before || w.count(`SELECT count(*) FROM promo_codes`) != 1 {
		t.Error("a refused call changed the codes")
	}
	expect(t, "a change", w.addon(http.MethodPut, path, addonPromo(t, "MINE", map[string]any{"value": 5})), http.StatusOK, "")
	admins := w.insertID(`INSERT INTO promo_codes (code, type, value, created_at) VALUES ('ADMINS', 'percent', 5, 1) RETURNING id`)
	expect(t, "a code of the admin's", w.addon(http.MethodPut, fmt.Sprintf("/api/v1/promocodes/%d", admins), addonPromo(t, "ADMINS", nil)), http.StatusNotFound, "object_denied")
	expect(t, "the admin", w.admin(http.MethodPut, path, addonPromo(t, "MINE", map[string]any{"type": "days", "value": 365, "max_uses": nil})), http.StatusOK, "")
	expect(t, "its own", w.addon(http.MethodDelete, path, ""), http.StatusNoContent, "")
}

// The caps hold between the check and the write: whatever order a switch by the addon and a change
// of the same code by the admin go in, the addon never switches on what the change made of it.
func TestAddonPromocodeCapsUnderRace(t *testing.T) {
	w := newV3World(t)
	w.grant(ownPromo(), nil)
	id := madeID(t, w.addon(http.MethodPost, "/api/v1/promocodes", addonPromo(t, "MINE", nil)))
	path := fmt.Sprintf("/api/v1/promocodes/%d", id)
	past := addonPromo(t, "MINE", map[string]any{"value": 100, "max_uses": nil, "enabled": false})
	for range 10 {
		w.exec(`UPDATE promo_codes SET value = 10, max_uses = 5, enabled = 0 WHERE id = $1`, id)
		var wg sync.WaitGroup
		wg.Go(func() { w.addon(http.MethodPost, path+"/enabled", `{"enabled":true}`) })
		wg.Go(func() { w.admin(http.MethodPut, path, past) })
		wg.Wait()
		if n := w.count(`SELECT count(*) FROM promo_codes WHERE enabled = 1 AND value = 100`); n != 0 {
			t.Fatal("the addon switched on a code past its caps")
		}
	}
}

// Codes, their history and their sums under own are those of the installation's codes; a deleted one
// is out of the list and the sums of codes, and its history stays.
func TestAddonOwnPromocodesAlone(t *testing.T) {
	w := newV3World(t)
	code := func(name, state string) int64 {
		return w.insertID(`INSERT INTO promo_codes (code, type, value, max_uses, enabled, deleted, created_at) VALUES ($1, 'percent', 5, 5, `+state+`, 1) RETURNING id`, name)
	}
	mine, gone, admins := code("MINE", "1, 0"), code("GONE", "0, 1"), code("ADMINS", "1, 0")
	w.own(v3auth.ResourcePromocode, mine)
	w.own(v3auth.ResourcePromocode, gone)
	used := map[int64]int64{}
	for i, id := range []int64{mine, gone, admins} {
		used[id] = w.insertID(`INSERT INTO promo_redemptions (promo_id, tg_id, status, redeemed_at, days, bytes, discount_amount) VALUES ($1, 555, 'applied', 1, 1, 10, $2) RETURNING id`, id, 100*(i+1))
	}
	w.grant(ownPromo(), nil)
	list := answered[moneyList](t, "codes", w.addon(http.MethodGet, "/api/v1/promocodes", ""))
	if !slices.Equal(list.ids(), []int64{mine}) || list.Total != 1 {
		t.Errorf("own codes: %v (total %d)", list.ids(), list.Total)
	}
	history := w.addon(http.MethodGet, "/api/v1/promocodes/redemptions", "")
	list = answered[moneyList](t, "history", history)
	if !slices.Equal(list.ids(), []int64{used[gone], used[mine]}) || list.Total != 2 || strings.Contains(history.body, "tg_id") {
		t.Errorf("own history: %s", history.body)
	}
	got := answered[PromoStatsView](t, "sums", w.addon(http.MethodGet, "/api/v1/promocodes/stats", ""))
	if want := (PromoStatsView{PromoCodes: 1, Active: 1, SuccessfulActivations: 2, BonusDays: 2, BonusBytes: 20, DiscountAmount: 300}); got != want {
		t.Errorf("own sums: %+v, want %+v", got, want)
	}
	withPII := ownPromo()
	withPII[scopePromoRead] = v3store.StoredPermission{Objects: []addonauth.Selector{addonauth.SelectorOwn}, Fields: []addonauth.FieldClass{addonauth.ClassPII}}
	w.grant(withPII, nil)
	if l := answered[moneyList](t, "a search", w.addon(http.MethodGet, redemptionsPath("555"), "")); l.Total != 2 || !slices.Equal(l.ids(), []int64{used[gone], used[mine]}) {
		t.Errorf("a client found in the history of the admin's code: %+v", l)
	}
	w.grant(readPromo(), nil)
	if all, admin := w.addon(http.MethodGet, "/api/v1/promocodes/stats", ""), w.adminGet("/api/v1/promocodes/stats"); answered[PromoStatsView](t, "all", all) != answered[PromoStatsView](t, "admin", admin) {
		t.Errorf("the sums under all: %s, the admin's %s", all.body, admin.body)
	}
}

// An addon sees, changes and deletes the campaigns it made, each with what came of it alone.
func TestAddonOwnCampaigns(t *testing.T) {
	w := newV3World(t)
	admins := w.insertID(`INSERT INTO campaigns (code, name, created_at) VALUES ('admins', 'Admins', 1) RETURNING id`)
	w.grant(map[string]v3store.StoredPermission{"campaigns:read": opened(addonauth.SelectorOwn), "campaigns:write": over(addonauth.SelectorOwn, fiveChanges)}, nil)
	created := w.addon(http.MethodPost, "/api/v1/campaigns", `{"name":"Mine","code":"mine"}`)
	expect(t, "create", created, http.StatusCreated, "")
	mine := madeID(t, created)
	for tg, campaign := range map[int64]int64{70: mine, 71: admins, 72: admins} {
		w.exec(`INSERT INTO tg_chats (tg_id, created_at, updated_at, campaign_id, campaign_at) VALUES ($1, 1, 1, $2, 1)`, tg, campaign)
		w.exec(`INSERT INTO payments (provider, payload, tg_id, kind, tariff_id, tariff_name, amount, currency, status, created_at, applied_at)
			VALUES ('stars', $1::text, $2, 'new', $3, 'Month', 100, 'XTR', 'applied', 1, 1)`, strconv.FormatInt(tg, 10), tg, w.firstTariff())
	}
	got := answered[[]CampaignView](t, "own", w.addon(http.MethodGet, "/api/v1/campaigns", ""))
	if len(got) != 1 || got[0].ID != mine || got[0].Came != 1 || got[0].Bought != 1 || got[0].RevenueStars != 100 {
		t.Errorf("own campaigns: %+v", got)
	}
	if stats, err := domain.NewCampaigns(w.st, w.now).StatsOf(t.Context(), []int64{mine}, w.now()); err != nil || len(stats) != 0 {
		t.Errorf("since now: %v %v", stats, err)
	}
	expect(t, "the admin's", w.addon(http.MethodDelete, fmt.Sprintf("/api/v1/campaigns/%d", admins), ""), http.StatusNotFound, "object_denied")
	expect(t, "its own", w.addon(http.MethodDelete, fmt.Sprintf("/api/v1/campaigns/%d", mine), ""), http.StatusNoContent, "")
	if got := answered[[]CampaignView](t, "after", w.addon(http.MethodGet, "/api/v1/campaigns", "")); len(got) != 0 {
		t.Errorf("a deleted campaign is listed: %+v", got)
	}
}
