package tgbot

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/model"
	"mikan/internal/textutil"
)

// reissuedPanel is the panel as the message about a new link reads it; the rest of Backend
// is not asked.
type reissuedPanel struct {
	Backend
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

	text, kb, silent := ReissuedMessage(ctx, be, log, Default("ru"), u, noon)
	if !strings.Contains(text, "«Анна &lt;b&gt; &amp; Co»") || !strings.Contains(text, link) || silent {
		t.Fatalf("built-in, ru: %q, silent %v", text, silent)
	}
	if kb == nil || len(kb.InlineKeyboard) != 1 || len(kb.InlineKeyboard[0]) != 1 {
		t.Fatalf("one button: %+v", kb)
	}
	if b := kb.InlineKeyboard[0][0]; b.Text != "🌐 Открыть страницу подписки" || b.WebApp == nil || b.WebApp.URL != "https://vpn.example.com/sub/tg" {
		t.Fatalf("the subscription page's button: %+v", b)
	}
	if text, _, _ := ReissuedMessage(ctx, be, log, Default("en"), u, noon); !strings.Contains(text, "“Анна &lt;b&gt; &amp; Co”") || !strings.Contains(text, link) {
		t.Fatalf("built-in, en: %q", text)
	}

	// The admin's own words, with their Markdown and the same variables; the button takes the
	// label of the admin's "app" button.
	cfg := Default("ru")
	cfg.Texts.Reissued = "**{brand}**: {name}, {link}"
	cfg.Buttons[5].Label = "📱 Страница"
	text, kb, _ = ReissuedMessage(ctx, be, log, cfg, u, noon)
	if want := "<b>Mikan VPN</b>: Анна &lt;b&gt; &amp; Co, https://vpn.example.com/sub/NewTokenNewTokenNewToken"; text != want {
		t.Fatalf("the admin's text: %q, want %q", text, want)
	}
	if kb == nil || kb.InlineKeyboard[0][0].Text != "📱 Страница" {
		t.Fatalf("the admin's label: %+v", kb)
	}

	// A text of the admin's without {link} still hands the link over: the message is there for it.
	cfg.Texts.Reissued = "Ссылка «{name}» обновлена"
	if text, _, _ := ReissuedMessage(ctx, be, log, cfg, u, noon); text != "Ссылка «Анна &lt;b&gt; &amp; Co» обновлена\n\n"+link {
		t.Fatalf("the admin's text without the link: %q", text)
	}

	// No Mini App, no button: switched off by the admin, or not loadable by Telegram.
	cfg.MiniApp = false
	if _, kb, _ := ReissuedMessage(ctx, be, log, cfg, u, noon); kb != nil {
		t.Fatalf("Mini App off: %+v", kb)
	}
	if _, kb, _ := ReissuedMessage(ctx, reissuedPanel{}, log, Default("ru"), u, noon); kb != nil {
		t.Fatalf("no Mini App address: %+v", kb)
	}

	// At night it comes without a sound, as the notices do, unless the admin wants the sound.
	night := time.Date(2027, 1, 15, 23, 30, 0, 0, textutil.Zone)
	if _, _, silent := ReissuedMessage(ctx, be, log, Default("ru"), u, night); !silent {
		t.Fatal("at night the message rings")
	}
	cfg = Default("ru")
	cfg.QuietNight = false
	if _, _, silent := ReissuedMessage(ctx, be, log, cfg, u, night); silent {
		t.Fatal("quiet nights off, the message is silent")
	}
}

// The built-in text is there in both languages: what the admin panel shows for an empty field
// (DefaultTexts), with the link in it and without a dash.
func TestReissuedTexts(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		s := DefaultTexts(lang).Reissued
		if s == "" || !strings.Contains(s, "{link}") || !strings.Contains(s, "{name}") || strings.ContainsAny(s, "—–") {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if DefaultTexts("ru").Reissued == DefaultTexts("en").Reissued {
		t.Error("one text for both languages")
	}
}

// The admin's text of the new link is held to the length of the other texts.
func TestReissuedTextLength(t *testing.T) {
	cfg := Default("ru")
	cfg.Texts.Reissued = strings.Repeat("я", maxText)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("%d characters: %v", maxText, err)
	}
	cfg.Texts.Reissued += "я"
	if err := cfg.Validate(); !errors.Is(err, ErrText) {
		t.Fatalf("%d characters: %v", maxText+1, err)
	}
}
