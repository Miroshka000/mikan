package devreport

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"slices"
	"time"
)

const (
	// maxTracked is the most devices, and subscriptions, the tally holds: past it a report of
	// one it does not hold does not count, so that a flood of reports costs bounded memory.
	maxTracked = 200_000
	// jitterSeconds spreads the devices' next reports over a minute past Every.
	jitterSeconds = 60

	secondsPerDay = 24 * 60 * 60
)

// tally is what the book keeps of the reports that counted, to tell whether the next one
// does: the bucket each device last counted in, each subscription's devices in a bucket and
// the inbounds it told cut off in it, and the network it is held to (Lock). Devices and
// subscriptions are kept as keyed hashes alone, under a random key of the UTC day: a new day
// takes a new key and forgets the day before, so nothing is kept that names a device, or
// links its reports across days. Only the holds that last past midnight outlive their day,
// under its key, until they lapse (yesterday): a subscription held to a network at 23:50
// stays held to it at 00:10.
type tally struct {
	mac     hash.Hash            // HMAC-SHA-256 under the day's key; nil before the first report
	day     int64                // the UTC day of the key, days since the epoch
	gen     uint64               // counts the keys: what was marked under an earlier one is gone
	pruned  int64                // the bucket the maps were last pruned in
	seq     uint64               // numbers the holds, so that undo takes back its own alone
	devices map[hashed]int64     // device → the bucket it last counted in
	users   map[hashed]userState // subscription → its devices in a bucket and its hold
	// yesterday are the holds of the day before that last into this one; nil: none.
	yesterday *lastDay
}

// hashed is a device or a subscription: the first half of its HMAC under the day's key.
type hashed [16]byte

type userState struct {
	bucket  int64 // the bucket devices counted in
	devices int   // its devices that counted in bucket
	// blocked are the inbounds its reports told cut off alone in bucket: each counts once per
	// subscription and bucket, however many of its devices tell it.
	blocked []int64
	hold    hold // the network it last counted from; zero for none
}

// hold keeps a subscription to the network it last counted from, until a moment (Lock).
type hold struct {
	network string // Network.Key()
	until   int64  // unix nanoseconds
	seq     uint64
}

// lastDay is what outlives a day of the tally: the holds that had not lapsed at its end,
// by the subscriptions' hashes under the day's key, which lives on with them alone.
type lastDay struct {
	mac   hash.Hash
	holds map[hashed]hold
	until int64 // unix nanoseconds: by then every one of the holds has lapsed
}

// who is a report's device and subscription, and when the device is to report again.
type who struct {
	device, user hashed
	// past is the subscription under the day before's key, while holds of that day last.
	past hashed
	next time.Duration
}

// marks are what counting a report changed, for undo to take back.
type marks struct {
	gen     uint64
	bucket  int64
	who     who
	hold    hold    // the hold the report set; zero when its network is unknown
	prev    hold    // the hold it replaced
	blocked []int64 // the inbounds it told cut off first in the bucket
}

// advance brings the tally to now: a new UTC day takes a new key and forgets the day
// before, but for the holds that last; a new bucket forgets what lapsed.
func (t *tally) advance(now time.Time) {
	if day := dayOf(now); t.mac == nil || day != t.day {
		t.yesterday = t.lasting(now.UnixNano())
		var key [32]byte
		rand.Read(key[:]) // never fails: since Go 1.24 crypto/rand crashes the program instead
		t.mac = hmac.New(sha256.New, key[:])
		t.day, t.gen = day, t.gen+1
		t.devices, t.users = map[hashed]int64{}, map[hashed]userState{}
		t.pruned = BucketOf(now)
		return
	}
	if bucket := BucketOf(now); bucket != t.pruned {
		t.prune(bucket, now.UnixNano())
	}
}

// lasting is what of the tally's day outlives it at now: the holds that have not lapsed,
// with the day's key; nil when none has (or before the first day).
func (t *tally) lasting(now int64) *lastDay {
	if t.mac == nil {
		return nil
	}
	last := &lastDay{mac: t.mac, holds: map[hashed]hold{}}
	for u, s := range t.users {
		if s.hold.network != "" && s.hold.until > now {
			last.holds[u] = s.hold
			last.until = max(last.until, s.hold.until)
		}
	}
	if len(last.holds) == 0 {
		return nil
	}
	return last
}

// prune forgets the devices of earlier buckets and the subscriptions with nothing left: no
// device in this bucket and no hold that lasts. The maps are made anew, so that a burst of
// devices gives its memory back. The day before's holds go once the last of them lapsed.
func (t *tally) prune(bucket, now int64) {
	t.pruned = bucket
	devices := make(map[hashed]int64)
	for d, at := range t.devices {
		if at == bucket {
			devices[d] = at
		}
	}
	users := make(map[hashed]userState)
	for u, s := range t.users {
		if s.bucket != bucket {
			s.bucket, s.devices, s.blocked = 0, 0, nil
		}
		if s.hold.until <= now {
			s.hold = hold{}
		}
		if s.devices > 0 || s.hold.network != "" {
			users[u] = s
		}
	}
	t.devices, t.users = devices, users
	if t.yesterday != nil && t.yesterday.until <= now {
		t.yesterday = nil
	}
}

// who hashes a report's device (its subscription's user with its hwid; "" is the
// subscription's shared device) and its subscription, under the day before's key too while
// holds of that day last.
func (t *tally) who(user int64, hwid string) who {
	var w who
	sum := sumOf(t.mac, 'd', user, hwid)
	n := copy(w.device[:], sum[:])
	// The jitter comes from the half of the hash that is kept nowhere.
	w.next = Every + time.Duration(binary.BigEndian.Uint64(sum[n:])%jitterSeconds)*time.Second
	sum = sumOf(t.mac, 'u', user, "")
	copy(w.user[:], sum[:])
	if t.yesterday != nil {
		sum = sumOf(t.yesterday.mac, 'u', user, "")
		copy(w.past[:], sum[:])
	}
	return w
}

// sumOf is HMAC(tag | user, 8 bytes big-endian | hwid) under mac's key.
func sumOf(mac hash.Hash, tag byte, user int64, hwid string) [sha256.Size]byte {
	var head [1 + 8]byte // the tag, the user
	head[0] = tag
	binary.BigEndian.PutUint64(head[1:], uint64(user))
	mac.Reset()
	mac.Write(head[:])
	mac.Write([]byte(hwid))
	var out [sha256.Size]byte
	mac.Sum(out[:0])
	return out
}

// counts says whether a report of w from network (Network.Key) counts at now: the device has
// not counted in this bucket, nor its subscription PerSubscription devices, the subscription
// is held to no other network, this day or the day before, and the tally has room for whom
// it does not hold yet.
func (t *tally) counts(w who, now time.Time, network string) bool {
	bucket := BucketOf(now)
	at, tracked := t.devices[w.device]
	if tracked && at == bucket {
		return false
	}
	u, known := t.users[w.user]
	switch {
	case !tracked && len(t.devices) >= maxTracked, !known && len(t.users) >= maxTracked:
		return false
	case u.bucket == bucket && u.devices >= PerSubscription:
		return false
	case network != "" && u.hold.held(network, now.UnixNano()):
		return false
	case network != "" && t.yesterday != nil && t.yesterday.holds[w.past].held(network, now.UnixNano()):
		return false
	}
	return true
}

// held: the hold keeps its subscription off network at now.
func (h hold) held(network string, now int64) bool {
	return h.network != "" && h.network != network && now < h.until
}

// mark counts a report of w from network at now: the device in this bucket, one more device
// of its subscription, and the subscription held to a known network for Lock from now on.
// Of rows, the report's inbounds, an inbound the subscription told cut off in this bucket
// already is not told again: its row's blocked is cleared.
func (t *tally) mark(w who, now time.Time, network string, rows []inboundResult) marks {
	bucket := BucketOf(now)
	m := marks{gen: t.gen, bucket: bucket, who: w}
	t.devices[w.device] = bucket
	u := t.users[w.user]
	if u.bucket != bucket {
		u.bucket, u.devices, u.blocked = bucket, 0, nil
	}
	u.devices++
	for i := range rows {
		switch {
		case !rows[i].blocked:
		case slices.Contains(u.blocked, rows[i].inbound):
			rows[i].blocked = false
		default:
			u.blocked = append(u.blocked, rows[i].inbound)
			m.blocked = append(m.blocked, rows[i].inbound)
		}
	}
	if network != "" {
		t.seq++
		m.prev, m.hold = u.hold, hold{network: network, until: now.Add(Lock).UnixNano(), seq: t.seq}
		u.hold = m.hold
	}
	t.users[w.user] = u
	return m
}

// undo takes back what mark did, as far as nothing came after it: a new key or a prune has
// forgotten it already, and a hold a later report set stays.
func (t *tally) undo(m marks) {
	if m.gen != t.gen {
		return
	}
	if at, ok := t.devices[m.who.device]; ok && at == m.bucket {
		delete(t.devices, m.who.device)
	}
	u, ok := t.users[m.who.user]
	if !ok {
		return
	}
	if u.bucket == m.bucket {
		if u.devices > 0 {
			u.devices--
		}
		u.blocked = slices.DeleteFunc(u.blocked, func(id int64) bool { return slices.Contains(m.blocked, id) })
	}
	if m.hold.seq != 0 && u.hold == m.hold {
		u.hold = m.prev
	}
	if u.devices == 0 && u.hold == (hold{}) {
		delete(t.users, m.who.user)
		return
	}
	t.users[m.who.user] = u
}

// dayOf is the UTC day t falls in, days since the epoch.
func dayOf(t time.Time) int64 {
	s := t.Unix()
	d := s / secondsPerDay
	if s%secondsPerDay < 0 {
		d--
	}
	return d
}
