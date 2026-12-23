package api

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

const (
	botConfigPath = "/api/v1/bot/config"
	subLinkPath   = "/api/v1/bot/subscription-link"
)

// wantJSON fails unless got is 200 with the JSON want, in any order of the fields.
func wantJSON(t *testing.T, name string, got addonAnswer, want string) {
	t.Helper()
	var have, wanted any
	if err := json.Unmarshal([]byte(want), &wanted); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(got.body), &have); err != nil || got.status != http.StatusOK || !reflect.DeepEqual(have, wanted) {
		t.Errorf("%s: %d %s, want %s", name, got.status, got.body, want)
	}
}

// newHolderWorld is the panel with an addon that holds the bot.
func newHolderWorld(t *testing.T) *v3World {
	t.Helper()
	w := newV3World(t)
	w.grant(map[string]v3store.StoredPermission{"bot:holder": {Objects: []addonauth.Selector{addonauth.SelectorBotContacts}, Limits: map[string]int64{"messages_per_day": 1000}}}, nil)
	return w
}

func (w *v3World) saveSetting(key string, v any) {
	w.t.Helper()
	if err := settings.Set(context.Background(), settings.New(w.st.Q), key, v); err != nil {
		w.t.Fatal(err)
	}
}

// The holder reads the admin's setup of the bot as addon_api.yaml has it: the texts as Telegram's
// HTML with their {variables}, the built-in ones where the admin wrote none, and whether the Mini
// App works rather than whether it is on.
func TestAddonReadsTheBotConfig(t *testing.T) {
	w := newHolderWorld(t)
	cfg := bottext.Default("en")
	cfg.Buttons = []bottext.MenuButton{
		{ID: "sub", Action: "sub", Label: "Subscription", On: true},
		{ID: "c2", Action: "url", Label: "Site", Row: true, URL: "https://acme.dev/", Icon: "5368324170671202286"},
		{ID: "c3", Action: "page", Label: "Rules", On: true, Text: "**Rules** of {brand} <3"},
	}
	cfg.Texts = bottext.Texts{Welcome: "*Hi* & welcome to {brand}", FreeButton: "Free <now>", Reissued: "a new link: {link}"}
	cfg.Notify.Traffic90 = false
	cfg.Channel = tgapi.Channel{Required: true, Chat: "-1001234567890", URL: "https://t.me/acme_news"}
	w.saveSetting(tgate.KeyConfig, cfg)

	read := func() AddonBotConfig {
		t.Helper()
		got := w.addon(http.MethodGet, botConfigPath, "")
		if got.status != http.StatusOK {
			t.Fatalf("%d %s", got.status, got.body)
		}
		return decoded[AddonBotConfig](t, got)
	}
	got := read()
	wantMenu := []AddonBotButton{
		{ID: "sub", Action: "sub", Text: "Subscription", On: true},
		{ID: "c2", Action: "url", Text: "Site", Row: true, URL: "https://acme.dev/", Icon: "5368324170671202286"},
		{ID: "c3", Action: "page", Text: "Rules", On: true, Page: "<b>Rules</b> of {brand} &lt;3"},
	}
	if !reflect.DeepEqual(got.Menu, wantMenu) {
		t.Errorf("the menu: %+v", got.Menu)
	}
	if got.Texts.Welcome != "<i>Hi</i> &amp; welcome to {brand}" || got.Texts.FreeButton != "Free <now>" {
		t.Errorf("the admin's texts: %+v", got.Texts)
	}
	if want := bottext.Template(bottext.DefaultTexts("en").Main); got.Texts.Main != want {
		t.Errorf("the text the admin left empty: %q, want %q", got.Texts.Main, want)
	}
	texts := reflect.ValueOf(got.Texts)
	for i := range texts.NumField() {
		name, text := texts.Type().Field(i).Name, texts.Field(i).String()
		if text == "" {
			t.Errorf("%s is empty", name)
		}
		if name == "FreeButton" {
			continue
		}
		if _, err := tgtext.Parse(tgtext.HTML, text); err != nil {
			t.Errorf("%s is no HTML of Telegram: %v: %q", name, err, text)
		}
	}
	if got.Lang != "en" || got.Notify != (AddonBotNotify{Expire3d: true, Expire1d: true, Expired: true, Traffic100: true}) ||
		!got.MiniApp || !got.PromoButton || !got.CleanChat {
		t.Errorf("the switches: %+v", got)
	}
	if n := got.QuietNight; n == nil || *n != (AddonBotNight{From: 22, To: 9, TZ: "Europe/Moscow"}) {
		t.Errorf("the quiet night: %+v", n)
	}
	if ch := got.Channel; ch == nil || !ch.Required || ch.ID == nil || *ch.ID != -1001234567890 || ch.URL != "https://t.me/acme_news" {
		t.Errorf("the channel: %+v", ch)
	}

	w.noPage.Store(true)
	cfg.QuietNight, cfg.Channel = false, tgapi.Channel{Chat: "@acme_news"}
	w.saveSetting(tgate.KeyConfig, cfg)
	got = read()
	if got.MiniApp || got.PromoButton {
		t.Error("the Mini App works without a trusted certificate")
	}
	if ch := got.Channel; ch == nil || ch.Required || ch.ID != nil || ch.URL != "https://t.me/acme_news" || got.QuietNight != nil {
		t.Errorf("a channel by its name, no quiet night: %+v %+v", ch, got.QuietNight)
	}
	cfg.Channel, cfg.Buttons = tgapi.Channel{}, nil
	w.saveSetting(tgate.KeyConfig, cfg)
	if body := w.addon(http.MethodGet, botConfigPath, "").body; !strings.Contains(body, `"channel":null`) || !strings.Contains(body, `"menu":[]`) {
		t.Errorf("no channel and no menu: %s", body)
	}
}

// The setup tells the holder neither the bot's token, nor the secret path of the subscriptions
// with the Mini App on it, nor the admin's chat; and it is the holder's alone.
func TestAddonBotConfigHoldsNoSecrets(t *testing.T) {
	w := newHolderWorld(t)
	const token, adminChat = "123456789:AAsecretsecretsecretsecretsecretsec", 777000777
	w.saveSetting(tgate.KeyToken, token)
	w.saveSetting(tgate.KeyInfraAdminChat, adminChat)
	w.saveSetting(infraalerts.KeyDiscord, infraalerts.Discord{URL: "https://discord.com/api/webhooks/1/s3cr3t"})
	got := w.addon(http.MethodGet, botConfigPath, "")
	if got.status != http.StatusOK {
		t.Fatalf("%d %s", got.status, got.body)
	}
	for name, secret := range map[string]string{"the token": "AAsecret", "the bot's id": "123456789", "the secret path": v3SubBase,
		"the panel's address": "203.0.113.10", "the admin's chat": strconv.Itoa(adminChat), "the Discord webhook": "s3cr3t"} {
		if strings.Contains(got.body, secret) {
			t.Errorf("the setup holds %s: %s", name, got.body)
		}
	}
	w.grant(map[string]v3store.StoredPermission{"service:read": {}}, nil)
	expect(t, "the setup without bot:holder", w.addon(http.MethodGet, botConfigPath, ""), http.StatusForbidden, "scope_denied")
	expect(t, "a link without bot:holder", w.addon(http.MethodPost, subLinkPath, `{"user":1}`), http.StatusForbidden, "scope_denied")
}

// linkSubscription makes a subscription of account tgID, who wrote to the bot and, when blocked,
// blocked it.
func (w *v3World) linkSubscription(name string, tgID, blocked int64) int64 {
	w.t.Helper()
	ctx, user := context.Background(), w.addUser(name)
	if err := w.st.Q.LinkTg(ctx, db.LinkTgParams{UserID: user, TgID: tgID, CreatedAt: 1}); err != nil {
		w.t.Fatal(err)
	}
	w.exec(`INSERT INTO tg_chats (tg_id, blocked, created_at, updated_at) VALUES ($1, $2, 1, 1)`, tgID, blocked)
	return user
}

func askLink(user int64) string { return `{"user":` + strconv.FormatInt(user, 10) + `}` }

// The panel sends the owner the link and the addon sees none of it; a repeated key sends no
// second message, and another key none within a minute.
func TestAddonHasTheLinkSent(t *testing.T) {
	w := newHolderWorld(t)
	tg := &newLinkBot{}
	w.outbox.Store(tg.outbox(t))
	user, other := w.linkSubscription("anna", 555, 0), w.linkSubscription("boris", 556, 0)
	card, err := w.st.Q.GetUser(context.Background(), user)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"the first", "its key again"} {
		got := w.addon(http.MethodPost, subLinkPath, askLink(user), idempotencyHeader, "k-link")
		if got.status != http.StatusNoContent || got.body != "" {
			t.Fatalf("%s: %d %s", name, got.status, got.body)
		}
	}
	sent := tg.messages()
	if len(sent) != 1 || sent[0]["chat_id"] != float64(555) {
		t.Fatalf("one message to the owner: %v", sent)
	}
	if text, _ := sent[0]["text"].(string); !strings.Contains(text, "<code>"+v3SubBase+"/"+card.SubToken+"</code>") || !strings.Contains(text, "«anna»") {
		t.Errorf("the message: %q", text)
	}
	soon := w.addon(http.MethodPost, subLinkPath, askLink(user))
	expect(t, "another key at once", soon, http.StatusTooManyRequests, "rate_limited")
	if wait, err := strconv.Atoi(soon.retryAfter); err != nil || wait < 1 || wait > 60 || soon.value != "subscription_link" {
		t.Errorf("wait %q for %q", soon.retryAfter, soon.value)
	}
	expect(t, "another subscription at once", w.addon(http.MethodPost, subLinkPath, askLink(other)), http.StatusNoContent, "")
	w.clock.Add(int64(linkEvery / time.Second))
	expect(t, "a minute later", w.addon(http.MethodPost, subLinkPath, askLink(user)), http.StatusNoContent, "")
	if n := len(tg.messages()); n != 3 {
		t.Errorf("%d messages in all, want 3", n)
	}
}

// Whatever keeps the bot from writing to the owner, the addon hears the same 404, so it learns
// neither whose the subscription is nor whether there is one; a refusal takes no turn.
func TestAddonLinkToNobody(t *testing.T) {
	w := newHolderWorld(t)
	tg := &newLinkBot{}
	w.outbox.Store(tg.outbox(t))
	silent := w.addUser("never wrote")
	if err := w.st.Q.LinkTg(context.Background(), db.LinkTgParams{UserID: silent, TgID: 600, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	refused := w.linkSubscription("blocks now", 602, 0)
	var first string
	for name, user := range map[string]int64{"no subscription": 999999, "no owner": w.addUser("nobody's"), "an owner who never wrote": silent,
		"an owner who blocked the bot": w.linkSubscription("blocked", 601, 1)} {
		for range 2 {
			got := w.addon(http.MethodPost, subLinkPath, askLink(user))
			expect(t, name, got, http.StatusNotFound, "object_denied")
			if first == "" {
				first = got.body
			}
			if got.body != first {
				t.Errorf("%s: %s, another says %s", name, got.body, first)
			}
		}
	}
	if sent := tg.messages(); len(sent) != 0 {
		t.Errorf("sent: %v", sent)
	}
	tg.refuse(http.StatusForbidden)
	if got := w.addon(http.MethodPost, subLinkPath, askLink(refused)); got.status != http.StatusNotFound || got.body != first {
		t.Errorf("blocked as the message goes: %d %s", got.status, got.body)
	}
	tg.refuse(http.StatusBadRequest)
	expect(t, "Telegram refuses the message", w.addon(http.MethodPost, subLinkPath, askLink(refused)), http.StatusBadGateway, "tg_send_failed")
	w.outbox.Store(nil)
	expect(t, "the bot is off", w.addon(http.MethodPost, subLinkPath, askLink(refused)), http.StatusConflict, "bot_off")
}

// The link in answer to the subscriber's own update costs nothing of messages_per_day, as a message of
// the proxy does not (§8.2). Of the addon's own idea it does: past the interaction, of one made up, and
// of another account's subscription.
func TestLinkInAnswerCostsNoMessage(t *testing.T) {
	w := newHolderWorld(t)
	w.grant(map[string]v3store.StoredPermission{"bot:holder": {Objects: []addonauth.Selector{addonauth.SelectorBotContacts}, Limits: map[string]int64{"messages_per_day": 1}}}, nil)
	w.gate.Given = w.holder.Credits()
	tg := &newLinkBot{}
	w.outbox.Store(tg.outbox(t))
	anna, second, boris := w.linkSubscription("anna", 555, 0), w.addUser("anna's second"), w.linkSubscription("boris", 556, 0)
	if err := w.st.Q.LinkTg(context.Background(), db.LinkTgParams{UserID: second, TgID: 555, CreatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	issued, err := w.holder.Issue(context.Background(), w.st.Q, v3IID, v3auth.InteractionBot, []holder.Seed{{ID: "1", TgID: 555}}, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	ask := func(user int64, itx string) addonAnswer {
		return w.addon(http.MethodPost, subLinkPath, askLink(user), v3auth.InteractionHeader, itx)
	}
	itx := issued[0].Interaction
	expect(t, "an answer", ask(anna, itx), http.StatusNoContent, "")
	expect(t, "another in the same interaction", ask(second, itx), http.StatusNoContent, "")
	expect(t, "somebody else's subscription", ask(boris, itx), http.StatusNoContent, "")
	w.clock.Add(int64(linkEvery / time.Second))
	expect(t, "somebody else's past the budget", ask(boris, itx), http.StatusTooManyRequests, "budget_exhausted")
	expect(t, "of its own idea", ask(anna, ""), http.StatusTooManyRequests, "budget_exhausted")
	expect(t, "by an interaction made up", ask(anna, "itx_other"), http.StatusTooManyRequests, "budget_exhausted")
	expect(t, "an answer past the budget", ask(anna, itx), http.StatusNoContent, "")
	w.clock.Add(int64(6 * time.Minute / time.Second))
	expect(t, "past the interaction", ask(anna, itx), http.StatusTooManyRequests, "budget_exhausted")
}
