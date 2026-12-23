package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/support"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

const holderToken = "1:t"

func optional(ask v3trusttest.Doc) v3trusttest.Doc {
	out := v3trusttest.Doc{"optional": true}
	for k, v := range ask {
		out[k] = v
	}
	return out
}

func asksBot(scope string) v3trusttest.Doc {
	return v3trusttest.Doc{"scope": scope, "why": v3trusttest.Doc{"en": "For the bot"}, "optional": true}
}

// newHandoverWorld is newMarketWorld where notes, which does not work without the bot, holds it, and tools,
// which does, was installed without it. The bot is on and talks to the Telegram given.
func newHandoverWorld(t *testing.T) (*v3World, *telegram.Server) {
	t.Helper()
	w := newMarketWorld(t)
	w.shelf.put(shelfRegistry, asks(v3trusttest.Registry(w.now()), notes, asksUsers, asksHolder, asksBot("bot:notices"), asksBot("bot:chats")))
	w.shelf.put(shelfSource, asks(v3trusttest.Source(w.now()), tools, optional(asksHolder), asksBot("bot:notices")))
	w.approveChoices(notes, notesNew, `{}`)
	w.runs("notes", "current", 1)
	w.approveChoices(tools, "0.2.0", `{"denied": ["bot:holder", "bot:notices"]}`)
	w.exec(`UPDATE addon_installs SET state = 'running' WHERE iid = 'tools'`)
	tg := telegram.New(telegram.Config{Token: holderToken})
	srv := httptest.NewServer(tg)
	t.Cleanup(srv.Close)
	w.bot.Store(tgapi.NewClient(srv.URL, holderToken, nil))
	w.outside.asked()
	return w, tg
}

// slot is whom the updates of the bot go to.
func (w *v3World) slot() string {
	w.t.Helper()
	iid, err := holder.Slot(context.Background(), settings.New(w.st.Q))
	if err != nil {
		w.t.Fatal(err)
	}
	return iid
}

// holding are the installations whose grant has bot:holder.
func (w *v3World) holding() string {
	w.t.Helper()
	var iids string
	if err := w.st.DB.QueryRow(`SELECT COALESCE(string_agg(DISTINCT iid, ',' ORDER BY iid), '') FROM addon_grants_v3 WHERE permissions ? 'bot:holder'`).Scan(&iids); err != nil {
		w.t.Fatal(err)
	}
	return iids
}

func (w *v3World) stateOf(iid string) string {
	w.t.Helper()
	var state string
	if err := w.st.DB.QueryRow(`SELECT state FROM addon_installs WHERE iid = $1`, iid).Scan(&state); err != nil {
		w.t.Fatal(err)
	}
	return state
}

func (w *v3World) wantHolder(what, iid string) {
	w.t.Helper()
	if slot, holding := w.slot(), w.holding(); slot != iid || holding != iid {
		w.t.Errorf("%s: the updates go to %q and the grant of %q holds the bot, want %q", what, slot, holding, iid)
	}
}

func (w *v3World) botView() BotHolderView {
	w.t.Helper()
	got := w.admin(http.MethodGet, botHolderPath, "")
	expect(w.t, "who holds the bot", got, http.StatusOK, "")
	return decoded[BotHolderView](w.t, got)
}

func (w *v3World) offer(iid string) BotHolderOffer {
	w.t.Helper()
	offers := w.botView().Offers
	i := slices.IndexFunc(offers, func(o BotHolderOffer) bool { return o.IID == iid })
	if i < 0 {
		w.t.Fatalf("%s is not offered: %+v", iid, offers)
	}
	return offers[i]
}

func (w *v3World) takeBot(iid, hash string) addonAnswer {
	return w.admin(http.MethodPost, addonInstallsPath+"/"+iid+"/holder", w.credentials(fmt.Sprintf(`, "consent_sha256": %q`, hash)))
}

// useBot gives iid what a holder has of the bot: an update, a message, an interaction with a question and
// a chat.
func (w *v3World) useBot(iid string) {
	w.exec(`INSERT INTO addon_updates (update_id, body, created_at, holder_iid, tg_id, kind) VALUES (1, '{"update_id": 1}', 1, $1, 555, 'message')`, iid)
	w.exec(`INSERT INTO addon_bot_messages (iid, chat_id, message_id, kind, at) VALUES ($1, 555, 10, 'own', 1)`, iid)
	w.exec(`INSERT INTO addon_interactions (hash, iid, account, tg_id, source, created_at, expires_at) VALUES (repeat('a', 64), $1, 'acc_1', 555, 'bot', 1, 4000000000)`, iid)
	w.exec(`INSERT INTO addon_object_access (iid, kind, object_id, source, expires_at) VALUES ($1, 'account', '555', 'interaction', 4000000000)`, iid)
	w.exec(`INSERT INTO addon_chat_grants (iid, chat_id, type, title, granted_at) VALUES ($1, -100, 'group', 'Staff', 1)`, iid)
}

// used is how much of useBot is left.
func (w *v3World) used() int64 {
	return w.count(`SELECT (SELECT count(*) FROM addon_updates) + (SELECT count(*) FROM addon_bot_messages) + (SELECT count(*) FROM addon_interactions)
		+ (SELECT count(*) FROM addon_object_access WHERE source = 'interaction') + (SELECT count(*) FROM addon_chat_grants)`)
}

// The bot goes from one addon to another whole (Б32): the scopes, the updates, what the one before opened
// and its chats, and its commands leave Telegram. All else the one before holds stays, and as it does not
// work without the bot it waits for the admin.
func TestBotChangesHolder(t *testing.T) {
	w, tg := newHandoverWorld(t)
	w.wantHolder("installed", "notes")
	if !w.botView().OfficialReturns { // the panel installs it anew
		t.Error("told that no official bot returns, and none is installed")
	}
	w.useBot("notes")
	if err := w.holder.NoteFace(context.Background(), func(f *holder.Face) { f.SetCommands("ru", true); f.SetMenuButton("web_app") }); err != nil {
		t.Fatal(err)
	}
	offer := w.offer("tools")
	if len(offer.Gives) != 2 || offer.Refused != "" || offer.Gives[0].Ru == "" {
		t.Errorf("offered %+v", offer)
	}
	unchanged := func(what string, got addonAnswer, status int, code string) {
		t.Helper()
		expect(t, what, got, status, code)
		w.wantHolder(what, "notes")
		if w.used() != 5 {
			t.Errorf("%s: something the holder had is gone", what)
		}
	}
	unchanged("another hash", w.takeBot("tools", strings.Repeat("a", 64)), http.StatusConflict, "permissions_changed")
	unchanged("the holder again", w.takeBot("notes", offer.ConsentSHA256), http.StatusConflict, "permissions_changed")
	unchanged("one that does not ask", w.takeBot(v3IID, offer.ConsentSHA256), http.StatusConflict, "scope_not_offered")
	unchanged("no password", w.admin(http.MethodPost, addonInstallsPath+"/tools/holder", fmt.Sprintf(`{"consent_sha256": %q}`, offer.ConsentSHA256)), http.StatusUnprocessableEntity, "validation")
	operator := w.operator(support.CreateInput{Level: support.LevelChange, Extended: true, ShowPeople: true})
	unchanged("an operator", operator(http.MethodPost, addonInstallsPath+"/tools/holder", fmt.Sprintf(`{"consent_sha256": %q}`, offer.ConsentSHA256)), http.StatusForbidden, "support_denied")

	from := tg.Count()
	got := w.takeBot("tools", offer.ConsentSHA256)
	expect(t, "the change", got, http.StatusOK, "")
	taken := decoded[BotHolderTaken](t, got)
	if taken.Holder == nil || taken.Holder.IID != "tools" || taken.Previous == nil || taken.Previous.IID != "notes" || len(taken.Warnings) != 0 {
		t.Errorf("answered %s", got.body)
	}
	w.wantHolder("taken", "tools")
	if w.used() != 0 {
		t.Error("something the holder before had is left")
	}
	if g, _ := w.grantSlot("notes", "current"); !strings.Contains(string(g.Permissions), "users:read") || strings.Contains(string(g.Permissions), "bot:") {
		t.Errorf("the holder before holds %s", g.Permissions)
	}
	if notes, tools := w.stateOf("notes"), w.stateOf("tools"); notes != "pending_consent" || tools != "running" {
		t.Errorf("the one before is %s, the holder %s", notes, tools)
	}
	var methods []string
	for _, call := range tg.Calls(from) {
		methods = append(methods, call.Method+" "+fmt.Sprint(call.Str("language_code")))
	}
	if len(methods) != 3 || !strings.HasPrefix(methods[0], "setChatMenuButton") || !strings.HasPrefix(methods[2], "deleteMyCommands ru") {
		t.Errorf("Telegram was asked %q", methods)
	}
	if calls := w.outside.asked(); !slices.Contains(calls, "host.GrantsChanged") {
		t.Errorf("the host is not told: %q", calls)
	}
	digestOf := func(iid string) string { g, _ := w.grantSlot(iid, "current"); return g.Digest }
	var refused *v3auth.Problem
	if _, err := w.holder.Poll(t.Context(), v3auth.Principal{IID: "notes", Digest: digestOf("notes")}, holder.PollQuery{}); !errors.As(err, &refused) || refused.Status != http.StatusForbidden {
		t.Errorf("getUpdates of the one before: %v", err)
	}
	if updates, err := w.holder.Poll(t.Context(), v3auth.Principal{IID: "tools", Digest: digestOf("tools")}, holder.PollQuery{}); err != nil || len(updates) != 0 {
		t.Errorf("getUpdates of the new one: %d, %v", len(updates), err)
	}

	// Back again, by what it waits for, while Telegram does not answer.
	w.bot.Store(tgapi.NewClient("http://127.0.0.1:1", holderToken, nil))
	got = w.takeBot("notes", w.offer("notes").ConsentSHA256)
	expect(t, "the change back", got, http.StatusOK, "")
	if warnings := decoded[BotHolderTaken](t, got).Warnings; !slices.Equal(warnings, []string{warnBotFace}) {
		t.Errorf("warned of %q", warnings)
	}
	w.wantHolder("taken back", "notes")
	if state := w.stateOf("notes"); state != "running" {
		t.Errorf("the holder is %s", state)
	}
}

// Two admins give the bot to two addons at once: one gets it, and the other admin looks again.
func TestTwoHoldersTakenAtOnce(t *testing.T) {
	w, _ := newHandoverWorld(t)
	expect(t, "the stop", w.admin(http.MethodPost, addonInstallsPath+"/notes/stop", ""), http.StatusOK, "")
	w.exec(`UPDATE addon_installs SET state = 'running' WHERE iid = 'notes'`)
	if slot := w.slot(); slot != "" {
		t.Fatalf("the updates go to %q", slot)
	}
	iids := []string{"notes", "tools"}
	bodies := make([]string, len(iids))
	for i, iid := range iids {
		bodies[i] = w.credentials(fmt.Sprintf(`, "consent_sha256": %q`, w.offer(iid).ConsentSHA256))
	}
	w.exec(`UPDATE admins SET totp_secret = NULL`) // a code is good for one request of the two
	statuses := make([]int, len(iids))
	var wg sync.WaitGroup
	for i, iid := range iids {
		wg.Go(func() { statuses[i] = w.admin(http.MethodPost, addonInstallsPath+"/"+iid+"/holder", bodies[i]).status })
	}
	wg.Wait()
	winner := slices.Index(statuses, http.StatusOK)
	if winner < 0 || statuses[1-winner] != http.StatusConflict {
		t.Fatalf("answered %v", statuses)
	}
	w.wantHolder("taken", iids[winner])
}

// An installation with take_holder takes the bot in its own transaction, and what the host does not take
// gives it back with the scopes, the state and the chats of the one before.
func TestInstallTakesTheBot(t *testing.T) {
	w, _ := newHandoverWorld(t)
	w.exec(`DELETE FROM addon_installs WHERE iid = 'tools'`)
	w.useBot("notes")
	before, _ := w.grantSlot("notes", "current")
	install := func(more string) addonAnswer {
		return w.approveHash(tools, "0.2.0", w.window(tools, "0.2.0").ConsentSHA256, `, "ack": true, `+strings.Trim(w.credentials(""), "{}")+more)
	}
	got := install("")
	expect(t, "without the admin's word", got, http.StatusConflict, "holder_taken")
	if got.value != "notes" {
		t.Errorf("the holder is %q", got.value)
	}

	w.outside.applyErr = errors.New("the disk is full")
	expect(t, "refused by the host", install(`, "take_holder": true`), http.StatusInternalServerError, "host_failed")
	w.outside.applyErr = nil
	w.wantHolder("undone", "notes")
	after, _ := w.grantSlot("notes", "current")
	if string(after.Permissions) != string(before.Permissions) || after.Rev <= before.Rev || w.stateOf("notes") != "running" ||
		w.count(`SELECT count(*) FROM addon_chat_grants WHERE iid = 'notes'`) != 1 {
		t.Errorf("the holder has %s, had %s, and is %s", after.Permissions, before.Permissions, w.stateOf("notes"))
	}
	if former := w.botView().Previous; former != nil {
		t.Errorf("held before by %+v", former)
	}

	expect(t, "with his word", install(`, "take_holder": true`), http.StatusOK, "")
	w.wantHolder("installed", "tools")
}

// What an approval cannot have is said before the admin's password is asked: his code of 2FA is still good
// for the answer about the holder, and a stopped addon is not offered a bot it would not get.
func TestApprovalAsksOfTheHolderFirst(t *testing.T) {
	w, _ := newHandoverWorld(t)
	approve := func(said, more string) addonAnswer {
		const all = `{"denied": []}` // the window of an installed addon keeps what he denied it before
		hash := decoded[v3consent.ConsentWindow](t, w.choose(tools, "0.2.0", all)).ConsentSHA256
		return w.approveHash(tools, "0.2.0", hash, `, "ack": true, "choices": `+all+`, `+said+more)
	}
	w.exec(`UPDATE addon_installs SET state = 'stopped' WHERE iid = 'tools'`)
	for _, more := range []string{"", `, "take_holder": true`} {
		got := approve(strings.Trim(w.credentials(""), "{}"), more)
		expect(t, "a stopped addon"+more, got, http.StatusConflict, "addon_state")
		if got.value != "stopped" {
			t.Errorf("its state is %q", got.value)
		}
	}
	w.wantHolder("refused", "notes")

	w.exec(`DELETE FROM addon_installs WHERE iid = 'tools'`)
	said := strings.Trim(w.credentials(""), "{}")
	expect(t, "without the admin's word", approve(said, ""), http.StatusConflict, "holder_taken")
	expect(t, "with his word and the same code", approve(said, `, "take_holder": true`), http.StatusOK, "")
	w.wantHolder("installed", "tools")
}

// The official bot another addon took the bot from has it again, as it held it, once that one is stopped or
// removed, unless the admin does not want it back (AutoBotKey) or it does not run. The admin is told
// beforehand whether it will. A suspension leaves the bot where it is.
func TestOfficialBotReturns(t *testing.T) {
	for _, c := range []struct {
		name, action string
		auto         bool
		official     v3auth.InstallState
		returns      bool
		slot         string
	}{
		{"removed", "remove", true, v3auth.InstallRunning, true, "telegram"}, {"stopped", "stop", true, v3auth.InstallRunning, true, "telegram"},
		{"removed, not wanted back", "remove", false, v3auth.InstallRunning, false, ""}, {"stopped, not wanted back", "stop", false, v3auth.InstallRunning, false, "notes"},
		{"removed, the official one stopped", "remove", true, v3auth.InstallStopped, false, ""},
		{"suspended", "suspend", true, v3auth.InstallRunning, true, "notes"},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newMarketWorld(t)
			w.shelf.put(shelfCatalog, asks(v3trusttest.Catalog(w.now()), bot, asksHolder, asksBot("bot:notices")))
			w.shelf.put(shelfRegistry, asks(v3trusttest.Registry(w.now()), notes, asksHolder))
			w.approveChoices(bot, "3.0.2", `{"denied": ["bot:notices"]}`)
			w.runs("telegram", "current", 1)
			expect(t, "the taking", w.approveHash(notes, notesNew, w.window(notes, notesNew).ConsentSHA256,
				`, "ack": true, "take_holder": true, `+strings.Trim(w.credentials(""), "{}")), http.StatusOK, "")
			w.wantHolder("taken", "notes")
			if !c.auto {
				if err := settings.Set(t.Context(), settings.New(w.st.Q), holder.AutoBotKey, false); err != nil {
					t.Fatal(err)
				}
			}
			w.exec(`UPDATE addon_installs SET state = $1 WHERE iid = 'telegram'`, string(c.official))
			if view := w.botView(); view.OfficialReturns != c.returns {
				t.Errorf("told that the official bot returns: %t", view.OfficialReturns)
			}
			body := ""
			if c.action == "suspend" {
				body = `{}`
			}
			expect(t, c.action, w.admin(http.MethodPost, addonInstallsPath+"/notes/"+c.action, body), http.StatusOK, "")
			if slot := w.slot(); slot != c.slot {
				t.Errorf("the updates go to %q", slot)
			}
			if c.slot != "telegram" {
				return
			}
			w.wantHolder("returned", "telegram")
			if g, _ := w.grantSlot("telegram", "current"); strings.Contains(string(g.Permissions), "bot:notices") || w.stateOf("telegram") != "running" {
				t.Errorf("the official bot is %s with %s", w.stateOf("telegram"), g.Permissions)
			}
			// Removed itself, it stays away.
			expect(t, "the official bot removed", w.admin(http.MethodPost, addonInstallsPath+"/telegram/remove", ""), http.StatusOK, "")
			if view := w.botView(); view.Holder != nil || view.OfficialReturns {
				t.Errorf("after its removal: %+v", view)
			}
		})
	}
}

// A holder the admin stopped has the bot again by its next start, and by no approval before it, when nobody
// else took it.
func TestStoppedHolderStartsWithTheBot(t *testing.T) {
	w, _ := newHandoverWorld(t)
	expect(t, "the stop", w.admin(http.MethodPost, addonInstallsPath+"/notes/stop", ""), http.StatusOK, "")
	if slot := w.slot(); slot != "" {
		t.Fatalf("the updates go to %q", slot)
	}
	w.approveChoices(notes, notesNew, `{}`)
	if slot := w.slot(); slot != "" {
		t.Errorf("approved while it is stopped, the updates go to %q", slot)
	}
	expect(t, "the start", w.admin(http.MethodPost, addonInstallsPath+"/notes/start", ""), http.StatusOK, "")
	w.wantHolder("started", "notes")
}
