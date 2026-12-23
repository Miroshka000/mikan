package app

import (
	"context"
	"fmt"
	"strings"

	"mikan/internal/panel/addons/v3alerts"
	"mikan/internal/textutil"
	"mikan/internal/tgtext"
)

// addonAlerts wires what addons tell the admin (spec §8.8) to the channels of the panel's alerts.
func (w *wiring) addonAlerts() {
	alerts := v3alerts.New(v3alerts.Options{Store: w.st, Tell: w.p.tellAdminOfAddonAlert, Log: w.o.Log, Now: w.o.Now})
	w.deps.AddonAlerts = alerts
	if w.o.AddonsV3 {
		w.p.addonV3Workers = append(w.p.addonV3Workers, alerts.Run)
	}
}

// tellAdminOfAddonAlert passes an addon's alert on to the admin's alert channels. While one of the
// addon still waits there, as Telegram does not answer, the next stays in the panel alone: an addon
// has one place in the queue, and cannot push the panel's own alerts out of it.
func (p *Panel) tellAdminOfAddonAlert(ctx context.Context, n v3alerts.Notice) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	p.Alerts.Notify(ctx, "addon-alert/"+n.IID, addonAlertText(p.Gateway.Lang(ctx), n))
}

// addonAlertWords are the notice's in one language.
type addonAlertWords struct {
	title  string
	levels map[v3alerts.Level]string
	more   string
}

var (
	addonAlertRu = addonAlertWords{
		title:  "🧩 <b>Аддон %s</b>",
		levels: map[v3alerts.Level]string{v3alerts.Info: "ℹ️ Сообщение", v3alerts.Warn: "⚠️ Предупреждение", v3alerts.Error: "❌ Ошибка"},
		more:   "И ещё %d — на странице аддона в панели.",
	}
	addonAlertEn = addonAlertWords{
		title:  "🧩 <b>Addon %s</b>",
		levels: map[v3alerts.Level]string{v3alerts.Info: "ℹ️ Message", v3alerts.Warn: "⚠️ Warning", v3alerts.Error: "❌ Error"},
		more:   "And %d more, on the addon's page in the panel.",
	}
)

// addonAlertText is the message in Telegram HTML. The addon's words are on one line, after the panel's
// own: no line of theirs can pass for the frame, nor begin like a heading of Discord's.
func addonAlertText(lang string, n v3alerts.Notice) string {
	w := textutil.ByLang(lang, addonAlertRu, addonAlertEn)
	lines := []string{fmt.Sprintf(w.title, unlinked(n.IID)), w.levels[n.Level] + ": " + unlinked(n.Text)}
	if n.More > 0 {
		lines = append(lines, fmt.Sprintf(w.more, n.More))
	}
	return strings.Join(lines, "\n")
}

// unlinked is a text of an addon's on one line, escaped, that no messenger makes a link of: a space
// parts a scheme from its address, and the rest is defused (tgtext.Defuse).
func unlinked(s string) string {
	t := tgtext.Text{Plain: tgtext.Clean(strings.Join(strings.Fields(s), " "))}
	for {
		links := tgtext.Links(t)
		var at []tgtext.Replacement
		for _, l := range links {
			if l.Kind == tgtext.LinkScheme {
				colon := l.Start + strings.IndexByte(l.URL, ':') + 1
				at = append(at, tgtext.Replacement{Start: colon, End: colon, With: " "})
			}
		}
		if len(at) == 0 {
			break
		}
		t = t.Splice(at) // an address in the path of another shows only now
	}
	return tgtext.Defuse(t, func(tgtext.Link) bool { return false }).HTML()
}
