package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
)

// The notice says what the host did, with which addon, why and what is left to do, in the bot's
// language. What came from the host is text in it, never markup.
func TestAddonHostText(t *testing.T) {
	failed := v3host.Notice{Kind: v3host.NoticeUpdateFailed, IID: "subs", Version: "1.5.0", Back: "1.4.0",
		Failure: v3auth.StartFailure{Version: "1.5.0", Code: v3host.CodeNoHandshake, Error: "no handshake in <60 s>, twice"}}
	alone := failed
	alone.Back, alone.Failure = "", v3auth.StartFailure{Version: "1.5.0", Code: "addon_revoked"}
	crashed := v3host.Notice{Kind: v3host.NoticeCrashloop, IID: "subs", Version: "1.5.0", Back: "1.4.0"}
	unknown := failed
	unknown.Failure = v3auth.StartFailure{Code: "moon<phase>"}
	again := v3host.Notice{Kind: v3host.NoticeStartFailed, IID: "subs", Version: "1.4.0",
		Failure: v3auth.StartFailure{Version: "1.4.0", Code: v3host.CodeNoHandshake, Error: "no handshake in 60 s, twice"}}
	lost := v3host.Notice{Kind: v3host.NoticeIsolationLost, Failure: v3auth.StartFailure{Error: "nft: <no>"}, Of: "5"}
	for _, c := range []struct {
		name, lang string
		notice     v3host.Notice
		want       string
	}{
		{"a stop on the server", "ru", v3host.Notice{Kind: v3host.NoticeStop, IID: "subs"}, "⏹ <b>Аддон остановлен на сервере</b>\nАддон: subs\n" +
			"Его остановили командой mikan addon stop. Права аддона приостановлены, данные целы.\nВернуть его можно на странице аддона."},
		{"a stop on the server", "en", v3host.Notice{Kind: v3host.NoticeStop, IID: "subs"}, "⏹ <b>An addon was stopped on the server</b>\nAddon: subs\n" +
			"It was stopped by mikan addon stop. Its permissions are suspended, its data are intact.\nIt can be resumed on its page."},
		{"a crashloop", "ru", v3host.Notice{Kind: v3host.NoticeCrashloop, IID: "subs", Version: "1.4.0"}, "🔁 <b>Аддон постоянно падает и остановлен</b>\n" +
			"Аддон: subs, версия 1.4.0\nКонтейнер перезапустился 5 раз за 10 минут, и сервер его остановил. Права и данные целы.\n" +
			"Посмотрите журнал контейнера. Запустить аддон снова можно на его странице."},
		{"a crashloop", "en", v3host.Notice{Kind: v3host.NoticeCrashloop, IID: "subs", Version: "1.4.0"}, "🔁 <b>An addon keeps crashing and is stopped</b>\n" +
			"Addon: subs, version 1.4.0\nIts container restarted 5 times in 10 minutes, and the server stopped it. Its permissions and data are intact.\n" +
			"Look at the log of the container. The addon can be started again on its page."},
		{"a crashloop of an update", "ru", crashed, "🔁 <b>Аддон постоянно падает и остановлен</b>\n" +
			"Аддон: subs, версия 1.5.0\nКонтейнер перезапустился 5 раз за 10 минут, и сервер его остановил. Права и данные целы.\n" +
			"Посмотрите журнал контейнера. Запустить аддон снова можно на его странице.\n" +
			"Это было обновление, оно отменено: при запуске поднимется прежняя версия, 1.4.0."},
		{"a crashloop of an update", "en", crashed, "🔁 <b>An addon keeps crashing and is stopped</b>\n" +
			"Addon: subs, version 1.5.0\nIts container restarted 5 times in 10 minutes, and the server stopped it. Its permissions and data are intact.\n" +
			"Look at the log of the container. The addon can be started again on its page.\n" +
			"It was an update, and it is given up: a start runs the version before, 1.4.0."},
		{"a failed update", "ru", failed, "⚠️ <b>Обновление аддона не запустилось</b>\nАддон: subs, версия 1.5.0\n" +
			"Причина: Сборка запустилась, но рукопожатия не было за отведённое время.\nСообщение сервера: <code>no handshake in &lt;60 s&gt;, twice</code>\n" +
			"Сервер возвращает прежнюю версию: 1.4.0."},
		{"a failed update", "en", failed, "⚠️ <b>An addon's update did not start</b>\nAddon: subs, version 1.5.0\n" +
			"Reason: The build started and did not shake hands in time.\nThe server says: <code>no handshake in &lt;60 s&gt;, twice</code>\n" +
			"The server goes back to the version before: 1.4.0."},
		{"one with nothing to go back to", "ru", alone, "⚠️ <b>Обновление аддона не запустилось</b>\nАддон: subs, версия 1.5.0\n" +
			"Причина: Версия или аддон отозваны.\nПрежняя версия тоже не работает: аддон остановлен или приостановлен."},
		{"an addon that did not start again", "ru", again, "⚠️ <b>Аддон не запустился снова и остановлен</b>\nАддон: subs, версия 1.4.0\n" +
			"Причина: Сборка запустилась, но рукопожатия не было за отведённое время.\nСообщение сервера: <code>no handshake in 60 s, twice</code>\n" +
			"Права и данные целы. Запустить аддон снова можно на его странице."},
		{"an addon that did not start again", "en", again, "⚠️ <b>An addon did not start again and is stopped</b>\nAddon: subs, version 1.4.0\n" +
			"Reason: The build started and did not shake hands in time.\nThe server says: <code>no handshake in 60 s, twice</code>\n" +
			"Its permissions and data are intact. The addon can be started again on its page."},
		{"a bridge without its tables", "ru", lost, "⛔ <b>Сеть аддонов не изолирована, аддоны остановлены</b>\n" +
			"На сервере пропали правила nftables, которые отделяют аддоны друг от друга и от сервера, и вернуть их не удалось. " +
			"Сервер остановил все контейнеры аддонов. Права и данные целы.\nСообщение сервера: <code>nft: &lt;no&gt;</code>\n" +
			"Что не так с nftables, покажет mikan doctor на сервере. Когда правила вернутся, аддоны запустятся сами."},
		{"a bridge whose tables are back", "en", v3host.Notice{Kind: v3host.NoticeIsolationBack, Of: "9"},
			"✅ <b>The addons' network is isolated again</b>\nThe nftables rules are in place, and the server starts the stopped addons again."},
		{"a reason of a newer host", "ru", unknown, "⚠️ <b>Обновление аддона не запустилось</b>\nАддон: subs, версия 1.5.0\n" +
			"Причина: moon&lt;phase&gt;.\nСервер возвращает прежнюю версию: 1.4.0."},
	} {
		if got := addonHostText(c.lang, c.notice); got != c.want {
			t.Errorf("%s, %s:\n%s\nwant\n%s", c.name, c.lang, got, c.want)
		}
	}
}

// A stop on the server reaches the admin through the alerts' queue once: the mark stays there, and the
// panel says no more of it once it starts over.
func TestStopOnTheServerIsToldOnce(t *testing.T) {
	a := newHostedAddon(t, true)
	// Telegram does not answer: the notices wait in the alerts' queue, where the test reads them.
	a.options.TelegramAPI = "http://127.0.0.1:1"
	ctx := context.Background()
	for k, v := range map[string]any{tgate.KeyToken: "123:abc", tgate.KeyEnabled: true, tgate.KeyInfraAdminChat: int64(777)} {
		if err := settings.Set(ctx, a.p.Settings, k, v); err != nil {
			t.Fatal(err)
		}
	}
	// queued are the keys of the notices of what the host did, among those the panel has queued.
	queued := func() []string {
		t.Helper()
		raw, err := a.st.Q.GetInfrastructureAlertState(ctx, "monitor")
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			t.Fatal(err)
		}
		var queue struct {
			Pending []struct{ Key string } `json:"pending"`
		}
		if err := json.Unmarshal([]byte(raw), &queue); err != nil {
			t.Fatal(err)
		}
		var keys []string
		for _, d := range queue.Pending {
			if strings.HasPrefix(d.Key, "notice/addon-host/") {
				keys = append(keys, d.Key)
			}
		}
		return keys
	}
	a.says(v3host.StopsFile, `{"format": 1, "stops": {"own-bot": {"id": "m", "by": "cli", "at": 1, "nft": false, "container": false}}}`)
	for _, want := range [][]string{{"notice/addon-host/own-bot/stop/m"}, nil} {
		if _, err := a.st.DB.ExecContext(ctx, `DELETE FROM infrastructure_alert_state`); err != nil {
			t.Fatal(err)
		}
		a.restart()
		running, stop := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			runAll(running, a.p.addonV3Workers...)
		}()
		for deadline := time.Now().Add(20 * time.Second); !slices.Equal(queued(), want) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		}
		time.Sleep(500 * time.Millisecond)
		stop()
		<-stopped
		if got := queued(); !slices.Equal(got, want) {
			t.Errorf("the queue holds %q, want %q", got, want)
		}
	}
}
