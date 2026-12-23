package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/chats"
	"mikan/internal/panel/support"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	"mikan/test/fakes/telegram"
)

const (
	v3ChatsPath = v3InstallPath + "/chats"
	chatsBot    = int64(1)
	chatsOwner  = int64(500)
	staffChat   = int64(-1001) // private
	newsChat    = int64(-1002) // public
	authorChat  = int64(-1003) // the admin does not run it
)

// chatsWorld is newInstallsWorld whose addon posts to chats and reads the names of all subscriptions, and
// whose service has a bot.
type chatsWorld struct {
	*v3World
	tg *telegram.Server
}

func newChatsWorld(t *testing.T) *chatsWorld {
	t.Helper()
	w := &chatsWorld{v3World: newOwnerWorld(t), tg: telegram.New(telegram.Config{Token: "1:t"})}
	why := map[string]string{"en": "Post"}
	w.useManifest(installManifest("1.4.0", map[string]any{"permissions": []map[string]any{
		{"scope": "users:read", "fields": []string{"pii"}, "why": why}, {"scope": "bot:holder", "optional": true, "why": why}, {"scope": "bot:chats", "optional": true, "why": why},
	}}))
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{"users:read": {"objects": ["subject"], "fields": ["pii"]}, "bot:chats": {"objects": ["granted"], "limits": {"messages_per_day": 10}}}'`)
	w.saveSetting(tgate.KeyInfraAdminChat, chatsOwner)
	both := func(title string, id int64, name, owner string) telegram.Group {
		return telegram.Group{Chat: telegram.Chat{ID: id, Kind: "supergroup", Title: title, Username: name}, Forum: true,
			Members: map[int64]map[string]any{chatsBot: {"status": "member"}, chatsOwner: {"status": owner}}}
	}
	w.tg.AddGroups(both("Staff", staffChat, "", "administrator"), both("News", newsChat, "acme_news", "creator"), both("Author", authorChat, "", "member"))
	srv := httptest.NewServer(w.tg)
	t.Cleanup(srv.Close)
	w.bot.Store(tgapi.NewClient(srv.URL, "1:t", nil))
	return w
}

// chatsOf are the chats of the world w, whose bot is w.bot.
func (w *v3World) chatsOf(d chats.Deps) *chats.Service {
	d.Changed = func() { outsideControl{w.outside}.Wake() }
	d.Telegram = func() (*tgapi.Client, int64, error) {
		if client := w.bot.Load(); client != nil {
			return client, chatsBot, nil
		}
		return nil, 0, tgate.ErrOff
	}
	return chats.New(d)
}

func (w *chatsWorld) check(chat string) (AddonChatCheck, addonAnswer) {
	w.t.Helper()
	got := w.admin(http.MethodPost, v3ChatsPath+"/check", `{"chat": `+strconv.Quote(chat)+`}`)
	if got.status != http.StatusOK {
		return AddonChatCheck{}, got
	}
	return decoded[AddonChatCheck](w.t, got), got
}

// The admin sees the chat with what the addon reads and could post there, and the addon has it from its
// next request until he takes it back; each is told to the addon and to the journal (§8.9).
func TestGrantAddonChat(t *testing.T) {
	w := newChatsWorld(t)
	look, _ := w.check("-1001")
	if look.Chat.Title != "Staff" || look.Danger != "sens" || look.RequiresReauth || len(look.Reads) != 2 || !strings.Contains(look.Reads[0].En+look.Reads[1].En, "personal data") {
		t.Fatalf("the check: %+v", look)
	}
	w.outside.asked()
	grant := func(thread int64) addonAnswer {
		return w.admin(http.MethodPost, v3ChatsPath, fmt.Sprintf(`{"chat": "-1001", "thread_id": %d, "chat_sha256": %q}`, thread, look.ChatSHA256))
	}
	expect(t, "a topic he did not look at", grant(12), http.StatusConflict, "permissions_changed")
	expect(t, "grant", grant(0), http.StatusNoContent, "")
	if calls := w.outside.asked(); !slices.Contains(calls, "addon.Wake") {
		t.Errorf("the addon is not told: %q", calls)
	}
	at := w.count(`SELECT granted_at FROM addon_chat_grants`)
	wantJSON(t, "the addon reads", w.addon(http.MethodGet, "/api/v1/bot/chats", ""),
		fmt.Sprintf(`{"items": [{"id": -1001, "type": "supergroup", "title": "Staff", "granted_at": %q}]}`, time.Unix(at, 0).UTC().Format(time.RFC3339)))
	if got := w.admin(http.MethodGet, v3ChatsPath, ""); !strings.Contains(got.body, `"id":-1001`) || strings.Contains(got.body, "reason") {
		t.Errorf("the admin reads %d %s", got.status, got.body)
	}
	expect(t, "with the grant that has changed since", grant(0), http.StatusConflict, "permissions_changed")
	expect(t, "revoke", w.admin(http.MethodDelete, v3ChatsPath+"/-1001", ""), http.StatusNoContent, "")
	expect(t, "again", w.admin(http.MethodDelete, v3ChatsPath+"/-1001", ""), http.StatusNotFound, "not_found")
	if got := w.addon(http.MethodGet, "/api/v1/bot/chats", ""); !strings.Contains(got.body, `"items":[]`) {
		t.Errorf("after it: %s", got.body)
	}
	if rev := w.count(`SELECT rev FROM addon_grants_v3`); rev != 3 {
		t.Errorf("rev %d", rev)
	}
}

// A public chat makes a grant that reads personal data crit (K7): the chat takes the password, and so
// does what the admin gives the addon after it.
func TestPublicChatTakesThePassword(t *testing.T) {
	w := newChatsWorld(t)
	look, _ := w.check("@acme_news")
	if look.Danger != "crit" || !look.RequiresReauth || look.Chat.Username != "acme_news" {
		t.Fatalf("the check: %+v", look)
	}
	more := fmt.Sprintf(`, "chat": "@acme_news", "chat_sha256": %q`, look.ChatSHA256)
	expect(t, "no password", w.admin(http.MethodPost, v3ChatsPath, `{"password": ""`+more+`}`), http.StatusUnprocessableEntity, "validation")
	if n := w.count(`SELECT count(*) FROM addon_chat_grants`); n != 0 {
		t.Fatal("granted without the password")
	}
	expect(t, "with it", w.admin(http.MethodPost, v3ChatsPath, w.credentials(more)), http.StatusNoContent, "")
	if got := decoded[AddonInstallView](t, w.admin(http.MethodGet, v3InstallPath, "")); got.Danger != "crit" || !got.Grant.RequiresReauth {
		t.Errorf("the card: %s %t", got.Danger, got.Grant.RequiresReauth)
	}
	take := w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 2, "scopes": {"users:read": {"fields": []}}}`)
	expect(t, "less of it", take, http.StatusOK, "")
	expect(t, "it back", w.admin(http.MethodPatch, v3InstallPath+"/grant", `{"rev": 3, "scopes": {"users:read": {"fields": ["pii"]}}}`), http.StatusUnprocessableEntity, "validation")
}

// What the panel answers to a chat it does not grant: the reason of chat_not_owned, a field, or what the
// addon or the bot lacks.
func TestAddonChatRefused(t *testing.T) {
	w := newChatsWorld(t)
	_, author := w.check("-1003")
	expect(t, "the author's chat", author, http.StatusBadRequest, "chat_not_owned")
	if author.value != "not_admin" {
		t.Errorf("the reason is %q", author.value)
	}
	_, invite := w.check("https://t.me/+AbCd")
	wantField(t, invite, "body.chat", "chat_ref")
	look, _ := w.check("-1001")
	body := fmt.Sprintf(`{"chat": "-1001", "chat_sha256": %q}`, look.ChatSHA256)
	for _, in := range []support.CreateInput{{Level: support.LevelView}, {Level: support.LevelChange, Extended: true, ShowPeople: true}} {
		operator := w.operator(in)
		expect(t, "an operator checks", operator(http.MethodPost, v3ChatsPath+"/check", body), http.StatusForbidden, "support_denied")
		expect(t, "an operator grants", operator(http.MethodPost, v3ChatsPath, body), http.StatusForbidden, "support_denied")
		expect(t, "an operator revokes", operator(http.MethodDelete, v3ChatsPath+"/-1001", ""), http.StatusForbidden, "support_denied")
		expect(t, "an operator reads", operator(http.MethodGet, v3ChatsPath, ""), http.StatusOK, "")
	}
	w.tg.Refuse("getChat", telegram.TooMany(5), 1)
	_, busy := w.check("-1001")
	expect(t, "Telegram does not answer now", busy, http.StatusBadGateway, "tg_unreachable")
	w.bot.Store(nil)
	_, off := w.check("-1001")
	expect(t, "the bot is off", off, http.StatusConflict, "bot_off")
	w.exec(`UPDATE addon_grants_v3 SET permissions = '{}'`)
	_, none := w.check("-1001")
	expect(t, "without bot:chats", none, http.StatusConflict, "chats_not_given")
	expect(t, "the addon without it", w.addon(http.MethodGet, "/api/v1/bot/chats", ""), http.StatusForbidden, "scope_denied")
	expect(t, "nobody", w.admin(http.MethodGet, addonInstallsPath+"/nobody/chats", ""), http.StatusNotFound, "not_found")
}
