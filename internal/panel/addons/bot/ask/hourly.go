package ask

import (
	"slices"
	"sync"
	"time"
)

// hourly counts what each account was asked in the last hour, up to balanceAsksPerHour. The panel is
// one process, so the memory is the whole count, which a restart begins anew. It is safe for concurrent use; the zero one is empty.
type hourly struct {
	mu    sync.Mutex
	asked map[int64][]stamp
}

type stamp struct {
	nonceSHA256 string
	at          time.Time
}

// take counts the question of the nonce to chat, once however often it is told of. false: the chat had
// as many as it may in the hour before at.
func (h *hourly) take(chat int64, nonceSHA256 string, at time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forget(at.Add(-time.Hour))
	if slices.ContainsFunc(h.asked[chat], func(s stamp) bool { return s.nonceSHA256 == nonceSHA256 }) {
		return true
	}
	if len(h.asked[chat]) >= balanceAsksPerHour {
		return false
	}
	if h.asked == nil {
		h.asked = map[int64][]stamp{}
	}
	h.asked[chat] = append(h.asked[chat], stamp{nonceSHA256, at})
	return true
}

// giveBack is of a question that was counted and not asked.
func (h *hourly) giveBack(chat int64, nonceSHA256 string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.keep(chat, func(s stamp) bool { return s.nonceSHA256 != nonceSHA256 })
}

// forget drops what was asked at before or earlier. The caller holds mu.
func (h *hourly) forget(before time.Time) {
	for chat := range h.asked {
		h.keep(chat, func(s stamp) bool { return s.at.After(before) })
	}
}

// keep leaves the stamps of chat that are to be kept. The caller holds mu.
func (h *hourly) keep(chat int64, kept func(stamp) bool) {
	left := slices.DeleteFunc(h.asked[chat], func(s stamp) bool { return !kept(s) })
	if len(left) == 0 {
		delete(h.asked, chat)
		return
	}
	h.asked[chat] = left
}
