package api

import (
	"sync"
	"time"
)

const (
	// uploadsAtOnce bounds the bundles the panel reads at once: each holds up to
	// uibundle.UnpackedMax of files in memory until they are written. An installation reads
	// one at a time.
	uploadsAtOnce = 2
	// uploadRetry is when to come back after a refusal for a busy upload: one takes seconds.
	uploadRetry = 5 * time.Second
	// uploadPause is how long an installation waits after an upload of its bundle was refused
	// (413, 422, a body that broke off) or failed to be saved, doubled with each refusal of it
	// in a row up to uploadPauseMax: the same bytes are refused again, and an installation that
	// sent them in a loop would hold one of the uploadsAtOnce slots for good.
	uploadPause    = 30 * time.Second
	uploadPauseMax = 10 * time.Minute
)

// uploadSlots are the bundles the panel reads now and the pauses of the installations whose
// last upload was refused, by installation. The panel is one process, as the rate counters of
// §4.6 are.
type uploadSlots struct {
	mu     sync.Mutex
	busy   map[string]bool
	paused map[string]uploadWait
}

// uploadWait is how long an installation waits after strikes refusals in a row of its
// uploads of bundle.
type uploadWait struct {
	bundle  string
	strikes int
	until   time.Time
}

// take holds a slot for an upload of bundle by iid until release. With no slot, release is nil
// and wait says when to come back: the panel reads uploadsAtOnce bundles now or one of iid's,
// or the pause after iid's last refused upload of bundle has not ended. An upload of another
// bundle, of a manifest approved since, waits for no pause.
func (u *uploadSlots) take(iid, bundle string, now time.Time) (release func(), wait time.Duration) {
	u.mu.Lock()
	defer u.mu.Unlock()
	// Asked again: another upload of the installation's may have been refused since the
	// handler asked pause.
	if pause := u.pauseLeft(iid, bundle, now); pause > 0 {
		return nil, pause
	}
	if len(u.busy) >= uploadsAtOnce || u.busy[iid] {
		return nil, uploadRetry
	}
	if u.busy == nil {
		u.busy = map[string]bool{}
	}
	u.busy[iid] = true
	return func() {
		u.mu.Lock()
		defer u.mu.Unlock()
		delete(u.busy, iid)
	}, 0
}

// pause is how long iid's uploads of bundle still wait after its last refused one at now, 0
// for none.
func (u *uploadSlots) pause(iid, bundle string, now time.Time) time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.pauseLeft(iid, bundle, now)
}

// pauseLeft is pause with u.mu held.
func (u *uploadSlots) pauseLeft(iid, bundle string, now time.Time) time.Duration {
	p, ok := u.paused[iid]
	if !ok || p.bundle != bundle || !now.Before(p.until) {
		return 0
	}
	return p.until.Sub(now)
}

// refuse pauses iid's uploads of bundle after one was refused at now.
func (u *uploadSlots) refuse(iid, bundle string, now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	p := u.paused[iid]
	if p.bundle != bundle {
		p = uploadWait{bundle: bundle}
	}
	p.strikes++
	p.until = now.Add(pauseAfter(p.strikes))
	if u.paused == nil {
		u.paused = map[string]uploadWait{}
	}
	u.paused[iid] = p
}

// forgive ends iid's pause once an upload of it is taken.
func (u *uploadSlots) forgive(iid string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.paused, iid)
}

// pauseAfter is the pause after strikes refusals in a row: uploadPause, doubled with each
// one after the first, at most uploadPauseMax.
func pauseAfter(strikes int) time.Duration {
	pause := uploadPause
	for range strikes - 1 {
		if pause >= uploadPauseMax {
			break
		}
		pause *= 2
	}
	return min(pause, uploadPauseMax)
}
