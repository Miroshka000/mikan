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
	"mikan/internal/panel/domain"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// actsWorld is a panel whose addon acts for the interlocutor shopTgID, who has the subscription mine;
// theirs is another account's.
type actsWorld struct {
	*v3World
	mine, theirs int64
	tg           *newLinkBot
}

func newActsWorld(t *testing.T) *actsWorld {
	t.Helper()
	v3, mine := newShopWorld(t)
	w := &actsWorld{v3World: v3, mine: mine, theirs: v3.linkSubscription("boris", shopOther, 0), tg: &newLinkBot{}}
	w.exec(`INSERT INTO tg_chats (tg_id, created_at, updated_at) VALUES ($1, 1, 1)`, shopTgID)
	w.grant(map[string]v3store.StoredPermission{"accounts:act": {Objects: []addonauth.Selector{addonauth.SelectorSubject}}}, nil)
	w.outbox.Store(w.tg.outbox(t))
	return w
}

// act calls the operation at path of the account in its interaction.
func (w *actsWorld) act(method, path, body string, headers ...string) addonAnswer {
	return w.addon(method, accountPath+path, body, append([]string{v3auth.InteractionHeader, shopItx}, headers...)...)
}

func (w *actsWorld) reissue(user int64, headers ...string) addonAnswer {
	return w.act(http.MethodPost, "/users/"+strconv.FormatInt(user, 10)+"/reissue", "", headers...)
}

func (w *actsWorld) unbind(user, device int64, headers ...string) addonAnswer {
	return w.act(http.MethodPost, "/users/"+strconv.FormatInt(user, 10)+"/devices/"+strconv.FormatInt(device, 10)+"/unbind", "", headers...)
}

func (w *actsWorld) subscription(id int64) db.User {
	w.t.Helper()
	u, err := w.st.Q.GetUser(w.t.Context(), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return u
}

// device binds a device to subscription user.
func (w *actsWorld) device(user int64, hwid string) int64 {
	return w.insertID(`INSERT INTO bound_devices (user_id, hwid, slot_id, created_at, last_seen)
		SELECT $1, $2, id, 1, 1 FROM slots WHERE state = 'free' AND id NOT IN (SELECT slot_id FROM bound_devices) ORDER BY id DESC LIMIT 1 RETURNING id`, user, hwid)
}

// waitForMessage waits until n messages went out.
func (w *actsWorld) waitForMessage(n int) []map[string]any {
	w.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if sent := w.tg.messages(); len(sent) >= n {
			return sent
		}
	}
	w.t.Fatalf("%d messages did not go: %v", n, w.tg.messages())
	return nil
}

func wantReason(t *testing.T, name string, got addonAnswer, reason string) {
	t.Helper()
	expect(t, name, got, http.StatusConflict, "account_refused")
	if got.value != reason {
		t.Errorf("%s: the reason %q, want %q", name, got.value, reason)
	}
}

// Every act takes accounts:act and a live interaction with the account of its path.
func TestAccountActsRefusals(t *testing.T) {
	w := newActsWorld(t)
	user := "/users/" + strconv.FormatInt(w.mine, 10)
	acts := []struct{ method, path, body string }{
		{http.MethodPut, "/menu", `{"message_id":1}`},
		{http.MethodPut, "/current", askLink(w.mine)},
		{http.MethodPost, "/campaign", `{"campaign":"c_spring"}`},
		{http.MethodPost, user + "/reissue", ""},
		{http.MethodPost, user + "/devices/1/unbind", ""},
	}
	for _, a := range acts {
		expect(t, a.path+" without an interaction", w.addon(a.method, accountPath+a.path, a.body), http.StatusForbidden, "interaction_required")
		expect(t, a.path+" of another account", w.addon(a.method, "/api/v1/accounts/acc_AAAAAAAAAAAAAAAAAAAA"+a.path, a.body, v3auth.InteractionHeader, shopItx),
			http.StatusNotFound, "object_denied")
	}
	w.grant(accountGrant(nil), nil)
	for _, a := range acts {
		expect(t, a.path+" without accounts:act", w.act(a.method, a.path, a.body), http.StatusForbidden, "scope_denied")
	}
}

// The menu and the current subscription are the state of a screen: no line of the journal, no
// mutation. The menu is a message the installation sent into this very chat, and the current
// subscription is the account's.
func TestAccountScreenState(t *testing.T) {
	w := newActsWorld(t)
	w.exec(`INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at) VALUES ($1, $2, 991, 'own', $4), ($1, $2, 992, 'incoming', $4), ($1, $3, 993, 'own', $4)`,
		v3IID, shopTgID, shopOther, w.now().Unix())
	lines := w.count(`SELECT count(*) FROM audit_log`)
	menu := func(id string) addonAnswer { return w.act(http.MethodPut, "/menu", `{"message_id":`+id+`}`) }
	expect(t, "its own message", menu("991"), http.StatusNoContent, "")
	for name, id := range map[string]string{"the subscriber's": "992", "one of another chat": "993", "one nobody knows": "994"} {
		expect(t, name, menu(id), http.StatusNotFound, "object_denied")
	}
	expect(t, "the current", w.act(http.MethodPut, "/current", askLink(w.mine)), http.StatusNoContent, "")
	expect(t, "another's as the current", w.act(http.MethodPut, "/current", askLink(w.theirs)), http.StatusNotFound, "object_denied")
	expect(t, "none as the current", w.act(http.MethodPut, "/current", askLink(99999999)), http.StatusNotFound, "object_denied")
	chat, err := w.st.Q.GetTgChat(t.Context(), shopTgID)
	if err != nil || chat.MenuMsgID != 991 || chat.Current != w.mine {
		t.Errorf("the chat keeps %+v %v", chat, err)
	}
	if now := w.count(`SELECT count(*) FROM audit_log`); now != lines {
		t.Errorf("%d lines of the journal", now-lines)
	}
	ops := operationsOf(registeredAPI(t))
	for _, id := range []string{"set-account-menu", "set-account-current"} {
		if addonMutates(ops[id]) {
			t.Errorf("%s spends mutations", id)
		}
	}
}

// Only the first campaign counts, and only for an account without subscriptions.
func TestAccountCampaign(t *testing.T) {
	w := newActsWorld(t)
	for _, code := range []string{"spring", "autumn"} {
		if _, err := domain.NewCampaigns(w.st, w.now).Create(t.Context(), code, code); err != nil {
			t.Fatal(err)
		}
	}
	tag := func(campaign, want string) {
		t.Helper()
		wantJSON(t, campaign, w.act(http.MethodPost, "/campaign", `{"campaign":"`+campaign+`"}`), `{"tagged":`+want+`}`)
	}
	tag("c_spring", "false") // the account has a subscription
	w.exec(`DELETE FROM tg_links WHERE tg_id = $1`, shopTgID)
	tag("c_none", "false")
	tag("c_spring", "true")
	tag("c_autumn", "false")
	expect(t, "no link of a campaign", w.act(http.MethodPost, "/campaign", `{"campaign":"spring"}`), http.StatusUnprocessableEntity, "validation failed")
	if n := w.count(`SELECT count(*) FROM tg_chats JOIN campaigns c ON c.id = campaign_id WHERE tg_id = $1 AND c.code = 'spring'`, shopTgID); n != 1 {
		t.Error("the first campaign is not the account's")
	}
}

// The panel sends the owner the new link and shows it to nobody else: not in the answer, the journal
// or the answer kept for the key. The key again does nothing more, and the admin's rules hold.
func TestAccountReissue(t *testing.T) {
	w := newActsWorld(t)
	old := w.subscription(w.mine).SubToken
	expect(t, "another's", w.reissue(w.theirs), http.StatusNotFound, "object_denied")
	for _, name := range []string{"the first", "its key again"} {
		wantJSON(t, name, w.reissue(w.mine, idempotencyHeader, "k-reissue"), `{"user":`+strconv.FormatInt(w.mine, 10)+`,"reissued":true}`)
	}
	fresh := w.subscription(w.mine).SubToken
	if fresh == old {
		t.Fatal("the old link works")
	}
	sent := w.waitForMessage(1)
	if text, _ := sent[0]["text"].(string); sent[0]["chat_id"] != float64(shopTgID) || !strings.Contains(text, v3SubBase+"/"+fresh) {
		t.Errorf("the message: %v", sent[0])
	}
	if n := w.count(`SELECT (SELECT count(*) FROM audit_log WHERE strpos(details, $1) > 0) + (SELECT count(*) FROM addon_idempotency WHERE strpos(convert_from(body, 'UTF8'), $1) > 0)`, fresh); n != 0 {
		t.Error("the panel keeps the new link beside the subscription")
	}
	if strings.Contains(w.log.String(), fresh) {
		t.Error("the log holds the new link")
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'user.reissue' AND addon_iid = $1 AND details::jsonb->>'actor' = 'subscriber' AND details::jsonb->>'via' = 'addon'`, v3IID); n != 1 {
		t.Errorf("%d lines of the journal about the subscriber's reissue through the addon", n)
	}
	wantReason(t, "past the limit", w.reissue(w.mine), "reissue_cooldown")
	w.saveSetting(settings.KeyReissueRules, domain.ReissueRules{Off: true, Limit: 1, Days: 1})
	wantReason(t, "switched off", w.reissue(w.mine), "reissue_off")
	if w.subscription(w.mine).SubToken != fresh || len(w.tg.messages()) != 1 {
		t.Error("a refused reissue changed the link or sent a message")
	}
}

// Without a bot the link is new all the same.
func TestAccountReissueWithTheBotOff(t *testing.T) {
	w := newActsWorld(t)
	w.outbox.Store(nil)
	old := w.subscription(w.mine).SubToken
	expect(t, "the bot is off", w.reissue(w.mine), http.StatusOK, "")
	if w.subscription(w.mine).SubToken == old || len(w.tg.messages()) != 0 {
		t.Error("the link is the old one, or a message went")
	}
}

// A subscriber unbinds a device of his own subscription within the admin's rules, once a key.
func TestAccountUnbind(t *testing.T) {
	w := newActsWorld(t)
	w.saveSetting(settings.KeyUnbindRules, domain.UnbindRules{Limit: 1, Days: 1})
	first, second, foreign := w.device(w.mine, "h1"), w.device(w.mine, "h2"), w.device(w.theirs, "h3")
	expect(t, "another's device", w.unbind(w.mine, foreign), http.StatusNotFound, "object_denied")
	expect(t, "another's subscription", w.unbind(w.theirs, foreign), http.StatusNotFound, "object_denied")
	for _, name := range []string{"the first", "its key again"} {
		wantJSON(t, name, w.unbind(w.mine, first, idempotencyHeader, "k-unbind"),
			`{"user":`+strconv.FormatInt(w.mine, 10)+`,"device":`+strconv.FormatInt(first, 10)+`,"unbound":true}`)
	}
	wantReason(t, "past the limit", w.unbind(w.mine, second), "unbind_cooldown")
	w.saveSetting(settings.KeyUnbindRules, domain.UnbindRules{Off: true, Limit: 1, Days: 1})
	wantReason(t, "switched off", w.unbind(w.mine, second), "unbind_off")
	if n := w.count(`SELECT count(*) FROM bound_devices WHERE id IN ($1, $2)`, second, foreign); n != 2 {
		t.Errorf("%d of the two other devices are bound", n)
	}
	if n := w.count(`SELECT count(*) FROM audit_log WHERE action = 'user.unbind_device' AND addon_iid = $1`, v3IID); n != 1 {
		t.Errorf("%d lines of the journal about the device", n)
	}
}
