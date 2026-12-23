package botpanel

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikan/internal/bottext"
	"mikan/internal/panel/model"
	"mikan/internal/panel/tgbot"
	"mikan/internal/textutil"
	"mikan/internal/tgtext"
)

// reissuedPanel is the panel as the message about a new link reads it; the rest of Backend
// is not asked.
type reissuedPanel struct {
	tgbot.Backend
	miniApp string
}

func (reissuedPanel) Brand(context.Context) string { return "Mikan VPN" }

func (reissuedPanel) SubURL(_ context.Context, u model.User) string {
	return "https://vpn.example.com/sub/" + u.SubToken
}

func (p reissuedPanel) MiniAppURL(context.Context) string { return p.miniApp }

func (reissuedPanel) GrantsLeft(context.Context, int64, time.Time) (model.GrantsLeft, error) {
	return model.GrantsLeft{}, nil
}

func (reissuedPanel) DeviceCount(context.Context, int64) (int64, error) { return 0, nil }

// The admin's new link reaches the subscriber as a notice: the admin's text or the built-in
// one, the name as text whatever it holds, the new link to copy, and the subscription page a
// tap away while the bot shows the Mini App.
func TestReissuedMessage(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	u := model.User{ID: 7, Name: "Анна <b> & Co", SubToken: "NewTokenNewTokenNewToken", Status: "active"}
	noon := time.Date(2027, 1, 15, 12, 0, 0, 0, textutil.Zone)
	be := reissuedPanel{miniApp: "https://vpn.example.com/sub/tg"}
	const link = "<code>https://vpn.example.com/sub/NewTokenNewTokenNewToken</code>"

	text, kb, silent := reissuedMessage(ctx, be, log, bottext.Default("ru"), u, noon)
	if !strings.Contains(text, "«Анна &lt;b&gt; &amp; Co»") || !strings.Contains(text, link) || silent {
		t.Fatalf("built-in, ru: %q, silent %v", text, silent)
	}
	if kb == nil || len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 1 {
		t.Fatalf("one button: %+v", kb)
	}
	if b := kb.InlineKeyboard[0][0]; b.Text != "🌐 Открыть страницу подписки" || b.WebApp == nil || b.WebApp.URL != "https://vpn.example.com/sub/tg" {
		t.Fatalf("the subscription page's button: %+v", b)
	}
	if text, _, _ := reissuedMessage(ctx, be, log, bottext.Default("en"), u, noon); !strings.Contains(text, "“Анна &lt;b&gt; &amp; Co”") || !strings.Contains(text, link) {
		t.Fatalf("built-in, en: %q", text)
	}

	// The admin's own words, with their Markdown and the same variables; the button takes the
	// label of the admin's "app" button.
	cfg := bottext.Default("ru")
	cfg.Texts.Reissued = "**{brand}**: {name}, {link}"
	cfg.Buttons[5].Label = "📱 Страница"
	text, kb, _ = reissuedMessage(ctx, be, log, cfg, u, noon)
	if want := "<b>Mikan VPN</b>: Анна &lt;b&gt; &amp; Co, https://vpn.example.com/sub/NewTokenNewTokenNewToken"; text != want {
		t.Fatalf("the admin's text: %q, want %q", text, want)
	}
	if kb == nil || kb.InlineKeyboard[0][0].Text != "📱 Страница" {
		t.Fatalf("the admin's label: %+v", kb)
	}

	// A text of the admin's without {link} still hands the link over: the message is there for it.
	cfg.Texts.Reissued = "Ссылка «{name}» обновлена"
	if text, _, _ := reissuedMessage(ctx, be, log, cfg, u, noon); text != "Ссылка «Анна &lt;b&gt; &amp; Co» обновлена\n\n"+link {
		t.Fatalf("the admin's text without the link: %q", text)
	}

	// No Mini App, no button: switched off by the admin, or not loadable by Telegram.
	cfg.MiniApp = false
	if _, kb, _ := reissuedMessage(ctx, be, log, cfg, u, noon); kb != nil {
		t.Fatalf("Mini App off: %+v", kb)
	}
	if _, kb, _ := reissuedMessage(ctx, reissuedPanel{}, log, bottext.Default("ru"), u, noon); kb != nil {
		t.Fatalf("no Mini App address: %+v", kb)
	}

	// At night it comes without a sound, as the notices do, unless the admin wants the sound.
	night := time.Date(2027, 1, 15, 23, 30, 0, 0, textutil.Zone)
	if _, _, silent := reissuedMessage(ctx, be, log, bottext.Default("ru"), u, night); !silent {
		t.Fatal("at night the message rings")
	}
	cfg = bottext.Default("ru")
	cfg.QuietNight = false
	if _, _, silent := reissuedMessage(ctx, be, log, cfg, u, night); silent {
		t.Fatal("quiet nights off, the message is silent")
	}
}

// An addon may have given the subscription its name, so no name puts a link into a message of the
// panel's own: the only address is that of the subscription.
func TestNameIsNoLink(t *testing.T) {
	ctx, log := context.Background(), slog.New(slog.DiscardHandler)
	noon := time.Date(2027, 1, 15, 12, 0, 0, 0, textutil.Zone)
	cfg := bottext.Default("en")
	cfg.Texts.Reissued = "**{name}** has a new link: {link}"
	for _, name := range []string{"evil.com", "@evil_bot", "https://evil.com/login", "tg://resolve?domain=evil_bot"} {
		u := model.User{ID: 7, Name: name, SubToken: "NewTokenNewTokenNewToken", Status: "active"}
		for kind, words := range map[string]linkWords{"a new link": reissuedMessage, "the link": linkMessage} {
			text, _, _ := words(ctx, reissuedPanel{}, log, cfg, u, noon)
			parsed, err := tgtext.Parse(tgtext.HTML, text)
			if err != nil {
				t.Fatalf("%s, %s: %v: %q", kind, name, err, text)
			}
			for _, l := range tgtext.Links(parsed) {
				if !strings.HasPrefix(l.URL, "https://vpn.example.com/sub/") {
					t.Errorf("%s, %s: a link to %s in %q", kind, name, l.URL, text)
				}
			}
		}
	}
}
