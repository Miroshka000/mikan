package api

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"mikan/internal/panel/addons/account"
)

func rubles(kopecks string) string {
	return `{"amount":{"minor":` + kopecks + `,"currency":"RUB","exp":2}}`
}

func topupPath(id int64) string { return "/topups/" + strconv.FormatInt(id, 10) }

// draft opens a top-up of the interlocutor for body.
func (w *payWorld) draft(body string) account.AccountTopup {
	w.t.Helper()
	got := w.pay(http.MethodPost, "/topups", body)
	if got.status != http.StatusCreated {
		w.t.Fatalf("a draft for %s: %d %s", body, got.status, got.body)
	}
	return decoded[account.AccountTopup](w.t, got)
}

// picture is an incoming message of chat with a picture, come age ago.
func (w *payWorld) picture(chat, id int64, unique string, age time.Duration) {
	w.exec(`INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, file_id, file_unique_id, at) VALUES ($1, $2, $3, 'incoming', $4, $5, $6)`,
		v3IID, chat, id, "file-"+unique, unique, w.now().Add(-age).Unix())
}

func (w *payWorld) submit(topup, message int64) addonAnswer {
	return w.pay(http.MethodPost, topupPath(topup)+"/submit", `{"message_id":`+strconv.FormatInt(message, 10)+`}`)
}

// A draft is the account's own and one at a time, its amount is in the balance's money and bounds.
func TestAccountTopupDraft(t *testing.T) {
	w := newPayWorld(t)
	first := w.draft(`{}`)
	if first.Status != "draft" || first.Amount != nil || first.Details != "card" {
		t.Errorf("a draft without an amount: %+v", first)
	}
	named := decoded[account.AccountTopup](t, w.pay(http.MethodPatch, topupPath(first.Topup), rubles("50000")))
	if named.Topup != first.Topup || named.Amount == nil || *named.Amount != (account.Money{Minor: 50000, Currency: "RUB", Exp: 2}) {
		t.Errorf("its amount: %+v", named)
	}
	wantReason(t, "above the maximum", w.pay(http.MethodPatch, topupPath(first.Topup), rubles("200001")), "topup_amount")
	wantReason(t, "below the minimum", w.pay(http.MethodPost, "/topups", rubles("9999")), "topup_amount")
	wantReason(t, "another currency", w.pay(http.MethodPost, "/topups", `{"amount":{"minor":50000,"currency":"USD","exp":2}}`), "topup_currency")
	expect(t, "another exponent", w.pay(http.MethodPost, "/topups", `{"amount":{"minor":50000,"currency":"RUB","exp":0}}`), http.StatusUnprocessableEntity, "validation")

	second := w.draft(rubles("50000"))
	theirs := w.insertID(`INSERT INTO topups (tg_id, amount, currency, status, created_at) VALUES ($1, 50000, 'RUB', 'draft', 1) RETURNING id`, shopOther)
	w.picture(shopTgID, 1207, "shot", 0)
	for name, id := range map[string]int64{"the draft before": first.Topup, "another's draft": theirs, "none": 99999999} {
		expect(t, name+": the amount", w.pay(http.MethodPatch, topupPath(id), rubles("50000")), http.StatusNotFound, "object_denied")
		expect(t, name+": sent", w.submit(id, 1207), http.StatusNotFound, "object_denied")
		expect(t, name+": cancelled", w.pay(http.MethodDelete, topupPath(id), ""), http.StatusNotFound, "object_denied")
	}
	expect(t, "cancelled", w.pay(http.MethodDelete, topupPath(second.Topup), ""), http.StatusNoContent, "")
	if n := w.count(`SELECT count(*) FROM topups WHERE id = $1 AND status = 'draft'`, theirs); n != 1 || w.count(`SELECT count(*) FROM topups`) != 1 {
		t.Error("another's draft is changed, or a draft of the account is left")
	}
}

// The admin gets the picture of the subscriber's own message: neither another chat's, nor one the addon
// sent, nor an old one, nor a file the addon names. A picture is good for one top-up, whoever forwards it.
func TestAccountTopupPicture(t *testing.T) {
	w := newPayWorld(t)
	draft := w.draft(rubles("50000"))
	w.picture(shopOther, 1, "theirs", 0)
	w.exec(`INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at) VALUES ($1, $2, 2, 'own', $3), ($1, $2, 3, 'incoming', $3)`, v3IID, shopTgID, w.now().Unix())
	w.picture(shopTgID, 4, "old", 48*time.Hour+time.Minute)
	for name, message := range map[string]int64{"of another chat": 1, "the addon's own": 2, "without a picture": 3, "past 48 hours": 4, "nobody knows": 5} {
		expect(t, "a message "+name, w.submit(draft.Topup, message), http.StatusNotFound, "object_denied")
	}
	w.picture(shopTgID, 6, "shot", time.Hour)
	expect(t, "a file by its id", w.pay(http.MethodPost, topupPath(draft.Topup)+"/submit", `{"message_id":6,"file_id":"file-theirs"}`), http.StatusUnprocessableEntity, "validation")

	sent := w.submit(draft.Topup, 6)
	if got := decoded[account.AccountTopup](t, sent); sent.status != http.StatusOK || got.Status != "pending" || got.Topup != draft.Topup {
		t.Fatalf("sent: %d %s", sent.status, sent.body)
	}
	if n := w.count(`SELECT count(*) FROM topups WHERE id = $1 AND photo = 'file-shot' AND photo_unique_id = 'shot' AND status = 'pending'`, draft.Topup); n != 1 {
		t.Error("the admin gets another picture")
	}
	wantReason(t, "sent already", w.submit(draft.Topup, 6), "topup_gone")
	again := w.draft(rubles("50000"))
	w.picture(shopTgID, 7, "shot", 0) // forwarded: another message, the same picture
	wantReason(t, "the same picture", w.submit(again.Topup, 7), "photo_used")
	if _, _, err := w.billing.DecideTopup(t.Context(), draft.Topup, false, 0, "no money came"); err != nil {
		t.Fatal(err)
	}
	expect(t, "its own after a refusal", w.submit(again.Topup, 7), http.StatusOK, "")
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'balance.topup_sent' AND addon_iid = $1 AND strpos(details, 'shot') = 0`, v3IID); n != 2 {
		t.Errorf("%d lines of the journal about the two top-ups", n)
	}
}
