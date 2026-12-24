package telegram

import (
	"math"
	"time"
)

// Telegram's limits, as its FAQ for bots has them: about thirty messages a second in all, and one a
// second in a chat, where a short burst passes. The bursts are wider than those of tgapi's outbox, so
// that calls which only bunched on their way are not refused.
const (
	allRate, allBurst   = 30, 30
	chatRate, chatBurst = 1, 5
)

// allowance is a token bucket: what may be sent of one limit.
type allowance struct {
	rate, burst, left float64
	at                time.Time
}

func newAllowance(rate, burst float64, now time.Time) *allowance {
	return &allowance{rate: rate, burst: burst, left: burst, at: now}
}

// wait is how long until the next message may go, 0: now.
func (a *allowance) wait(now time.Time) time.Duration {
	if now.After(a.at) {
		a.left = min(a.burst, a.left+a.rate*now.Sub(a.at).Seconds())
		a.at = now
	}
	if a.left >= 1 {
		return 0
	}
	return time.Duration((1 - a.left) / a.rate * float64(time.Second))
}

// tooFast is the 429 of a message to the chat past the limits, nil when it may go. It takes nothing: a
// call that is refused, for this or anything else, sends no message.
func (s *Server) tooFast(chatID int64) *Refusal {
	if !s.cfg.Limited {
		return nil
	}
	now := s.cfg.Now()
	wait := s.all.wait(now)
	if of := s.paces[chatID]; of != nil {
		wait = max(wait, of.wait(now))
	}
	if wait == 0 {
		return nil
	}
	refused := TooMany(int(math.Ceil(wait.Seconds())))
	return &refused
}

// spend takes a message sent to the chat off the limits. An album goes whole and is a debt then.
func (s *Server) spend(chatID int64) {
	if !s.cfg.Limited {
		return
	}
	if s.paces[chatID] == nil {
		s.paces[chatID] = newAllowance(chatRate, chatBurst, s.cfg.Now())
	}
	s.paces[chatID].left--
	s.all.left--
}
