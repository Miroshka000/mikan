package v3auth

import (
	"sync"
	"time"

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
type Limiter struct {
	rps, mutations, sessions int

	mu             sync.Mutex
	callWindows    map[string]*callWindow
	local          localWindow
	sessionWindows map[string]*sessionWindow
}

var _ RateLimiter = (*Limiter)(nil)

type callWindow struct {
	epoch, second int64
	all, mutating int
}

// localWindow counts the calls from 127.0.0.1 in a second, whoever makes them.
type localWindow struct {
	second int64
	count  int
}

type sessionWindow struct {
	minute int64
	count  int
}

// Rates are the calls an installation may make a second (§4.6): RPS of them in all, Mutations of
// those changing something.
type Rates struct{ RPS, Mutations int }

// CallRates are what a Limiter counts every installation by, the defaults of budgets.yaml: the
// handshake tells the addon of them. The holder of the bot gets rates of its own with step 7 (§8.2).
func CallRates() Rates {
	return Rates{RPS: int(spec.Budgets[budgetRPS].Default.N), Mutations: int(spec.Budgets[budgetMutations].Default.N)}
}

// NewLimiter counts by CallRates and SessionsPerMinute.
func NewLimiter() *Limiter {
	rates := CallRates()
	return &Limiter{
		rps: rates.RPS, mutations: rates.Mutations,
		sessions: SessionsPerMinute, callWindows: map[string]*callWindow{}, sessionWindows: map[string]*sessionWindow{},
	}
}

// Allow implements RateLimiter: a refused call is not counted, and the refusal names the
// limit it hit, rps before mutations.
func (l *Limiter) Allow(iid string, epoch int64, mutating bool, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sec := now.Unix()
	w := l.callWindows[iid]
	if w == nil || w.epoch != epoch || w.second != sec {
		w = &callWindow{epoch: epoch, second: sec}
		l.callWindows[iid] = w
	}
	switch {
	case w.all >= l.rps:
		return budgetRPS, time.Unix(sec+1, 0).Sub(now)
	case mutating && w.mutating >= l.mutations:
		return budgetMutations, time.Unix(sec+1, 0).Sub(now)
	}
	w.all++
	if mutating {
		w.mutating++
	}
	return "", 0
}

// AllowLocal implements RateLimiter: as many calls as the externals may make together, and those of
// one while there are none.
func (l *Limiter) AllowLocal(externals int, now time.Time) (string, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	sec := now.Unix()
	if l.local.second != sec {
		l.local = localWindow{second: sec}
	}
	if l.local.count >= l.rps*max(1, externals) {
		return budgetRPS, time.Unix(sec+1, 0).Sub(now)
	}
	l.local.count++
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
