package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/account"
	"mikan/internal/panel/addons/bot/links"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
)

// starsTill is the bot as the shop takes Stars through it; err is why Telegram makes no invoice.
type starsTill struct {
	made int
	err  error
}

func (s *starsTill) InvoiceLink(context.Context, string, string, string, int64) (string, error) {
	if s.err != nil {
		return "", s.err
	}
	s.made++
	return "https://t.me/$invoice" + strconv.Itoa(s.made), nil
}
func (*starsTill) RefundStars(context.Context, int64, string) error { return nil }
func (*starsTill) BotURL(context.Context) string                    { return "https://t.me/acme_bot" }
func (*starsTill) Channel(context.Context) (string, bool)           { return "", false }
func (*starsTill) Subscribed(context.Context, int64) (bool, error)  { return true, nil }

// payWorld is a panel whose addon sells to the interlocutor shopTgID, who has the subscription mine and
// 1000 ₽ on the balance; theirs is another account's.
type payWorld struct {
	*v3World
	mine, theirs int64
	tariff       int64
	offer        string // the month of tariff
	till         *starsTill
	tg           *newLinkBot
}

func newPayWorld(t *testing.T) *payWorld {
	t.Helper()
	v3, mine := newShopWorld(t)
	w := &payWorld{v3World: v3, mine: mine, theirs: v3.linkSubscription("boris", shopOther, 0), till: &starsTill{}, tg: &newLinkBot{}}
	w.billing.SetTelegram(w.till)
	w.outbox.Store(w.tg.outbox(t))
	w.exec(`INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES ($1, 1, 1)`, shopTgID)
	w.exec(`INSERT INTO balances (tg_id, amount, updated_at) VALUES ($1, 100000, 1)`, shopTgID)
	w.tariff = w.count(`SELECT tariff_id FROM users WHERE id = $1`, mine)
	w.exec(`UPDATE tariffs SET price_stars = 150, duration_days = 30 WHERE id = $1`, w.tariff)
	w.offer = billing.OfferID(billing.KindRenew, w.tariff, 30, 0)
	w.sells(func(*billing.Config) {})
	w.grant(map[string]v3store.StoredPermission{"billing:invoice": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}, nil)
	return w
}

func (w *payWorld) sells(change func(c *billing.Config)) {
	w.t.Helper()
	c := billing.Config{Enabled: true, Stars: true, AllowNew: true, Balance: billing.BalanceConfig{Enabled: true, Currency: "RUB", Details: "card", Min: 10000, Max: 200000}}
	change(&c)
	w.saveSetting(billing.KeyConfig, c)
}

// official makes the addon mikan's own.
func (w *payWorld) official() {
	w.exec(`UPDATE addon_installs SET ref = 'getmikan/subs', tier = 'official', source_kind = 'catalog' WHERE iid = $1`, v3IID)
}

func (w *payWorld) pay(method, path, body string, headers ...string) addonAnswer {
	return w.addon(method, accountPath+path, body, append([]string{v3auth.InteractionHeader, shopItx}, headers...)...)
}

func (w *payWorld) invoice(kind, offer string, user int64, method string, headers ...string) addonAnswer {
	body := `{"kind":"` + kind + `","offer":"` + offer + `","method":"` + method + `"`
	if user != 0 {
		body += `,"user":` + strconv.FormatInt(user, 10)
	}
	return w.pay(http.MethodPost, "/invoices", body+"}", headers...)
}

func (w *payWorld) balance() int64 {
	return w.count(`SELECT amount FROM balances WHERE tg_id = $1`, shopTgID)
}

// Every operation of money takes billing:invoice and a live interaction with the account of its path.
func TestAccountMoneyRefusals(t *testing.T) {
	w := newPayWorld(t)
	acts := []struct{ method, path, body string }{
		{http.MethodPost, "/invoices", `{"kind":"new","offer":"` + w.offer + `","method":"stars"}`},
		{http.MethodPost, "/trial", ""},
		{http.MethodPost, "/free-plan", ""},
		{http.MethodPost, "/topups", `{}`},
		{http.MethodPatch, "/topups/1", `{"amount":{"minor":1,"currency":"RUB","exp":2}}`},
		{http.MethodDelete, "/topups/1", ""},
		{http.MethodPost, "/topups/1/submit", `{"message_id":1}`},
	}
	for _, a := range acts {
		name := a.method + " " + a.path
		expect(t, name+" without an interaction", w.addon(a.method, accountPath+a.path, a.body), http.StatusForbidden, "interaction_required")
		expect(t, name+" of another account", w.addon(a.method, "/api/v1/accounts/acc_AAAAAAAAAAAAAAAAAAAA"+a.path, a.body, v3auth.InteractionHeader, shopItx),
			http.StatusNotFound, "object_denied")
	}
	w.grant(accountGrant(nil), nil)
	for _, a := range acts {
		expect(t, a.path+" without billing:invoice", w.pay(a.method, a.path, a.body), http.StatusForbidden, "scope_denied")
	}
}

// Invoices that wait for a payment adapter that hangs leave the rest of the addon its calls.
func TestHungInvoicesHoldNoOtherCall(t *testing.T) {
	w := newPayWorld(t)
	for range addonCallsAtOnce { // the gate goes with the test
		if w.gate.invoices.take(t.Context(), v3IID) == nil {
			t.Fatal("an invoice has no place")
		}
	}
	expect(t, "another call", w.addon(http.MethodGet, "/api/v1/addon/kv", ""), http.StatusOK, "")
	got := w.invoice("renew", w.offer, w.mine, "stars")
	if expect(t, "one more invoice", got, http.StatusTooManyRequests, "rate_limited"); got.value != addonInvoicesLimit {
		t.Errorf("the limit is %q", got.value)
	}
}

// An offer that is none, of another kind or for another's subscription is one 404, and what the shop
// refuses tells why. Neither leaves a payment.
func TestAccountInvoiceRefusals(t *testing.T) {
	w := newPayWorld(t)
	for name, c := range map[string]struct {
		kind, offer string
		user        int64
	}{
		"another's subscription":      {"renew", w.offer, w.theirs},
		"no such subscription":        {"renew", w.offer, 99999999},
		"no offer":                    {"new", "t_3_30:DROP", 0},
		"a renewal of nobody's":       {"renew", w.offer, 0},
		"a new one of a subscription": {"new", w.offer, w.mine},
		"a package of nobody's":       {"package", "p_1", 0},
		"another kind":                {"trial", w.offer, 0},
		"the free plan":               {"trial", "free", 0},
	} {
		expect(t, name, w.invoice(c.kind, c.offer, c.user, "stars"), http.StatusNotFound, "object_denied")
	}
	wantReason(t, "a term nobody sells", w.invoice("renew", billing.OfferID(billing.KindRenew, w.tariff, 31, 0), w.mine, "stars"), "not_for_sale")
	wantReason(t, "a way to pay nobody has", w.invoice("renew", w.offer, w.mine, "addon:kassa"), "provider_off")
	wantReason(t, "no trial", w.invoice("trial", "trial", 0, "stars"), "trial_off")
	wantReason(t, "no device on sale", w.invoice("device", "d", w.mine, "stars"), "not_for_sale")
	w.sells(func(c *billing.Config) { c.AllowNew = false })
	wantReason(t, "renewals alone", w.invoice("new", w.offer, 0, "stars"), "new_off")
	w.sells(func(c *billing.Config) { c.Balance.Enabled = false })
	wantReason(t, "the balance is off", w.invoice("renew", w.offer, w.mine, "balance"), "provider_off")
	if n := w.count(`SELECT count(*) FROM payments`); n != 0 {
		t.Errorf("%d payments", n)
	}
	w.sells(func(*billing.Config) {})
	w.exec(`INSERT INTO payments (payload, provider, kind, tariff_id, tariff_name, tg_id, amount, currency, status, created_at)
		SELECT 'p' || n, 'stars', 'new', $1, 'x', $2, 1, 'XTR', 'pending', $3 FROM generate_series(1, 20) AS n`, w.tariff, shopTgID, w.now().Unix())
	wantReason(t, "past the hourly limit", w.invoice("renew", w.offer, w.mine, "stars"), "too_many_invoices")
}

// An invoice comes with the address it is paid at, which this installation may put on a button and no
// other may; the same purchase again is the same invoice, by whatever key. The journal has the invoice
// without its address and its payload.
func TestAccountInvoice(t *testing.T) {
	w := newPayWorld(t)
	first := w.invoice("renew", w.offer, w.mine, "stars", idempotencyHeader, "k1")
	if first.status != http.StatusCreated {
		t.Fatalf("%d %s", first.status, first.body)
	}
	got := decoded[account.AccountInvoice](t, first)
	if got.Payment == 0 || got.Status != "pending" || got.Amount != (account.Money{Minor: 150, Currency: "XTR"}) || got.PayURL != "https://t.me/$invoice1" ||
		got.Title == "" || got.ExpiresAt == nil || !got.ExpiresAt.After(w.now()) {
		t.Errorf("the invoice: %s", first.body)
	}
	if again := w.invoice("renew", w.offer, w.mine, "stars", idempotencyHeader, "k1"); again.body != first.body {
		t.Errorf("its key again: %s", again.body)
	}
	if again := decoded[account.AccountInvoice](t, w.invoice("renew", w.offer, w.mine, "stars", idempotencyHeader, "k2")); again.Payment != got.Payment || w.till.made != 1 {
		t.Errorf("another key made payment %d beside %d", again.Payment, got.Payment)
	}

	policies := links.New(links.Deps{Q: w.st.Q, Settings: settings.New(w.st.Q), Bot: func(context.Context) bottext.Config { return bottext.Default("en") }, Now: w.now})
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, created_at, updated_at)
		SELECT 'other', 'acme/other', publisher_fp, tier, protocol, version, digest, state, source_kind, manifest_sha256, 1, 1 FROM addon_installs WHERE iid = $1`, v3IID)
	w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at)
		SELECT 'other', slot, rev, state, digest, manifest_sha256, consent_sha256, permissions, segments, contacts_window_days, approved_at FROM addon_grants_v3 WHERE iid = $1 AND slot = 'current'`, v3IID)
	for iid, passes := range map[string]bool{v3IID: true, "other": false} {
		grant := addonauth.Grant{"bot:send": {}, "billing:invoice": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}
		policy, err := policies.For(t.Context(), v3auth.Principal{IID: iid, Tier: addonauth.TierCommunity, Grant: grant}, links.Chat{Kind: rules.Contacts, ID: shopTgID})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := policy.Check(t.Context(), got.PayURL, links.UseLink); (err == nil) != passes {
			t.Errorf("on a button of %s: %v", iid, err)
		}
	}
	if n := w.count(`SELECT count(*) FROM audit_log a, payments p WHERE a.addon_iid IS NOT NULL AND (strpos(a.details, p.pay_url) > 0 OR strpos(a.details, p.payload) > 0)`); n != 0 {
		t.Error("the journal keeps the address or the payload of the invoice")
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'payment.invoice' AND addon_iid = $1`, v3IID); n != 2 {
		t.Errorf("%d lines of the journal, want one a key", n)
	}
}

// A provider that fails makes no invoice, and the key is free for another try.
func TestAccountInvoiceOfASilentProvider(t *testing.T) {
	w := newPayWorld(t)
	w.till.err = errors.New("telegram is silent")
	expect(t, "silent", w.invoice("renew", w.offer, w.mine, "stars", idempotencyHeader, "k"), http.StatusServiceUnavailable, "payment_unavailable")
	if n := w.count(`SELECT count(*) FROM payments WHERE status <> 'failed'`); n != 0 {
		t.Errorf("%d payments besides the failed one", n)
	}
	w.till.err = nil
	expect(t, "the key again", w.invoice("renew", w.offer, w.mine, "stars", idempotencyHeader, "k"), http.StatusCreated, "")
}

// The balance pays at once for mikan's own addon, whose tier is its installation's and not what the
// call says; for any other the panel asks the subscriber and takes nothing.
func TestAccountInvoiceFromTheBalance(t *testing.T) {
	w := newPayWorld(t)
	asked := w.invoice("renew", w.offer, w.mine, "balance", "X-Mikan-Tier", "official")
	got := decoded[account.AccountInvoice](t, asked)
	if left := got.ExpiresAt; asked.status != http.StatusAccepted || got.Status != "confirmation_pending" || got.Payment != 0 || got.PayURL != "" ||
		got.Amount != (account.Money{Minor: 19900, Currency: "RUB", Exp: 2}) || left == nil || left.Sub(w.now()) > time.Hour {
		t.Fatalf("a community addon: %d %s", asked.status, asked.body)
	}
	w.eventually("the subscriber is asked", func() bool { return len(w.tg.messages()) == 1 })
	if sent := w.tg.messages()[0]; sent["chat_id"] != float64(shopTgID) || !strings.Contains(fmt.Sprint(sent["text"]), "199 ₽") {
		t.Errorf("asked %v", sent)
	}
	if n := w.count(`SELECT count(*) FROM payments`); n != 0 || w.balance() != 100000 {
		t.Errorf("without an answer: %d payments, the balance is %d", n, w.balance())
	}
	w.official()
	for _, key := range []string{"k1", "k1", "k2"} {
		paid := w.invoice("renew", w.offer, w.mine, "balance", idempotencyHeader, key)
		if got := decoded[account.AccountInvoice](t, paid); paid.status != http.StatusCreated || got.Status != "paid" || got.Payment == 0 || got.PayURL != "" || got.ExpiresAt != nil {
			t.Errorf("mikan's own addon, %s: %d %s", key, paid.status, paid.body)
		}
	}
	if w.balance() != 80100 {
		t.Errorf("after one purchase the balance is %d", w.balance())
	}
	w.exec(`UPDATE balances SET amount = 100`)
	w.exec(`UPDATE payments SET created_at = 1`)
	wantReason(t, "too little", w.invoice("renew", w.offer, w.mine, "balance"), "balance_low")
}

// The trial and the free plan are given once, a trial with a price is told as one though nobody takes
// the price.
func TestAccountTrialAndFreePlan(t *testing.T) {
	w := newPayWorld(t)
	wantReason(t, "no trial", w.pay(http.MethodPost, "/trial", ""), "trial_off")
	wantReason(t, "no free plan", w.pay(http.MethodPost, "/free-plan", ""), "free_off")
	w.sells(func(c *billing.Config) { c.TrialTariffID, c.FreeTariffID = w.tariff, w.tariff })
	w.exec(`DELETE FROM tg_links WHERE tg_id = $1`, shopTgID)
	first := w.pay(http.MethodPost, "/trial", "", idempotencyHeader, "k")
	got := decoded[account.AccountGiven](t, first)
	if first.status != http.StatusOK || got.User == 0 || !strings.Contains(got.Summary, "30") {
		t.Fatalf("the trial: %d %s", first.status, first.body)
	}
	if n := w.count(`SELECT count(*) FROM tg_links WHERE tg_id = $1 AND user_id = $2`, shopTgID, got.User); n != 1 {
		t.Error("the trial is not the account's")
	}
	if again := w.pay(http.MethodPost, "/trial", "", idempotencyHeader, "k"); again.body != first.body {
		t.Errorf("its key again: %s", again.body)
	}
	wantReason(t, "a second trial", w.pay(http.MethodPost, "/trial", ""), "trial_used")
	wantReason(t, "the free plan beside the trial", w.pay(http.MethodPost, "/free-plan", ""), "free_active")
	w.exec(`UPDATE users SET expires_at = 1 WHERE id = $1`, got.User)
	expect(t, "the free plan after it", w.pay(http.MethodPost, "/free-plan", ""), http.StatusOK, "")
	w.sells(func(c *billing.Config) { c.Enabled, c.TrialTariffID, c.TrialStars = false, w.tariff, 5 })
	wantReason(t, "a trial with a price nobody takes", w.pay(http.MethodPost, "/trial", ""), "trial_paid")
}
