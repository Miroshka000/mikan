package v3auth

import (
	"sync"
	"time"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/spec"
)

// The budgets the limiter counts by the second (§4.6): every request, and the mutating ones.
const (
	budgetRPS       = "rps"
	budgetMutations = "mutations"
)

// SessionsLimit names the limit of sessions a minute in a refusal (rate_limited's value): it
// is no budget of budgets.yaml, the host sets it (§4.6).
const SessionsLimit = "sessions_per_minute"

// Limiter is the panel's RateLimiter: fixed windows in memory, one second for requests and
// one minute for sessions. It counts by installation and its current epoch: a new epoch starts
// the count over, and ten sessions of one epoch share one allowance (§4.6). The panel is one
// process, so the memory is the whole count; it holds a counter per installation that called.
//
// The holder of the bot has calls that count in no rate of an installation, those an update or a notice
// gives it (§8.2). All its calls together, they and the others, keep to HolderRPS.
type Limiter struct {
	rps, mutations, holder, sessions int

	mu             sync.Mutex
	callWindows    map[string]*callWindow
	local          localWindow
	sessionWindows map[string]*sessionWindow
}

var _ RateLimiter = (*Limiter)(nil)

type callWindow struct {
	epoch, second int64
	// total are all the calls let in, all those of them that count in the rate.
	total, all, mutating int
}

// localWindow counts the calls from 127.0.0.1 in a second, whoever makes them; holder are those of the
// bot's holder.
type localWindow struct {
	second        int64
	count, holder int
}

type sessionWindow struct {
	minute int64
	count  int
}

// Rates are the calls an installation may make a second (§4.6): RPS of them in all, Mutations of
// those changing something.
type Rates struct{ RPS, Mutations int }

// HolderRPS is how many calls the holder of the bot may make a second, those of the API and of the Bot
// API together (§8.2).
func HolderRPS() int { return rules.Limits.InstallationRPS }

// CallRates are what a Limiter counts every installation by, the defaults of budgets.yaml: the
// handshake tells the addon of them.
func CallRates() Rates {
	return Rates{RPS: int(spec.Budgets[budgetRPS].Default.N), Mutations: int(spec.Budgets[budgetMutations].Default.N)}
}

// NewLimiter counts by CallRates and SessionsPerMinute.
func NewLimiter() *Limiter {
	rates := CallRates()
	return &Limiter{
		rps: rates.RPS, mutations: rates.Mutations, holder: HolderRPS(),
		sessions: SessionsPerMinute, callWindows: map[string]*callWindow{}, sessionWindows: map[string]*sessionWindow{},
	}
}

// Allow implements RateLimiter: a refused call is not counted, and the refusal names the
// limit it hit, rps before mutations.
func (l *Limiter) Allow(iid string, epoch int64, mutating bool, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.window(iid, epoch, now)
	switch {
	case w.all >= l.rps || w.total >= l.holder:
		return budgetRPS, nextSecond(now)
	case mutating && w.mutating >= l.mutations:
		return budgetMutations, nextSecond(now)
	}
	w.total++
	w.all++
	if mutating {
		w.mutating++
	}
	return "", 0
}

// AllowHolder implements RateLimiter.
func (l *Limiter) AllowHolder(iid string, epoch int64, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.window(iid, epoch, now)
	if w.total >= l.holder {
		return budgetRPS, nextSecond(now)
	}
	w.total++
	return "", 0
}

// AllowUngiven implements RateLimiter.
func (l *Limiter) AllowUngiven(iid string, epoch int64, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.window(iid, epoch, now)
	if w.all >= l.rps {
		return budgetRPS, nextSecond(now)
	}
	w.all++
	return "", 0
}

// window is the count of iid in the second of now. Under l.mu.
func (l *Limiter) window(iid string, epoch int64, now time.Time) *callWindow {
	w := l.callWindows[iid]
	if sec := now.Unix(); w == nil || w.epoch != epoch || w.second != sec {
		w = &callWindow{epoch: epoch, second: sec}
		l.callWindows[iid] = w
	}
	return w
}

// nextSecond is how long the count of the second of now holds.
func nextSecond(now time.Time) time.Duration { return time.Unix(now.Unix()+1, 0).Sub(now) }

// AllowLocal implements RateLimiter: as many calls as the externals may make together, and those of
// one while there are none. Those of the bot's holder, one installation, have a count apart.
func (l *Limiter) AllowLocal(externals int, holder bool, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sec := now.Unix()
	if l.local.second != sec {
		l.local = localWindow{second: sec}
	}
	count, most := &l.local.count, l.rps*max(1, externals)
	if holder {
		count, most = &l.local.holder, l.holder
	}
	if *count >= most {
		return budgetRPS, nextSecond(now)
	}
	*count++
	return "", 0
}

// AllowSession implements RateLimiter.
func (l *Limiter) AllowSession(iid string, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	minute := now.Unix() / 60
	w := l.sessionWindows[iid]
	if w == nil || w.minute != minute {
		w = &sessionWindow{minute: minute}
		l.sessionWindows[iid] = w
	}
	if w.count >= l.sessions {
		return SessionsLimit, time.Unix((minute+1)*60, 0).Sub(now)
	}
	w.count++
	return "", 0
}
