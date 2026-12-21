package egress

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	daySeconds  = 24 * 60 * 60
	hourSeconds = 60 * 60
	// maxBytes bounds a number of bytes that comes from a file, a pebibyte: sums of such stay
	// far from the end of int64.
	maxBytes = 1 << 50
)

// Day is the UTC day of t, by the unix seconds it starts at: the window of egress_mib_per_day.
func Day(t time.Time) int64 { return window(t, daySeconds) }

func window(t time.Time, seconds int64) int64 { return t.Unix() - t.Unix()%seconds }

// Budget is egress_mib_per_day of an installation as a policy has it, in bytes: those of
// connections both ways, TLS and all.
type Budget struct {
	// Day is the UTC day Fetched and Metered are of (Day).
	Day int64 `json:"day"`
	// Limit is what a day has.
	Limit int64 `json:"limit"`
	// Fetched is what net/fetch has spent of the day: the panel counts it, and both spend one
	// budget.
	Fetched int64 `json:"fetched"`
	// Metered is what the panel has from the proxy's odometer: the floor it starts the day from
	// after a restart (Meter.Raise).
	Metered int64 `json:"metered"`
}

func (b Budget) check() error {
	for _, n := range []int64{b.Limit, b.Fetched, b.Metered} {
		if n < 0 || n > maxBytes {
			return errors.New("the budget has a number of no bytes")
		}
	}
	if b.Day < 0 || b.Day%daySeconds != 0 {
		return errors.New("the budget's day is none")
	}
	return nil
}

// Left is what remains of the day for the proxy, which has carried used bytes in it; 0: nothing
// (CodeBudget). On another day than the policy's the whole limit counts: a policy written before
// midnight does not close the new day.
func (b Budget) Left(day, used int64) int64 {
	left := b.Limit - min(used, b.Limit)
	if b.Day == day {
		left -= min(b.Fetched, left)
	}
	return left
}

// Meter is the proxy's odometer: how many bytes each installation has carried in a UTC day. It
// lives in memory and never goes back. Changed gives the readings to the spool, the panel keeps
// the highest of a day, and the policy brings it back as Budget.Metered after a restart.
type Meter struct {
	mu   sync.Mutex
	days map[meterKey]*odometer
}

type meterKey struct {
	iid string
	day int64
}

type odometer struct {
	bytes    int64
	reported int64 // what the panel has, or will from the spool
}

// Reading is a Meter's count of one installation in one day.
type Reading struct {
	IID   string `json:"iid"`
	Day   int64  `json:"day"`
	Bytes int64  `json:"bytes"`
}

func NewMeter() *Meter { return &Meter{days: map[meterKey]*odometer{}} }

// Add counts n more bytes of iid and gives the count of the day with them.
func (m *Meter) Add(iid string, n int64, now time.Time) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.odometer(meterKey{iid, Day(now)})
	o.bytes += n
	return o.bytes
}

// Used is the count of the day of now.
func (m *Meter) Used(iid string, now time.Time) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if o := m.days[meterKey{iid, Day(now)}]; o != nil {
		return o.bytes
	}
	return 0
}

// Raise lifts the count of a day to floor when it is lower: what the panel has counted already.
func (m *Meter) Raise(iid string, day, floor int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.odometer(meterKey{iid, day})
	o.bytes, o.reported = max(o.bytes, floor), max(o.reported, floor)
}

// odometer is the count of k, a new one from zero; m.mu is held.
func (m *Meter) odometer(k meterKey) *odometer {
	o := m.days[k]
	if o == nil {
		o = &odometer{}
		m.days[k] = o
	}
	return o
}

// Changed gives the counts that have grown since the last call, which whoever asked must bring
// to the panel (Journal.Flush), and forgets the days that have ended.
func (m *Meter) Changed(now time.Time) []Reading {
	m.mu.Lock()
	defer m.mu.Unlock()
	today := Day(now)
	var out []Reading
	for k, o := range m.days {
		if o.bytes > o.reported {
			out = append(out, Reading{IID: k.iid, Day: k.day, Bytes: o.bytes})
			o.reported = o.bytes
		}
	}
	maps.DeleteFunc(m.days, func(k meterKey, _ *odometer) bool { return k.day < today })
	slices.SortFunc(out, compareReadings)
	return out
}

func compareReadings(a, b Reading) int {
	return cmp.Or(strings.Compare(a.IID, b.IID), cmp.Compare(a.Day, b.Day))
}
