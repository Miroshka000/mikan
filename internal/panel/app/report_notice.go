package app

import (
	"context"
	"html"
	"strconv"
	"strings"

	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

// reportExcerpt is how many letters of the subscriber's first line the notice shows.
const reportExcerpt = 200

// tellAdminOfReport tells the admin, in the chat connected for the panel's alerts, that mikan's
// own app sent a problem report of u's subscription (subsrc.Handler.SetReportNotice): whose, the
// app and the first line of the words, never the logs. The alerts' queue takes it (Notify) under
// the subscription's key, so one notice of a subscription waits at a time. Queuing waits for the
// alerts' round, which may be asking the nodes: it goes on without the app's request.
func (p *Panel) tellAdminOfReport(ctx context.Context, u db.User, r db.AppReport) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	on, err := p.Settings.On(ctx, settings.AppReportNotify)
	if err != nil {
		p.log.Warn("problem report: the switch of its notice was not read", "user", u.ID, "err", err)
		return
	}
	if !on {
		return
	}
	name := u.Name
	if name == "" {
		name = "#" + strconv.FormatInt(u.ID, 10)
	}
	text := reportNoticeText(p.Gateway.Lang(ctx), name, r.App, r.Text)
	key, alerts := "report/"+strconv.FormatInt(u.ID, 10), p.Alerts
	ctx = context.WithoutCancel(ctx)
	// What waits holds the message alone, not the report with its logs.
	p.Gateway.Go(func() { alerts.Notify(ctx, key, text) })
}

// reportNoticeText is the message in Telegram HTML: whose subscription, the app, the first line
// of the words (reportExcerpt letters at most) and where the admin reads the report, by the
// names the admin's menu gives the places (Clients, the client's card, Problem reports).
func reportNoticeText(lang, name, app, text string) string {
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if cut := textutil.ClipRunes(line, reportExcerpt); cut != line {
		line = cut + "…"
	}
	name = html.EscapeString(name)
	about := name + " · " + html.EscapeString(app)
	if line != "" {
		about += "\n" + html.EscapeString(line)
	}
	if textutil.Lang(lang).En() {
		return "🆘 <b>Problem report</b>\n" + about + "\nRead it: Clients, " + name + ", Problem reports."
	}
	return "🆘 <b>Сообщение о проблеме</b>\n" + about + "\nПрочитать: Клиенты, " + name + ", Сообщения о проблемах."
}
