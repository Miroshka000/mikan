package api

import (
	"sync"
	"time"
)

const (
	// keptAnswerMax bounds an answer kept for a key, keptAnswersMax all those of an installation.
	// What is past either is not kept: the retry learns that the action is done, and no more
	// (idempotency_answer_lost).
	keptAnswerMax  = 256 << 10
	keptAnswersMax = 32 << 20
	// keptRecount is how old a count of the kept answers may grow: the sweep deletes the expired
	// ones as often.
	keptRecount = 10 * time.Minute
)

// keptAnswers is how much the answers kept for the keys take, by installation: counted in the
// database now and then and added to in between, as a sum of up to thousands of rows would cost
// each action too much. The bound guards the disk: two actions that count at once may pass it by
// an answer.
type keptAnswers struct {
	mu   sync.Mutex
	sums map[string]keptSum
}

type keptSum struct {
	bytes int64
	at    time.Time // of the count
}

// take adds an answer of size bytes to those of iid when there is room for it; count is how much
// the database holds, asked when the last count is too old.
func (k *keptAnswers) take(iid string, size int64, now time.Time, count func() (int64, error)) (bool, error) {
	if k.stale(iid, now) {
		bytes, err := count()
		if err != nil {
			return false, err
		}
		k.counted(iid, keptSum{bytes: bytes, at: now})
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	sum := k.sums[iid]
	if sum.bytes+size > keptAnswersMax {
		return false, nil
	}
	sum.bytes += size
	k.sums[iid] = sum
	return true, nil
}

func (k *keptAnswers) stale(iid string, now time.Time) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.staleLocked(iid, now)
}

func (k *keptAnswers) staleLocked(iid string, now time.Time) bool {
	sum, known := k.sums[iid]
	age := now.Sub(sum.at)
	return !known || age < 0 || age >= keptRecount
}

// counted keeps a count, unless another call has just made one: that one may have grown since.
func (k *keptAnswers) counted(iid string, sum keptSum) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.staleLocked(iid, sum.at) {
		return
	}
	if k.sums == nil {
		k.sums = map[string]keptSum{}
	}
	k.sums[iid] = sum
}
