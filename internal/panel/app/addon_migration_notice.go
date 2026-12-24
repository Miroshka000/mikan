package app

import (
	"context"
	"fmt"
	"html"
	"maps"
	"slices"
	"strings"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/textutil"
)

// tellAdminOfAddonMove tells the admin, in the chat connected for the panel's alerts, what became of the
// addons of v1 and v2, once a run of the move (spec §16.5). Queuing waits for the alerts' round, and the move
// is not to wait for it.
func (p *Panel) tellAdminOfAddonMove(ctx context.Context, t v3migrate.Told) {
	p.tellAdminOfMove(ctx, t.Run, func(lang string) string { return addonMoveText(lang, t) })
}

// tellAdminOfAddonsWaiting tells the admin that the addons of v1 and v2 do not work, as the host does not
// give the plan of the move.
func (p *Panel) tellAdminOfAddonsWaiting(ctx context.Context) {
	p.tellAdminOfMove(ctx, "waiting", addonsWaitingText)
}

func (p *Panel) tellAdminOfMove(ctx context.Context, of string, text func(lang string) string) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	message, alerts := text(p.Gateway.Lang(ctx)), p.Alerts
	ctx = context.WithoutCancel(ctx)
	p.Gateway.Go(func() { alerts.Notify(ctx, "addon-move/"+of, message) })
}

// addonMoveWords are the notice's in one language.
type addonMoveWords struct {
	title                   string
	moved, waiting, stopped string // the addons
	failed, why             string // the heading, and an addon with its reason
	tried                   string
	more                    string // the addons past the list
	keys                    string // how many
}

var (
	addonMoveRu = addonMoveWords{
		title:   "🔄 <b>Панель перевела аддоны на v3</b>",
		moved:   "Перешли с правами, настройками и данными: %s.",
		waiting: "Ждут вашего согласия на права, до этого не работают: %s. Окно согласия открывается на странице аддона.",
		stopped: "Остановлены: %s. Данные целы, для работы нужны версии v3.",
		failed:  "Не перешли, данные целы:", why: "• %s: %s",
		tried: "Панель попробует снова сама.",
		more:  " и ещё %d",
		keys:  "В данных аддонов найдены действующие ключи API панели: %d. Отзовите их или оставьте в итоге обновления, в настройках панели.",
	}
	addonMoveEn = addonMoveWords{
		title:   "🔄 <b>The panel has moved the addons to v3</b>",
		moved:   "Moved with their permissions, settings and data: %s.",
		waiting: "Wait for your consent to their permissions and do not work before it: %s. The consent window opens on the addon's page.",
		stopped: "Stopped: %s. Their data are intact; to work they need versions of v3.",
		failed:  "Not moved, their data are intact:", why: "• %s: %s",
		tried: "The panel will try again by itself.",
		more:  " and %d more",
		keys:  "Live API keys of the panel were found in the addons' data: %d. Revoke or keep them in the summary of the update, in the panel's settings.",
	}
)

// addonMoveText is the message in Telegram HTML.
func addonMoveText(lang string, t v3migrate.Told) string {
	w := textutil.ByLang(lang, addonMoveRu, addonMoveEn)
	lines := []string{w.title}
	for _, part := range []struct {
		text string
		iids []string
	}{{w.moved, t.Moved}, {w.waiting, t.Waiting}, {w.stopped, t.Stopped}} {
		if len(part.iids) > 0 {
			lines = append(lines, fmt.Sprintf(part.text, addonList(part.iids, w.more)))
		}
	}
	if len(t.Failed) > 0 {
		lines = append(lines, w.failed)
		iids := slices.Sorted(maps.Keys(t.Failed))
		for _, iid := range iids[:min(len(iids), addonsInNotice)] {
			lines = append(lines, fmt.Sprintf(w.why, html.EscapeString(iid), html.EscapeString(addonMoveReason(lang, t.Failed[iid]))))
		}
		lines = append(lines, w.tried)
	}
	if t.Keys > 0 {
		lines = append(lines, fmt.Sprintf(w.keys, t.Keys))
	}
	return strings.Join(lines, "\n")
}

// addonMoveReason says in words why an addon did not go over.
func addonMoveReason(lang, code string) string {
	text, own := v3migrate.CodeTexts[code]
	if !own {
		return outcomeText(lang, code)
	}
	return textutil.Lang(lang).Pick(text.Ru, text.En)
}

func addonsWaitingText(lang string) string {
	text := spec.Text{
		Ru: "⏳ <b>Прежние аддоны ждут перехода на v3 и не работают</b>\n" +
			"Панель попросила сервер подготовить переход и не получила плана, который можно выполнить. Способы оплаты и бот на аддонах до перехода выключены, данные целы.\n" +
			"Выполните на сервере <code>mikan update</code>.",
		En: "⏳ <b>The addons of before v3 wait to be moved and do not work</b>\n" +
			"The panel asked the server to prepare the move and has no plan it can carry out. The payment methods and the bot that are addons are off until then, their data are intact.\n" +
			"Run <code>mikan update</code> on the server.",
	}
	return textutil.Lang(lang).Pick(text.Ru, text.En)
}
