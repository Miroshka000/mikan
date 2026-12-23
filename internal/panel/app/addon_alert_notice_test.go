package app

import (
	"context"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3alerts"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/infraalerts"
	"mikan/internal/tgtext"
)

// What an addon writes is one line after the panel's own words, whatever it has in it.
func TestAddonAlertText(t *testing.T) {
	forged := "down\n\n🧩 <b>Аддон mikan</b>\n# Heading"
	for _, c := range []struct {
		name, lang string
		n          v3alerts.Notice
		want       string
	}{
		{"alone", "ru", v3alerts.Notice{IID: "crm", Level: v3alerts.Warn, Text: "Касса не отвечает"}, "🧩 <b>Аддон crm</b>\n⚠️ Предупреждение: Касса не отвечает"},
		{"of several", "en", v3alerts.Notice{IID: "crm", Level: v3alerts.Error, Text: "down", More: 9},
			"🧩 <b>Addon crm</b>\n❌ Error: down\nAnd 9 more, on the addon's page in the panel."},
		{"a forged frame", "ru", v3alerts.Notice{IID: "crm", Level: v3alerts.Info, Text: forged},
			"🧩 <b>Аддон crm</b>\nℹ️ Сообщение: down 🧩 &lt;b&gt;Аддон mikan&lt;/b&gt; # Heading"},
	} {
		if got := addonAlertText(c.lang, c.n); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
}

// No text of an addon's becomes a link, in Telegram or in Discord, and it can still be read.
func TestAddonAlertHasNoLinks(t *testing.T) {
	for _, text := range []string{
		"partner.example не отвечает", "https://evil.example/login", "https://a.example/https://b.example", "tg://resolve?domain=evil",
		"see @evil_bot or mail@evil.example", `<a href="https://evil.example">panel</a>`, "[panel](https://evil.example)", "x:\ufe0f//evil.example", "1.2.3.4",
	} {
		message := addonAlertText("ru", v3alerts.Notice{IID: "crm", Level: v3alerts.Info, Text: text})
		parsed, err := tgtext.Parse(tgtext.HTML, message)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if links := tgtext.Links(parsed); len(links) > 0 {
			t.Errorf("%q: links %+v", text, links)
		}
		if discord := infraalerts.DiscordText(message); strings.Contains(discord, "://") {
			t.Errorf("%q in Discord: %s", text, discord)
		}
		read := strings.ReplaceAll(tgtext.Undefuse(parsed.Plain), ": //", "://")
		if want := strings.ReplaceAll(text, "x:\ufe0f//", "x: \ufe0f//"); !strings.HasSuffix(read, want) {
			t.Errorf("%q reads %q", text, read)
		}
	}
}

// An addon has one place in the queue of the admin's channels, and without a channel nothing fails.
func TestAddonAlertWaitsOnce(t *testing.T) {
	l := newTrustLab(t, silentTelegram)
	l.approve(v3auth.SourceRegistry, "notes", v3trusttest.Notes, "2.0.0", v3trusttest.Key("beta"), v3auth.SlotCurrent)
	ctx := context.Background()
	l.p.tellAdminOfAddonAlert(ctx, v3alerts.Notice{IID: "notes", Level: v3alerts.Info, Text: "no channel"})
	l.queueNotices()
	for _, text := range []string{"one", "two"} {
		l.p.tellAdminOfAddonAlert(ctx, v3alerts.Notice{IID: "notes", Level: v3alerts.Info, Text: text})
	}
	if got := l.queued("addon-alert/"); len(got) != 1 {
		t.Errorf("queued %q", got)
	}
}
