package app

import (
	"context"
	"fmt"
	"html"
	"sync"
	"time"

	"mikan/internal/panel/api"
	"mikan/internal/panel/auth"
	"mikan/internal/textutil"
)

// lockoutQuiet is how long after one notice of a locked sign-in the next waits: a guess from
// many addresses at once locks each, and the admin is told once, then how many more.
const lockoutQuiet = 10 * time.Minute

// lockouts holds the notices of locked sign-ins back while one was sent lately (lockoutQuiet),
// counting those it held for the next.
type lockouts struct {
	mu   sync.Mutex
	last time.Time
	held int
}

// pass says whether a notice may go now and how many were held before it; one held is counted.
func (l *lockouts) pass(now time.Time) (ok bool, held int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.last.IsZero() && now.Sub(l.last) < lockoutQuiet {
		l.held++
		return false, 0
	}
	held, l.last, l.held = l.held, now, 0
	return true, held
}

// tellAdminOfLockout tells the admin, in the chat connected for the panel's alerts, that the
// sign-in was locked after failed attempts (#374): from which address, under which admin's
// name, for how long, and where the journal has the attempts. One notice a lockout, and one
// in lockoutQuiet: the next says how many were held. The alerts' queue takes it (Notify),
// apart from the request, whose answer does not wait for the alerts' round.
func (p *Panel) tellAdminOfLockout(ctx context.Context, l api.LoginLock) {
	if p.Gateway == nil || p.Alerts == nil {
		return
	}
	now := p.now()
	ok, held := p.lockouts.pass(now)
	if !ok {
		return
	}
	text := lockoutText(p.Gateway.Lang(ctx), l, held, now)
	key, alerts := "login-lock/"+auth.ClientKey(l.IP), p.Alerts
	ctx = context.WithoutCancel(ctx)
	p.Gateway.Go(func() { alerts.Notify(ctx, key, text) })
}

// lockoutText is the message in Telegram HTML. The address and the name are the attempts'
// own: escaped, never markup.
func lockoutText(lang string, l api.LoginLock, held int, now time.Time) string {
	ru := !textutil.Lang(lang).En()
	minutes := max(1, int(l.Until.Sub(now).Round(time.Minute)/time.Minute))
	until := l.Until.UTC().Format("15:04") + " UTC"
	ip := html.EscapeString(l.IP)
	reason := lockReason(ru, l.Reason)
	var b []byte
	if ru {
		b = fmt.Appendf(b, "🔒 <b>Вход в панель заблокирован</b>\nПосле нескольких неудачных попыток (последняя: %s) вход закрыт на %d мин, до %s.\nАдрес: %s", reason, minutes, until, ip)
		if l.Admin != "" {
			b = fmt.Appendf(b, "\nИмя: %s", html.EscapeString(l.Admin))
		}
		if held > 0 {
			b = fmt.Appendf(b, "\nЕщё блокировок с прошлого уведомления: %d", held)
		}
		b = append(b, "\nЕсли это не вы, смотрите журнал: Настройки, Безопасность, Журнал действий."...)
		return string(b)
	}
	b = fmt.Appendf(b, "🔒 <b>Panel sign-in locked</b>\nAfter several failed attempts (the last: %s) sign-in is closed for %d min, until %s.\nAddress: %s", reason, minutes, until, ip)
	if l.Admin != "" {
		b = fmt.Appendf(b, "\nName: %s", html.EscapeString(l.Admin))
	}
	if held > 0 {
		b = fmt.Appendf(b, "\nMore lockouts since the last notice: %d", held)
	}
	b = append(b, "\nIf it was not you, see the journal: Settings, Security, Activity log."...)
	return string(b)
}

// lockReason words the audit's reason for the attempt that locked sign-in.
func lockReason(ru bool, reason string) string {
	var w [2]string // ru, en
	switch reason {
	case "bad_password":
		w = [2]string{"неверный пароль", "a wrong password"}
	case "bad_totp":
		w = [2]string{"неверный код 2FA", "a wrong 2FA code"}
	case "bad_passkey":
		w = [2]string{"ключ доступа не принят", "a passkey refused"}
	case "passkey_cloned":
		w = [2]string{"ключ доступа похож на копию", "a passkey that looks copied"}
	case "telegram_login":
		w = [2]string{"вход через Telegram не подтверждён", "a Telegram sign-in not confirmed"}
	case "identity_unknown":
		w = [2]string{"аккаунт не привязан к админу", "an account no admin has linked"}
	default:
		w = [2]string{"неудачный вход", "a failed sign-in"}
	}
	if ru {
		return w[0]
	}
	return w[1]
}
