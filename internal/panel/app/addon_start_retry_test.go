package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3host"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

// movedAddon is own-bot as an addon that went over to v3 with its grant and has not come up, in a panel
// whose workers run.
type movedAddon struct {
	*hostedAddon
	retry *addonStartRetry
}

func newMovedAddon(t *testing.T) *movedAddon {
	t.Helper()
	a := &movedAddon{hostedAddon: newHostedAddon(t, true)}
	a.exec(`INSERT INTO addon_migration_runs (id, release, basis, ack, holder, started_at, adopted_at, finished_at)
		VALUES (repeat('a', 32), '3.0.0', 'update', 'none', 'keep', 1, 1, 1)`)
	a.exec(`INSERT INTO addon_migrations (iid, run_id, outcome, protocol, at) VALUES ('own-bot', repeat('a', 32), 'moved', 2, 1)`)
	a.exec(`UPDATE addon_grants_v3 SET approval = 'migrated'`)
	a.exec(`INSERT INTO addon_runtime (iid) VALUES ('own-bot')`)
	// Telegram does not answer: the notices wait in the alerts' queue, where the test reads them.
	a.options.TelegramAPI = "http://127.0.0.1:1"
	for k, v := range map[string]any{tgate.KeyToken: "123:abc", tgate.KeyEnabled: true, tgate.KeyInfraAdminChat: int64(777)} {
		if err := settings.Set(context.Background(), a.p.Settings, k, v); err != nil {
			t.Fatal(err)
		}
	}
	a.fails()
	a.run()
	return a
}

func (a *movedAddon) exec(q string, args ...any) {
	a.t.Helper()
	if _, err := a.st.DB.ExecContext(context.Background(), q, args...); err != nil {
		a.t.Fatal(err)
	}
}

// run is a panel started on the server, until the test ends: the move is behind it.
func (a *movedAddon) run() {
	a.t.Helper()
	a.restart()
	a.retry = newAddonStartRetry(a.p)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		runAll(ctx, a.p.addonV3Workers...)
	}()
	a.t.Cleanup(func() {
		cancel()
		<-stopped
	})
	ready := func() bool {
		_, err := os.Stat(a.wantFile())
		return err == nil && !a.p.addonsMoving()
	}
	for deadline := time.Now().Add(20 * time.Second); !ready(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			a.t.Fatal("the move does not end")
		}
	}
}

func (a *movedAddon) wantFile() string {
	return filepath.Join(a.dir, filepath.FromSlash(v3host.WantFile))
}

// fails is the host giving the start up, as v3store.Grants.StartFailed takes it in.
func (a *movedAddon) fails() {
	a.t.Helper()
	a.exec(`UPDATE addon_installs SET state = 'stopped', state_reason = 'start_failed'`)
	a.exec(`UPDATE addon_runtime SET failed_version = '1.0.0', failed_code = 'no_handshake', failed_at = $1`, a.clock().Unix())
}

// starts is how often the panel started the addon since the test began.
func (a *movedAddon) starts() (n int) {
	a.t.Helper()
	if err := a.st.DB.QueryRow(`SELECT count(*) FROM audit_log WHERE action = 'addon.started' AND target_id = 'own-bot'`).Scan(&n); err != nil {
		a.t.Fatal(err)
	}
	return n
}

func (a *movedAddon) wantStarts(when string, n int) {
	a.t.Helper()
	a.retry.round(context.Background())
	if got := a.starts(); got != n {
		a.t.Fatalf("%s: %d starts, want %d", when, got, n)
	}
}

// told: a notice that the panel starts the addon no more is in the alerts' queue.
func (a *movedAddon) told() (told bool) {
	a.t.Helper()
	if err := a.st.DB.QueryRow(`SELECT EXISTS (SELECT 1 FROM infrastructure_alert_state s WHERE s::TEXT LIKE '%notice/addon-move/start/own-bot%')`).Scan(&told); err != nil {
		a.t.Fatal(err)
	}
	return told
}

// An addon that went over and does not come up is started 5, 15 and 45 minutes after each failure, the host
// hearing of it each time, and then the admin is told, once. A panel started over tries anew, no more often.
func TestMovedAddonIsStartedAgainThreeTimes(t *testing.T) {
	a := newMovedAddon(t)
	starts := 0
	spend := func() {
		for _, wait := range []time.Duration{5 * time.Minute, 15 * time.Minute, 45 * time.Minute} {
			a.advance(wait - 2*time.Second)
			a.wantStarts("before the wait is over", starts)
			if err := os.Remove(a.wantFile()); err != nil {
				t.Fatal(err)
			}
			a.advance(3 * time.Second)
			starts++
			a.wantStarts("after "+wait.String(), starts)
			if _, err := os.Stat(a.wantFile()); err != nil {
				t.Errorf("the host is not told of the start: %v", err)
			}
			a.wantStarts("while it starts", starts)
			if a.told() {
				t.Fatal("the admin is told before the last start has failed")
			}
			a.fails()
		}
	}
	spend()
	a.wantStarts("after the last failure", starts)
	for deadline := time.Now().Add(20 * time.Second); !a.told(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the admin is not told")
		}
	}
	a.exec(`DELETE FROM infrastructure_alert_state`)
	a.advance(24 * time.Hour)
	a.wantStarts("a day later", starts)
	time.Sleep(200 * time.Millisecond)
	if a.told() {
		t.Error("the admin is told twice")
	}

	a.fails()
	a.retry = newAddonStartRetry(a.p)
	spend()
	a.advance(24 * time.Hour)
	a.wantStarts("a day after the restart", starts)
}

// Whoever else is stopped is left alone.
func TestOnlyAMovedAddonThatNeverCameUpIsStartedAgain(t *testing.T) {
	a := newMovedAddon(t)
	a.advance(time.Hour)
	for _, c := range []struct{ name, change, back string }{
		{"it made a handshake", `UPDATE addon_runtime SET last_session_at = 5`, `UPDATE addon_runtime SET last_session_at = 0`},
		{"the admin stopped it", `UPDATE addon_installs SET state_reason = 'admin'`, `UPDATE addon_installs SET state_reason = 'start_failed'`},
		{"the host refused it", `UPDATE addon_installs SET state_reason = 'host_refused'`, `UPDATE addon_installs SET state_reason = 'start_failed'`},
		{"it is suspended", `UPDATE addon_installs SET state = 'suspended'`, `UPDATE addon_installs SET state = 'stopped'`},
		{"its grant is suspended", `UPDATE addon_grants_v3 SET state = 'suspended', suspend_reason = 'admin', suspended_at = 1`,
			`UPDATE addon_grants_v3 SET state = 'active', suspend_reason = '', suspended_at = NULL`},
		{"it is revoked", `UPDATE addon_installs SET state = 'revoked'`, `UPDATE addon_installs SET state = 'stopped'`},
		{"the admin installed it anew", `UPDATE addon_grants_v3 SET approval = 'admin'`, `UPDATE addon_grants_v3 SET approval = 'migrated'`},
		{"it waits for consent", `UPDATE addon_migrations SET outcome = 'pending_consent'`, `UPDATE addon_migrations SET outcome = 'moved'`},
		{"it is from the catalog", `UPDATE addon_migrations SET iid = 'other'`, `UPDATE addon_migrations SET iid = 'own-bot'`},
	} {
		a.exec(c.change)
		a.wantStarts(c.name, 0)
		if err := a.p.startMovedAddon(context.Background(), "own-bot"); err != nil || a.starts() != 0 { // it became so after the round looked
			t.Errorf("%s, by the time of the start: %d starts, %v", c.name, a.starts(), err)
		}
		a.exec(c.back)
	}
	a.wantStarts("with all of it back", 1)
}

// A start the host does not take is undone and counts as a try: the addon is not left installing for ever.
func TestStartOfAMovedAddonTheHostDoesNotTakeIsUndone(t *testing.T) {
	a := newMovedAddon(t)
	a.says("state.json", `{"adapters": {}, "host_features": []}`)
	a.p.addonReader.Refresh()
	a.advance(6 * time.Minute)
	a.wantStarts("with a host that runs no v3", 1)
	var state, reason string
	if err := a.st.DB.QueryRow(`SELECT state, state_reason FROM addon_installs WHERE iid = 'own-bot'`).Scan(&state, &reason); err != nil {
		t.Fatal(err)
	}
	if state != "stopped" || reason != "start_failed" || a.retry.tried["own-bot"] != 1 {
		t.Errorf("the addon is %s (%s) after %d tries", state, reason, a.retry.tried["own-bot"])
	}
	a.wantStarts("before the next wait is over", 1)
}

func TestMovedStartText(t *testing.T) {
	failed := db.ListMovedAddonsNotStartedRow{Iid: "crm", FailedVersion: "3.0.0", FailedCode: "start_failed", FailedError: "exit <1>"}
	for _, c := range []struct{ lang, want string }{
		{"ru", "⚠️ <b>Аддон перешёл на v3, но не запускается</b>\nАддон: crm, версия 3.0.0\nПричина: Контейнер не запустился.\n" +
			"Сообщение сервера: <code>exit &lt;1&gt;</code>\nПанель сама запускала его ещё раз, попыток: 3. Больше она пробовать не будет.\n" +
			"Права и данные целы. Запустить аддон снова можно на его странице."},
		{"en", "⚠️ <b>An addon went over to v3 but does not start</b>\nAddon: crm, version 3.0.0\nReason: The container did not start.\n" +
			"The server says: <code>exit &lt;1&gt;</code>\nThe panel started it again by itself, attempts: 3. It will not try any more.\n" +
			"Its permissions and data are intact. The addon can be started again on its page."},
	} {
		if got := movedStartText(c.lang, failed); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.lang, got, c.want)
		}
	}
}
