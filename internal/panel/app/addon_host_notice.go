package app

import (
	"context"
	"fmt"
	"html"
	"strings"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/textutil"
)

// tellAdminOfAddonHost tells the admin, in the chat connected for the panel's alerts, what the host of
// addons v3 did with an addon, or with all of them, by itself (spec §4.9, §11.5, §12.4). Queuing waits for the alerts' round,
// which may be asking the nodes, and the next stop is not to wait for it.
func (p *Panel) tellAdminOfAddonHost(ctx context.Context, n v3host.Notice) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	text := addonHostText(p.Gateway.Lang(ctx), n)
	key, alerts := "addon-host/"+n.IID+"/"+string(n.Kind)+"/"+n.Of, p.Alerts
	ctx = context.WithoutCancel(ctx)
	p.Gateway.Go(func() { alerts.Notify(ctx, key, text) })
}

// addonHostWords are the notices' in one language, each a title, what happened and what it means.
type addonHostWords struct {
	addon, version string // the addon, and the version after it
	stop, stopped  string
	crashloop      string
	crashed        string // the restarts and the minutes
	givenUp        string // the version a start runs in place of the update that crashed
	updateFailed   string
	why, hostSaid  string
	back, nothing  string // the version the server goes back to, or that none runs
	startFailed    string
	startAgain     string
	movedFailed    string
	movedTried     string // how often the panel tried
	isolationLost  string
	allStopped     string
	comeBack       string
	isolationBack  string
	allStart       string
}

var (
	addonHostRu = addonHostWords{
		addon: "Аддон: %s", version: ", версия %s",
		stop: "⏹ <b>Аддон остановлен на сервере</b>",
		stopped: "Его остановили командой mikan addon stop. Права аддона приостановлены, данные целы.\n" +
			"Вернуть его можно на странице аддона.",
		crashloop: "🔁 <b>Аддон постоянно падает и остановлен</b>",
		crashed: "Контейнер перезапустился %d раз за %d минут, и сервер его остановил. Права и данные целы.\n" +
			"Посмотрите журнал контейнера. Запустить аддон снова можно на его странице.",
		givenUp:      "Это было обновление, оно отменено: при запуске поднимется прежняя версия, %s.",
		updateFailed: "⚠️ <b>Обновление аддона не запустилось</b>",
		why:          "Причина: %s.", hostSaid: "Сообщение сервера: <code>%s</code>",
		back: "Сервер возвращает прежнюю версию: %s.", nothing: "Прежняя версия тоже не работает: аддон остановлен или приостановлен.",
		startFailed:   "⚠️ <b>Аддон не запустился снова и остановлен</b>",
		startAgain:    "Права и данные целы. Запустить аддон снова можно на его странице.",
		movedFailed:   "⚠️ <b>Аддон перешёл на v3, но не запускается</b>",
		movedTried:    "Панель сама запускала его ещё раз, попыток: %d. Больше она пробовать не будет.",
		isolationLost: "⛔ <b>Сеть аддонов не изолирована, аддоны остановлены</b>",
		allStopped: "На сервере пропали правила nftables, которые отделяют аддоны друг от друга и от сервера, и вернуть их не удалось. " +
			"Сервер остановил все контейнеры аддонов. Права и данные целы.",
		comeBack:      "Что не так с nftables, покажет mikan doctor на сервере. Когда правила вернутся, аддоны запустятся сами.",
		isolationBack: "✅ <b>Сеть аддонов снова изолирована</b>",
		allStart:      "Правила nftables на месте, сервер снова запускает остановленные аддоны.",
	}
	addonHostEn = addonHostWords{
		addon: "Addon: %s", version: ", version %s",
		stop: "⏹ <b>An addon was stopped on the server</b>",
		stopped: "It was stopped by mikan addon stop. Its permissions are suspended, its data are intact.\n" +
			"It can be resumed on its page.",
		crashloop: "🔁 <b>An addon keeps crashing and is stopped</b>",
		crashed: "Its container restarted %d times in %d minutes, and the server stopped it. Its permissions and data are intact.\n" +
			"Look at the log of the container. The addon can be started again on its page.",
		givenUp:      "It was an update, and it is given up: a start runs the version before, %s.",
		updateFailed: "⚠️ <b>An addon's update did not start</b>",
		why:          "Reason: %s.", hostSaid: "The server says: <code>%s</code>",
		back: "The server goes back to the version before: %s.", nothing: "The version before does not run either: the addon is stopped or suspended.",
		startFailed:   "⚠️ <b>An addon did not start again and is stopped</b>",
		startAgain:    "Its permissions and data are intact. The addon can be started again on its page.",
		movedFailed:   "⚠️ <b>An addon went over to v3 but does not start</b>",
		movedTried:    "The panel started it again by itself, attempts: %d. It will not try any more.",
		isolationLost: "⛔ <b>The addons' network is not isolated, and the addons are stopped</b>",
		allStopped: "The nftables rules that keep the addons apart from each other and from the server are gone, and the server could not put them back. " +
			"It has stopped every addon's container. Their permissions and data are intact.",
		comeBack:      "mikan doctor on the server shows what is wrong with nftables. Once the rules are back, the addons start by themselves.",
		isolationBack: "✅ <b>The addons' network is isolated again</b>",
		allStart:      "The nftables rules are in place, and the server starts the stopped addons again.",
	}
)

// addonHostText is the message in Telegram HTML. What the host says beside its code is a line of its
// own, for a reason the panel has no words for as well.
func addonHostText(lang string, n v3host.Notice) string {
	w := textutil.ByLang(lang, addonHostRu, addonHostEn)
	addon := w.named(n.IID, n.Version)
	var lines []string
	switch n.Kind {
	case v3host.NoticeStop:
		lines = []string{w.stop, addon, w.stopped}
	case v3host.NoticeCrashloop:
		lines = []string{w.crashloop, addon, fmt.Sprintf(w.crashed, v3host.CrashloopRestarts, int(v3host.HealthWindow.Minutes()))}
		if n.Back != "" {
			lines = append(lines, fmt.Sprintf(w.givenUp, html.EscapeString(n.Back)))
		}
	case v3host.NoticeUpdateFailed:
		after := w.nothing
		if n.Back != "" {
			after = fmt.Sprintf(w.back, html.EscapeString(n.Back))
		}
		lines = append(append([]string{w.updateFailed, addon}, w.reasons(lang, n.Failure)...), after)
	case v3host.NoticeStartFailed:
		lines = append(append([]string{w.startFailed, addon}, w.reasons(lang, n.Failure)...), w.startAgain)
	case v3host.NoticeIsolationLost:
		lines = append(append([]string{w.isolationLost, w.allStopped}, w.reasons(lang, n.Failure)...), w.comeBack)
	case v3host.NoticeIsolationBack:
		lines = []string{w.isolationBack, w.allStart}
	}
	return strings.Join(lines, "\n")
}

// named is the line of a notice that names the addon, with its version if that is known.
func (w addonHostWords) named(iid, version string) string {
	addon := fmt.Sprintf(w.addon, html.EscapeString(iid))
	if version != "" {
		addon += fmt.Sprintf(w.version, html.EscapeString(version))
	}
	return addon
}

// reasons are the lines of a notice that say why a build, or a table, did not come up.
func (w addonHostWords) reasons(lang string, failure v3auth.StartFailure) []string {
	var lines []string
	if why := outcomeText(lang, failure.Code); why != "" {
		lines = append(lines, fmt.Sprintf(w.why, html.EscapeString(why)))
	}
	if failure.Error != "" {
		lines = append(lines, fmt.Sprintf(w.hostSaid, html.EscapeString(failure.Error)))
	}
	return lines
}

// outcomeText says in words why the host did not bring up a build, by its own code or one of the chain
// of trust (spec.Errors). The code itself stands for one the panel does not know.
func outcomeText(lang, code string) string {
	text, own := v3host.CodeTexts[code]
	if !own {
		text = spec.Errors[code].Text
	}
	if text == (spec.Text{}) {
		return code
	}
	return textutil.Lang(lang).Pick(text.Ru, text.En)
}
