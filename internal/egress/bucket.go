package egress

import (
	"sync"
	"time"
)

// Bucket holds a flow to a rate with a burst: the bytes of an installation one way
// (BytesPerSecond), its new CONNECTs (ConnectsPerSecond).
type Bucket struct {
	perSecond int
	burst     time.Duration // how long the bucket takes to fill

	mu     sync.Mutex
	fullAt time.Time // when the bucket is full again, if nothing more is taken
}

// NewBucket is a full bucket of burst units that gets perSecond of them a second.
func NewBucket(perSecond, burst int) *Bucket {
	b := &Bucket{perSecond: perSecond}
	b.burst = b.cost(burst)
	return b
}

// cost is how long the bucket takes to get n units.
func (b *Bucket) cost(n int) time.Duration {
	return time.Duration(n) * time.Second / time.Duration(b.perSecond)
}

// Take takes n units, on credit when there are not as many, and says how long to wait before
// they may go on: the debt of everybody who shares the bucket.
func (b *Bucket) Take(n int, now time.Time) time.Duration {
	b.mu.Lock()
	defer b.mu.Unlock()
	var wait time.Duration
	b.fullAt, wait = b.after(n, now)
	return wait
}

// TryTake takes n units if they are there, and else none.
func (b *Bucket) TryTake(n int, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	fullAt, wait := b.after(n, now)
	if wait > 0 {
		return false
	}
	b.fullAt = fullAt
	return true
}

// after is the state of the bucket once n more units are taken at now, and how far they are
// over what it has.
func (b *Bucket) after(n int, now time.Time) (fullAt time.Time, wait time.Duration) {
	fullAt = b.fullAt
	if fullAt.Before(now) {
		fullAt = now
	}
	fullAt = fullAt.Add(b.cost(n))
	return fullAt, max(fullAt.Sub(now)-b.burst, 0)
}
