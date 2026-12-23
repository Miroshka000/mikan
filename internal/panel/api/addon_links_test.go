package api

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
	"mikan/internal/tgapi"
)

// linksOutbox is the bot of the service for the questions of w: its outbox alone.
type linksOutbox struct{ w *v3World }

func (o linksOutbox) Outbox() *tgapi.Outbox     { return o.w.outbox.Load() }
func (linksOutbox) Client() *tgapi.Client       { return nil }
func (linksOutbox) Lang(context.Context) string { return "ru" }
func (linksOutbox) Go(f func())                 { f() }

// newLinksWorld is a panel whose addon talks to the account shopTgID and may ask for so many transfers
// a day. mine is that account's subscription, theirs that of shopOther.
func newLinksWorld(t *testing.T, perDay int64) (w *v3World, tg *newLinkBot, mine, theirs int64) {
	t.Helper()
	w = newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"accounts:link": {Objects: []addonauth.Selector{addonauth.SelectorSubject}, Limits: map[string]int64{"transfers_per_day": perDay}}}, nil)
	w.exec(`INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at) VALUES ($1, $2, $3, $4, 'bot', 1, $5)`,
		secure.SHA256Hex(shopItx), v3IID, shopAccount, shopTgID, w.now().Add(time.Hour).Unix())
	tg = &newLinkBot{}
	w.outbox.Store(tg.outbox(t))
	mine, theirs = w.linkSubscription("anna", shopTgID, 0), w.linkSubscription("boris", shopOther, 0)
	return w, tg, mine, theirs
}

func (w *v3World) asksFor(user int64, op, body string, headers ...string) addonAnswer {
	return w.addon(http.MethodPost, userPath(user)+op, body, append([]string{v3auth.InteractionHeader, shopItx}, headers...)...)
}

func (w *v3World) spentTransfers() int64 {
	return w.count(`SELECT COALESCE(sum(used), 0) FROM addon_budget_use WHERE budget = 'transfers_per_day'`)
}

const toMe = `{"to":"` + shopAccount + `"}`

// The addon hears that the owner is asked, once for a key, and the subscriptions stay where they are.
func TestAddonAsksForATransferAndAnUnlink(t *testing.T) {
	w, tg, mine, theirs := newLinksWorld(t, 100)
	for op, c := range map[string]struct {
		user int64
		body string
		chat int64
		line string
	}{"/transfer": {theirs, toMe, shopOther, "user.transfer_asked"}, "/unlink": {mine, "", shopTgID, "user.unlink_asked"}} {
		before := len(tg.messages())
		var first string
		for _, name := range []string{"the first", "its key again"} {
			got := w.asksFor(c.user, op, c.body, idempotencyHeader, "k"+op)
			if got.status != http.StatusAccepted {
				t.Fatalf("%s, %s: %d %s", op, name, got.status, got.body)
			}
			if first == "" {
				first = got.body
			}
			if got.body != first {
				t.Errorf("%s: the same key answers %s, first %s", op, got.body, first)
			}
		}
		answer := decoded[AddonConfirmation](t, addonAnswer{body: first})
		if left := answer.ExpiresAt.Sub(w.now()); answer.Status != "confirmation_pending" || answer.User != c.user || left <= 59*time.Minute || left > time.Hour {
			t.Errorf("%s: %s", op, first)
		}
		w.eventually(op+" is asked", func() bool { return len(tg.messages()) > before })
		if sent := tg.messages()[before:]; len(sent) != 1 || sent[0]["chat_id"] != float64(c.chat) {
			t.Errorf("%s: asked %v", op, sent)
		}
		if n := w.count(`SELECT count(*) FROM audit_log WHERE action = $1 AND target_id = $2 AND addon_iid = $3`, c.line, strconv.FormatInt(c.user, 10), v3IID); n != 1 {
			t.Errorf("%s: %d lines in the journal", op, n)
		}
	}
	if n := w.count(`SELECT count(*) FROM tg_links WHERE (user_id, tg_id) IN (($1, $2::BIGINT), ($3, $4::BIGINT))`, mine, shopTgID, theirs, shopOther); n != 2 {
		t.Error("a subscription moved without an answer")
	}
	if n := w.spentTransfers(); n != 2 {
		t.Errorf("%d of the budget is spent, want 2", n)
	}
}

// eventually waits for ok: the outbox sends beside the answer.
func (w *v3World) eventually(what string, ok func() bool) {
	w.t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatalf("not in time: %s", what)
		}
	}
}

// Whatever is wrong with the subscription or the account the addon hears one 404, and it costs a unit
// of the budget, so ids are not tried for nothing.
func TestAddonTransferTellsNothingOfTheSubscription(t *testing.T) {
	w, tg, mine, theirs := newLinksWorld(t, 100)
	nobodys := w.addUser("nobody's")
	blocked := w.linkSubscription("blocked", 601, 1)
	silent := w.addUser("never wrote")
	if err := w.st.Q.LinkTg(t.Context(), db.LinkTgParams{UserID: silent, TgID: 602, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	var first string
	spent := int64(0)
	for name, c := range map[string]struct {
		user     int64
		op, body string
	}{
		"no subscription":                   {999999, "/transfer", toMe},
		"no owner":                          {nobodys, "/transfer", toMe},
		"an owner who blocked the bot":      {blocked, "/transfer", toMe},
		"an owner who never wrote":          {silent, "/transfer", toMe},
		"the account's own":                 {mine, "/transfer", toMe},
		"to another account":                {theirs, "/transfer", `{"to":"acc_AAAAAAAAAAAAAAAAAAAA"}`},
		"an unlink of another's":            {theirs, "/unlink", ""},
		"an unlink of one that is not":      {999999, "/unlink", ""},
		"an unlink of one that is nobody's": {nobodys, "/unlink", ""},
	} {
		got := w.asksFor(c.user, c.op, c.body)
		expect(t, name, got, http.StatusNotFound, "object_denied")
		if first == "" {
			first = got.body
		}
		if got.body != first {
			t.Errorf("%s: %s, another says %s", name, got.body, first)
		}
		spent++
		if n := w.spentTransfers(); n != spent {
			t.Errorf("%s: %d of the budget is spent, want %d", name, n, spent)
		}
	}
	if sent := tg.messages(); len(sent) != 0 {
		t.Errorf("asked %v", sent)
	}
}

// What else keeps the panel from asking has a reason of its own; without a budget, an interaction or
// the bot nobody is asked.
func TestAddonTransferRefusals(t *testing.T) {
	w, _, _, theirs := newLinksWorld(t, 3)
	reason := func(name, want string) {
		t.Helper()
		got := w.asksFor(theirs, "/transfer", toMe)
		expect(t, name, got, http.StatusConflict, "account_refused")
		if got.value != want {
			t.Errorf("%s: the reason is %q, want %s", name, got.value, want)
		}
	}
	w.exec(`INSERT INTO addon_refusals (user_id, tg_id, until) VALUES ($1, $2, $3)`, theirs, shopTgID, w.now().Add(time.Hour).Unix())
	reason("refused not long ago", "declined")
	w.exec(`INSERT INTO addon_questions (nonce_sha256, kind, user_id, chat_id, to_tg_id, message_id, created_at, expires_at)
		VALUES (repeat('a', 64), 'transfer', $1, $2, 600, 1, 1, $3)`, theirs, shopOther, w.now().Add(time.Hour).Unix())
	reason("asked about another account", "busy")
	if n := w.spentTransfers(); n != 2 {
		t.Errorf("%d of the budget is spent, want 2", n)
	}
	expect(t, "without an interaction", w.addon(http.MethodPost, userPath(theirs)+"/transfer", toMe), http.StatusForbidden, "interaction_required")
	out := w.outbox.Swap(nil)
	expect(t, "the bot is off", w.asksFor(theirs, "/transfer", toMe), http.StatusConflict, "bot_off")
	w.outbox.Store(out)
	w.exec(`INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) SELECT 5000 + n, 'u', 'token' || n, 0, 0, 0 FROM generate_series(1, 5) n`)
	w.exec(`INSERT INTO tg_links (user_id, tg_id, created_at) SELECT 5000 + n, $1, 1 FROM generate_series(1, 5) n`, shopTgID)
	reason("as many as it may have", "link_limit")
	if n := w.spentTransfers(); n != 2 {
		t.Errorf("%d of the budget is spent by refusals of the asker's own", n)
	}

	w, tg, _, theirs := newLinksWorld(t, 0)
	expect(t, "with a budget of none", w.asksFor(theirs, "/transfer", toMe), http.StatusForbidden, "budget_exhausted")
	if sent := tg.messages(); len(sent) != 0 {
		t.Errorf("asked %v", sent)
	}
}
