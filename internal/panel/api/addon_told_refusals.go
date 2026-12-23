package api

import (
	"sync"
	"time"
)

const (
	// toldRefusalsMax bounds the refusals of one installation the journal is told of within
	// toldRefusalsFor: a refused action costs the addon no budget, so nothing else would.
	toldRefusalsMax = 1000
	toldRefusalsFor = 24 * time.Hour
)

// toldRefusals are the refusals the journal has been told of, by installation: an addon may
// repeat a refused action as often as its rate lets it, and the journal keeps one line of it.
type toldRefusals struct {
	mu   sync.Mutex
	told map[string]*refusalsOfDay
}

type refusalsOfDay struct {
	since time.Time
	seen  map[string]bool
}

// first says whether the journal is to be told of refusal of iid, and remembers that it was.
func (r *toldRefusals) first(iid, refusal string, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	day := r.told[iid]
	if day == nil || now.Sub(day.since) >= toldRefusalsFor {
		if r.told == nil {
			r.told = map[string]*refusalsOfDay{}
		}
		day = &refusalsOfDay{since: now, seen: map[string]bool{}}
		r.told[iid] = day
	}
	if day.seen[refusal] || len(day.seen) >= toldRefusalsMax {
		return false
	}
	day.seen[refusal] = true
	return true
}
