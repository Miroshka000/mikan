package links

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/bottext"
	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/billing"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/storetest"
	"mikan/internal/panel/tgate"
	"mikan/internal/tgapi"
	"mikan/internal/tgtext"
)

const (
	iid   = "subs"
	other = "rival"
	buyer = 42
)

var (
	start  = time.Unix(1_800_000_000, 0)
	mine   = Chat{Kind: rules.Contacts, ID: buyer}
	public = Chat{Kind: rules.Granted, ID: -100}
	holder = v3auth.Principal{IID: iid, Grant: addonauth.Grant{scopeHolder: {}}}
	poster = v3auth.Principal{IID: iid, Grant: addonauth.Grant{scopeChats: {}}}
)

type world struct {
	t        *testing.T
	st       *store.Store
	set      *settings.Settings
	bot      bottext.Config
	policies *Policies
}

type chatNames map[string][]string

func (c chatNames) PublicNames(_ context.Context, iid string) ([]string, error) { return c[iid], nil }

func newWorld(t *testing.T) *world {
	t.Helper()
	st, err := storetest.Open(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	w := &world{t: t, st: st, set: settings.New(st.Q)}
	w.policies = New(Deps{Q: st.Q, Settings: w.set, Bot: func(context.Context) bottext.Config { return w.bot },
		Chats: chatNames{iid: {"Acme_Chat"}}, Now: func() time.Time { return start }})
	for key, v := range map[string]any{
		settings.KeyDomain: "panel.acme.dev", settings.KeyPanelPort: 443, settings.KeySubDomain: "sub.acme.dev", settings.KeyAddonsDomain: "addons.acme.dev",
		settings.KeyFormerDomains: []settings.Former{{Name: "old.acme.dev"}}, settings.KeySupportURL: "https://t.me/Acme_Help",
		tgate.KeyBot: tgapi.User{ID: 1, Username: "Acme_Bot"},
	} {
		w.save(key, v)
	}
	for _, id := range []string{iid, other} {
		sum := w.manifest("1.0.0", `, "contributes": {"bot": {"links": ["shop.acme.dev", "addons.acme.dev", "old.acme.dev", "t.me"]}}`)
		w.exec(`INSERT INTO addon_installs (iid, ref, publisher_fp, tier, protocol, version, digest, manifest_sha256, source_kind, state, created_at, updated_at)
			VALUES ($1::TEXT, 'acme/' || $1::TEXT, $2, 'community', 3, '1.0.0', 'sha256:1', $3, 'registry', 'running', 1, 1)`, id, publisherFP, sum)
		w.exec(`INSERT INTO addon_grants_v3 (iid, slot, rev, state, digest, manifest_sha256, consent_sha256, approved_at)
			VALUES ($1, 'current', 1, 'active', 'sha256:1', $2, repeat('c', 64), 1)`, id, sum)
	}
	return w
}

const publisherFP = "SHA256:PqOVfzoFnkE4HpsV5mo2LZj1EAu570Lcy7azAEQ0FqQ"

// manifest stores the signed manifest of version with more members, once, and gives its hex sha256.
func (w *world) manifest(version, more string) string {
	w.t.Helper()
	body := []byte(`{"manifest": 3, "ref": "acme/subs", "version": "` + version + `", "name": {"en": "Subs"}, "description": {"en": "Subs"},
		"publisher": {"ns": "acme", "key": "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="},
		"engines": {"addon-api": ">=3.0 <4"}, "runtime": {"type": "container", "image": "ghcr.io/acme/subs", "digest": "sha256:` + strings.Repeat("ab", 32) + `"}` + more + `}`)
	digest := sha256.Sum256(body)
	sum := hex.EncodeToString(digest[:])
	w.exec(`INSERT INTO addon_manifests (sha256, body, sig, ref, version, publisher_fp, created_at) VALUES ($1, $2, $3, 'acme/subs', $4, $5, 1)
		ON CONFLICT DO NOTHING`, sum, body, make([]byte, 64), version, publisherFP)
	return sum
}

func (w *world) save(key string, v any) {
	w.t.Helper()
	if err := settings.Set(context.Background(), w.set, key, v); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.st.DB.ExecContext(context.Background(), query, args...); err != nil {
		w.t.Fatalf("%s: %v", query, err)
	}
}

// invoice is one of by for tgID, made age ago.
func (w *world) invoice(by string, tgID int64, address string, age time.Duration) {
	w.t.Helper()
	w.exec(`WITH p AS (INSERT INTO payments (payload, provider, kind, tariff_name, tg_id, amount, currency, status, pay_url, created_at)
			VALUES ($1::TEXT, 'stars', 'package', '10 GB', $2, 1, 'XTR', 'pending', $1::TEXT, $3) RETURNING id)
		INSERT INTO addon_object_access (iid, kind, object_id, source) SELECT $4, 'payment', id::TEXT, 'own' FROM p`,
		address, tgID, start.Add(-age).Unix(), by)
}

// want asks the policy of a message of p to chat about each address.
func (w *world) want(p v3auth.Principal, chat Chat, use Use, passes bool, addresses ...string) {
	w.t.Helper()
	policy, err := w.policies.For(context.Background(), p, chat)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, raw := range addresses {
		if got := check(w.t, policy, raw, use); (got != "") != passes {
			w.t.Errorf("%s of %v to %d, %q: %q, passes want %v", use, p.Grant, chat.ID, raw, got, passes)
		}
	}
}

func TestSources(t *testing.T) {
	w := newWorld(t)

	t.Run("the panel's names and the hosts of the manifest", func(t *testing.T) {
		w.t = t
		w.want(poster, public, UseLink, true, "https://panel.acme.dev/", "https://sub.acme.dev/tg#promocodes", "https://shop.acme.dev/x",
			"https://t.me/acme_bot", "https://t.me/acme_help", "https://t.me/acme_chat/7")
		// Named in bot.links or not, neither the addons' domain nor a former one passes, nor all of t.me.
		for _, use := range []Use{UseLink, UseMedia, UsePreview} {
			w.want(holder, mine, use, false, "https://addons.acme.dev/ui/subs/", "https://old.acme.dev/x", "https://t.me/somebody", "https://a.shop.acme.dev/")
		}
		w.want(holder, mine, UseLink, false, "https://t.me/acme_chat/7") // bot:chats is not granted
		w.save(settings.KeyAddonsDomain, "shop.acme.dev")
		w.want(holder, mine, UseLink, false, "https://shop.acme.dev/x")
		w.save(settings.KeyAddonsDomain, "addons.acme.dev")
	})

	t.Run("invoices", func(t *testing.T) {
		w.t = t
		w.invoice(iid, buyer, "https://t.me/$Mine", time.Hour)
		w.invoice(iid, buyer, "https://pay.dev/old", 49*time.Hour)
		w.invoice(iid, buyer+1, "https://t.me/$Hers", time.Hour)
		w.invoice(other, buyer, "https://t.me/$Rivals", time.Hour)
		w.invoice(iid, 0, "https://pay.dev/web", time.Hour)
		w.want(poster, mine, UseLink, true, "https://t.me/$Mine")
		w.want(poster, mine, UseLink, false, "https://t.me/$Mine?x=1", "https://t.me/$mine", "https://t.me/$Hers", "https://t.me/$Rivals", "https://pay.dev/old")
		w.want(holder, public, UseLink, false, "https://t.me/$Mine", "https://pay.dev/web")
	})

	t.Run("the admin's own addresses", func(t *testing.T) {
		w.t = t
		w.bot = bottext.Config{
			Buttons: []bottext.MenuButton{{Action: "url", On: true, URL: "tg://resolve?domain=acme_news"}, {Action: "page", On: true, Text: "Ask @acme_page"},
				{Action: "url", URL: "https://off.dev/"}},
			Texts: bottext.Texts{Main: "Read https://docs.dev/start, or [here](https://docs.dev/faq). https://old.acme.dev/x https://video.dev/@acme_tube video.dev/@acme_clips"},
		}
		w.exec(`INSERT INTO tariffs (name, duration_days, description, created_at) VALUES ('Pro', 30, 'Terms: https://terms.dev/pro. Site: PRO.dev', 1)`)
		w.exec(`INSERT INTO topups (tg_id, amount, currency, status, reason, created_at) VALUES ($1, 1, 'RUB', 'rejected', 'See https://why.dev/1', 1),
			($1 + 1, 1, 'RUB', 'rejected', 'See https://why.dev/2', 1)`, buyer)
		w.save(settings.KeyBrand, "Brand.dev")
		pay := billing.DefaultConfig
		pay.Balance.Details = "Pay at https://card.dev/7"
		w.save(billing.KeyConfig, pay)
		w.want(holder, mine, UseLink, true, "tg://resolve?domain=acme_news", "@acme_page", "https://docs.dev/start", "https://docs.dev/faq", "https://terms.dev/pro",
			"pro.dev", "https://why.dev/1", "brand.dev", "https://card.dev/7")
		w.want(holder, mine, UseLink, false, "tg://resolve?domain=acme_new", "https://docs.dev/", "https://off.dev/", "https://terms.dev/other", "https://terms.dev/pro/x",
			"https://why.dev/2", "https://old.acme.dev/x", "@acme_tube", "@acme_clips", "@pro.dev", "@brand.dev/", "http://@pro.dev")
		policy, err := w.policies.For(context.Background(), holder, mine)
		if err != nil {
			t.Fatal(err)
		}
		for plain, passes := range map[string]bool{"See https://video.dev/@acme_tube": true, "video.dev/@acme_clips": true, "@acme_tube": false,
			"1.https://video.dev/@acme_tube": false, "https://shop.acme.dev/@acme_tube": false, "https://video.dev/@acme_tube @acme_clips": false,
			"см. (https://video.dev/@acme_tube)": true, "Канал:https://video.dev/@acme_tube": true, "@video.dev/@acme_clips": false, "Поддержка: @pro.dev": false,
			"a.b/(https://video.dev/@acme_tube": false, "v1.2/(https://video.dev/@acme_tube": false, "/a.b/,https://video.dev/@acme_tube": false} {
			if _, ok := sent(t, policy, tgtext.Text{Plain: plain}); ok != passes {
				t.Errorf("%q: passes %v, want %v", plain, ok, passes)
			}
		}
		w.want(poster, mine, UseLink, false, "tg://resolve?domain=acme_news", "https://docs.dev/start", "https://terms.dev/pro") // not the holder
	})

	t.Run("the hosts of the settings", func(t *testing.T) {
		w.t = t
		form := `, "settings": {"type": "object", "properties": {"shop": {"type": "string", "format": "url", "title": {"en": "Shop"}, "x-mikan-links": %t}}, "required": []}`
		w.want(holder, mine, UseLink, false, "https://mine.dev/x")
		w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1 WHERE iid = $2`, w.manifest("1.1.0", fmt.Sprintf(form, true)), iid)
		w.want(holder, mine, UseLink, false, "https://mine.dev/x", "https://shop.acme.dev/x") // not saved yet, and gone from the build
		w.exec(`INSERT INTO addon_settings_v3 (iid, rev, values, grant_rev, verified, updated_at) VALUES ($1, 1, '{"shop": "https://mine.dev/"}', 1, 'ok', 1)`, iid)
		w.want(holder, mine, UseLink, true, "https://mine.dev/x")
		w.exec(`UPDATE addon_grants_v3 SET manifest_sha256 = $1 WHERE iid = $2`, w.manifest("1.2.0", fmt.Sprintf(form, false)), iid)
		w.want(holder, mine, UseLink, false, "https://mine.dev/x")
	})

	w.t = t
	if _, err := w.policies.For(context.Background(), v3auth.Principal{IID: "gone"}, mine); !errors.Is(err, v3auth.ErrNotFound) {
		t.Fatalf("an installation that is gone: %v", err)
	}
}
