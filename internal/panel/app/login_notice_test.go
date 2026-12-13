package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/api"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/tgate"
)

// The notice of a locked sign-in says from where, under which name, why and until when, in the
// bot's language; what the attempts brought is text, never markup.
func TestLockoutText(t *testing.T) {
	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	l := api.LoginLock{IP: "203.0.113.5", Admin: "admin", Reason: "bad_password", Until: now.Add(15 * time.Minute)}
	if got, want := lockoutText("ru", l, 0, now), "🔒 <b>Вход в панель заблокирован</b>\n"+
		"После нескольких неудачных попыток (последняя: неверный пароль) вход закрыт на 15 мин, до 14:15 UTC.\n"+
		"Адрес: 203.0.113.5\nИмя: admin\nЕсли это не вы, смотрите журнал: Настройки, Безопасность, Журнал действий."; got != want {
		t.Errorf("ru:\n%s\nwant\n%s", got, want)
	}
	l = api.LoginLock{IP: "2001:db8::1", Reason: "bad_passkey", Until: now.Add(30 * time.Minute)}
	if got, want := lockoutText("en", l, 3, now), "🔒 <b>Panel sign-in locked</b>\n"+
		"After several failed attempts (the last: a passkey refused) sign-in is closed for 30 min, until 14:30 UTC.\n"+
		"Address: 2001:db8::1\nMore lockouts since the last notice: 3\nIf it was not you, see the journal: Settings, Security, Activity log."; got != want {
		t.Errorf("en:\n%s\nwant\n%s", got, want)
	}
	got := lockoutText("en", api.LoginLock{IP: "<b>x</b>", Admin: "a&b", Reason: "something new", Until: now}, 0, now)
	for _, want := range []string{"Address: &lt;b&gt;x&lt;/b&gt;", "Name: a&amp;b", "(the last: a failed sign-in)", "closed for 1 min"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is not in\n%s", want, got)
		}
	}
}

// One notice in lockoutQuiet: the ones held back are counted into the next.
func TestLockoutsHeldBack(t *testing.T) {
	var l lockouts
	now := time.Unix(1_800_000_000, 0)
	if ok, held := l.pass(now); !ok || held != 0 {
		t.Fatalf("the first: %v %d", ok, held)
	}
	for i := range 3 {
		if ok, _ := l.pass(now.Add(time.Duration(i+1) * time.Minute)); ok {
			t.Fatalf("a lockout %d min after a notice went too", i+1)
		}
	}
	if ok, held := l.pass(now.Add(lockoutQuiet)); !ok || held != 3 {
		t.Fatalf("after the quiet: %v %d", ok, held)
	}
	if ok, held := l.pass(now.Add(2*lockoutQuiet + time.Second)); !ok || held != 0 {
		t.Fatalf("the count goes with the notice: %v %d", ok, held)
	}
}

// Ten wrong passwords lock the sign-in from the address: the admin's chat gets one notice of it,
// with the admin's name the attempts used; a name nobody has is not told.
func TestLockoutNotice(t *testing.T) {
	// Telegram does not answer: the notices wait in the alerts' queue, where the test reads them.
	h := newHarness(t, func(o *Options) { o.TelegramAPI = "http://127.0.0.1:1" })
	ctx := context.Background()
	set := settings.New(h.st.Q)
	for k, v := range map[string]any{tgate.KeyToken: "123:abc", tgate.KeyEnabled: true, tgate.KeyInfraAdminChat: int64(777)} {
		if err := settings.Set(ctx, set, k, v); err != nil {
			t.Fatal(err)
		}
	}
	notices := func() []string {
		t.Helper()
		raw, err := h.st.Q.GetInfrastructureAlertState(ctx, "monitor")
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		} else if err != nil {
			t.Fatal(err)
		}
		var st struct {
			Pending []struct{ Key, Text string } `json:"pending"`
		}
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range st.Pending {
			if strings.HasPrefix(d.Key, "notice/login-lock/") && strings.Contains(d.Text, "Вход в панель заблокирован") {
				out = append(out, d.Text)
			}
		}
		return out
	}
	for i := range 9 {
		if resp, _ := h.login("wrong-password-"+string(rune('a'+i)), ""); resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d, want 401", i+1, resp.StatusCode)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if got := notices(); len(got) != 0 {
		t.Fatalf("told before the lock: %q", got)
	}
	if resp, _ := h.login("wrong-password-j", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the 10th attempt: %d", resp.StatusCode)
	}
	var got []string
	for deadline := time.Now().Add(10 * time.Second); len(got) == 0 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		got = notices()
	}
	if len(got) != 1 || !strings.Contains(got[0], "Имя: admin") || !strings.Contains(got[0], "неверный пароль") || !strings.Contains(got[0], "закрыт на 15 мин") {
		t.Fatalf("the notice: %q", got)
	}
	// Refused while locked: no attempt counts, nothing more is told.
	if resp, _ := h.login(password, ""); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("locked: %d", resp.StatusCode)
	}
	time.Sleep(100 * time.Millisecond)
	if got := notices(); len(got) != 1 {
		t.Fatalf("told again: %q", got)
	}
}
