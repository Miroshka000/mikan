package egress

import (
	"slices"
	"testing"
	"time"
)

var noon = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// The odometer never goes back, starts from the floor of the policy and anew with the UTC day.
func TestMeter(t *testing.T) {
	m := NewMeter()
	day := Day(noon)
	if day != time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC).Unix() || Day(noon.In(time.FixedZone("", 14*3600))) != day {
		t.Fatalf("the day is %d", day)
	}
	if n := m.Used("crm", noon); n != 0 {
		t.Errorf("new: %d", n)
	}
	m.Raise("crm", day, 100)
	if n := m.Add("crm", 5, noon); n != 105 {
		t.Errorf("from the floor: %d", n)
	}
	m.Raise("crm", day, 50)
	if n := m.Used("crm", noon); n != 105 {
		t.Errorf("a lower floor: %d", n)
	}
	m.Raise("crm", day, 200)
	if n := m.Add("crm", 1, noon); n != 201 {
		t.Errorf("a higher floor: %d", n)
	}
	if n := m.Used("shop", noon); n != 0 {
		t.Errorf("another installation: %d", n)
	}
	tomorrow := noon.Add(12 * time.Hour)
	if n := m.Add("crm", 7, tomorrow); n != 7 {
		t.Errorf("the next day: %d", n)
	}
	m.Raise("crm", day, 1000) // a policy of yesterday
	if n := m.Used("crm", tomorrow); n != 7 {
		t.Errorf("yesterday's floor today: %d", n)
	}
}

// Changed gives each reading once until it grows, the last one of a day that has ended too,
// and none that came from the panel itself.
func TestMeterChanged(t *testing.T) {
	m := NewMeter()
	day := Day(noon)
	m.Raise("idle", day, 40)
	m.Raise("crm", day, 40)
	m.Add("crm", 2, noon)
	m.Add("bot", 1, noon)
	take := func(now time.Time, want ...Reading) {
		t.Helper()
		if got := m.Changed(now); !slices.Equal(got, want) {
			t.Errorf("%v, want %v", got, want)
		}
	}
	take(noon, Reading{"bot", day, 1}, Reading{"crm", day, 42})
	take(noon)
	m.Add("crm", 1, noon)
	next := noon.Add(12 * time.Hour)
	m.Add("crm", 9, next)
	take(next, Reading{"crm", day, 43}, Reading{"crm", Day(next), 9})
	take(next)
	if len(m.days) != 1 {
		t.Errorf("%d readings kept, want today's alone", len(m.days))
	}
}

// A day's budget is spent by the proxy and net/fetch together; a new day has it whole, whatever
// day the policy in force was written on.
func TestBudgetLeft(t *testing.T) {
	const day = 86400
	b := Budget{Day: day, Limit: 100, Fetched: 30, Metered: 10}
	for _, c := range []struct{ day, used, want int64 }{
		{day, 0, 70}, {day, 50, 20}, {day, 70, 0}, {day, 500, 0}, {2 * day, 0, 100}, {2 * day, 99, 1},
	} {
		if got := b.Left(c.day, c.used); got != c.want {
			t.Errorf("day %d, %d used: %d, want %d", c.day, c.used, got, c.want)
		}
	}
	if got := (Budget{Day: day, Fetched: maxBytes}).Left(day, maxBytes); got != 0 {
		t.Errorf("no budget: %d", got)
	}
}
