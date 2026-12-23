package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
)

const (
	creditTgID    = 700800
	creditOther   = 700801
	creditScope   = "balance:credit"
	creditDayMax  = 1000
	creditWindow  = 30 * 24 * time.Hour
	creditedCount = `SELECT count(*) FROM balance_ops WHERE tg_id = $1`
)

// newCreditWorld is a panel with a ruble balance and an addon that may credit it by selector, up to
// creditDayMax a day. creditTgID and creditOther have subscriptions, and the first is a contact.
func newCreditWorld(t *testing.T, selector addonauth.Selector) (w *v3World, account, stranger string) {
	t.Helper()
	w = newV3World(t)
	w.grantCredit(selector)
	w.balance(true)
	for tgID, name := range map[int64]string{creditTgID: "anna", creditOther: "boris"} {
		w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) VALUES ($1, $2, 1)`, w.addUser(name), tgID)
	}
	w.exec(`INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, $2, $3, $3)`, v3IID, creditTgID, w.now().Unix())
	handles, err := v3store.NewHandles(w.st.Q).Of(t.Context(), v3IID, []int64{creditTgID, creditOther})
	if err != nil {
		t.Fatal(err)
	}
	return w, handles[creditTgID], handles[creditOther]
}

func (w *v3World) grantCredit(selector addonauth.Selector) {
	w.grant(map[string]v3store.StoredPermission{
		creditScope:            {Objects: []addonauth.Selector{selector}, Limits: map[string]int64{"credit_minor_per_day": creditDayMax}},
		"events.payments:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}},
	}, nil)
}

func (w *v3World) balance(on bool) {
	w.t.Helper()
	cfg := billing.Config{Enabled: true, Balance: billing.BalanceConfig{Enabled: on, Currency: "RUB", Details: "card"}}
	if err := settings.Set(w.t.Context(), settings.New(w.st.Q), billing.KeyConfig, cfg); err != nil {
		w.t.Fatal(err)
	}
}

func (w *v3World) credit(account, body string, headers ...string) addonAnswer {
	return w.addon(http.MethodPost, "/api/v1/balances/"+account+"/credits", body, headers...)
}

func creditOf(minor int64) string {
	return fmt.Sprintf(`{"amount": {"minor": %d, "currency": "RUB", "exp": 2}, "reason": "Bonus for a review"}`, minor)
}

// A credit answers nothing of the balance. The subscriber reads the addon's name in the history, the
// admin's journal has the reason.
func TestAddonCreditsBalance(t *testing.T) {
	w, account, _ := newCreditWorld(t, addonauth.SelectorContacts)
	got := w.credit(account, creditOf(300))
	expect(t, "a credit", got, http.StatusNoContent, "")
	if got.body != "" {
		t.Errorf("the answer tells %q", got.body)
	}
	if n := w.count(`SELECT count(*) FROM balance_ops WHERE tg_id = $1 AND amount = 300 AND kind = 'topup' AND note = $2`, creditTgID, v3Ref); n != 1 {
		t.Errorf("%d lines of the history with the addon's name, want 1", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'balance.credit' AND addon_iid = $1 AND target_id = $2 AND details::JSONB->>'note' = 'Bonus for a review'`,
		v3IID, strconv.Itoa(creditTgID)); n != 1 {
		t.Errorf("%d lines of the journal, want 1", n)
	}
	// The name of a manifest the panel reads is that of the bot's language.
	w.localManifest(map[string]any{
		"manifest": 3, "ref": "local/tool", "version": "1.4.0", "name": map[string]string{"ru": "Кэшбэк", "en": "Cashback"}, "description": map[string]string{"en": "Cashback"},
		"engines": map[string]string{"addon-api": ">=3.0 <4"}, "runtime": map[string]string{"type": "external"},
	})
	expect(t, "a credit of a named addon", w.credit(account, creditOf(1)), http.StatusNoContent, "")
	if n := w.count(`SELECT count(*) FROM balance_ops WHERE note IN ('Кэшбэк', 'Cashback')`); n != 1 {
		t.Errorf("%d lines of the history by the manifest's name, want 1", n)
	}
}

// Nothing but a handle this installation was given names an account, and only one its selector opens:
// every other answer is the same 404.
func TestAddonCreditNamesTheAccountByItsHandle(t *testing.T) {
	w, account, stranger := newCreditWorld(t, addonauth.SelectorContacts)
	w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
		SELECT 'inst2', 'acme/inst2', publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, 1, 1 FROM addon_installs WHERE iid = $1`, v3IID)
	theirs, err := v3store.NewHandles(w.st.Q).Of(t.Context(), "inst2", []int64{creditTgID})
	if err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{
		"an account that is no contact": stranger, "a made-up handle": "acc_AAAAAAAAAAAAAAAAAAAA", "another installation's handle": theirs[creditTgID],
		"tg:<id>": fmt.Sprintf("tg:%d", creditTgID), "a number": strconv.Itoa(creditTgID),
	} {
		expect(t, name, w.credit(id, creditOf(1)), http.StatusNotFound, "object_denied")
	}
	w.exec(`UPDATE addon_contacts SET first_at = $1, last_at = $1`, w.now().Add(-creditWindow-time.Hour).Unix())
	expect(t, "a contact out of the window", w.credit(account, creditOf(1)), http.StatusNotFound, "object_denied")
	if n := w.count(`SELECT count(*) FROM balance_ops`); n != 0 {
		t.Errorf("%d credits", n)
	}
}

// What is no sum in the currency of the balance is 422, and a balance that is off 409.
func TestAddonCreditRefusals(t *testing.T) {
	w, account, _ := newCreditWorld(t, addonauth.SelectorContacts)
	good := creditOf(100)
	for name, body := range map[string]string{
		"zero": creditOf(0), "a minus": creditOf(-100),
		"another currency": strings.Replace(good, "RUB", "USD", 1),
		"another exp":      strings.Replace(good, `"exp": 2`, `"exp": 0`, 1),
		"no exp":           strings.Replace(good, `, "exp": 2`, "", 1),
		"no reason":        strings.Replace(good, "Bonus for a review", " \\u200b ", 1),
	} {
		if got := w.credit(account, body); got.status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", name, got.status, got.body)
		}
	}
	w.balance(false)
	got := w.credit(account, good)
	expect(t, "the balance is off", got, http.StatusConflict, "account_refused")
	if !strings.Contains(got.body, "balance_off") {
		t.Errorf("the refusal does not name its reason: %s", got.body)
	}
	if n := w.count(creditedCount, creditTgID); n != 0 {
		t.Errorf("%d credits", n)
	}
}

// Credits at once do not pass the sum of the day, and one past it whole is refused for good.
func TestAddonCreditBudget(t *testing.T) {
	w, account, _ := newCreditWorld(t, addonauth.SelectorContacts)
	expect(t, "more than a day gives", w.credit(account, creditOf(creditDayMax+1)), http.StatusForbidden, "budget_exhausted")
	var wg sync.WaitGroup
	answers := make([]addonAnswer, 4)
	for i := range answers {
		wg.Go(func() { answers[i] = w.credit(account, creditOf(400)) })
	}
	wg.Wait()
	done := 0
	for _, got := range answers {
		if got.status == http.StatusNoContent {
			done++
			continue
		}
		expect(t, "past the sum of the day", got, http.StatusTooManyRequests, "budget_exhausted")
	}
	if sum := w.count(`SELECT amount FROM balances WHERE tg_id = $1`, creditTgID); done != 2 || sum != 800 {
		t.Errorf("%d credits went through and gave %d, want 2 and 800", done, sum)
	}
}

// An event opens the account it is of to one credit for as long as it opens it, and to none once the
// admin took the addon's events away and gave them back.
func TestAddonCreditByAnEvent(t *testing.T) {
	w, account, stranger := newCreditWorld(t, addonauth.SelectorEvent)
	startCursor := func() {
		t.Helper()
		if err := v3store.StartEventCursor(t.Context(), w.st.Q, v3IID, w.now()); err != nil {
			t.Fatal(err)
		}
	}
	startCursor()
	event := w.insertID(`INSERT INTO addon_events (type, tg_id, data, created_at) VALUES ('payment.paid', $1, '{}', $2) RETURNING id`, creditTgID, w.now().Unix())
	w.exec(`INSERT INTO addon_event_deliveries (iid, event_id, scope, at) VALUES ($1, $2, 'events.payments:read', $3)`, v3IID, event, w.now().Unix())
	w.exec(`UPDATE addon_event_cursors SET delivered_id = $2 WHERE iid = $1`, v3IID, event)
	key := []string{idempotencyHeader, fmt.Sprintf("%s%d:0", v3auth.EventKeyPrefix, event)}
	expect(t, "without the event", w.credit(account, creditOf(100)), http.StatusNotFound, "object_denied")
	expect(t, "of another account", w.credit(stranger, creditOf(100), key...), http.StatusNotFound, "object_denied")
	for _, try := range []string{"by the event", "again"} {
		expect(t, try, w.credit(account, creditOf(100), key...), http.StatusNoContent, "")
	}
	w.clock.Add(int64((v3auth.IdempotencyTTL + time.Hour) / time.Second))
	w.token = w.session(v3Peer, v3Bootstrap(1)) // the first one is long over
	expect(t, "after a day", w.credit(account, creditOf(100), key...), http.StatusNoContent, "")
	if n := w.count(creditedCount, creditTgID); n != 1 {
		t.Errorf("%d credits by one event, want 1", n)
	}
	startCursor()
	w.exec(`DELETE FROM addon_idempotency`) // the key is free again, as after its term
	expect(t, "after the cursor began anew", w.credit(account, creditOf(100), key...), http.StatusNotFound, "object_denied")
}
