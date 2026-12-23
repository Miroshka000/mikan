package v3auth

import (
	"testing"
	"time"
)

// The rate is the installation's and its epoch's, not the token's: past 20 requests or 5
// mutations in a second the next one waits for the next second (§4.6).
func TestLimiterCountsByInstallationAndSecond(t *testing.T) {
	l := NewLimiter()
	now := time.Unix(1_800_000_000, 250_000_000)
	for i := range 5 {
		if limit, _ := l.Allow("a", 1, true, now); limit != "" {
			t.Fatalf("mutation %d refused by %s", i, limit)
		}
	}
	limit, wait := l.Allow("a", 1, true, now)
	if limit != budgetMutations || wait != 750*time.Millisecond {
		t.Fatalf("6th mutation: %q, wait %v", limit, wait)
	}
	for i := range 15 {
		if limit, _ := l.Allow("a", 1, false, now); limit != "" {
			t.Fatalf("read %d refused by %s", i, limit)
		}
	}
	if limit, _ := l.Allow("a", 1, false, now); limit != budgetRPS {
		t.Fatalf("21st request in a second: %q, want %s", limit, budgetRPS)
	}
	if limit, _ := l.Allow("b", 1, false, now); limit != "" {
		t.Fatal("another installation shares the count")
	}
	if limit, _ := l.Allow("a", 1, false, now.Add(time.Second)); limit != "" {
		t.Fatal("the next second is still refused")
	}
	if limit, _ := l.Allow("a", 2, true, now.Add(time.Second)); limit != "" {
		t.Fatal("a new epoch does not start the count over")
	}
}

// The calls from 127.0.0.1 are counted together before anybody knows whose each is: as many a second
// as the processes there may make, and one's share while the host tells of none.
func TestLimiterCountsTheLocalCallsTogether(t *testing.T) {
	now := time.Unix(1_800_000_000, 250_000_000)
	for externals, want := range map[int]int{0: 20, 1: 20, 3: 60} {
		l := NewLimiter()
		for i := range want {
			if limit, _ := l.AllowLocal(externals, now); limit != "" {
				t.Fatalf("%d externals: call %d refused by %s", externals, i, limit)
			}
		}
		if limit, wait := l.AllowLocal(externals, now); limit != budgetRPS || wait != 750*time.Millisecond {
			t.Errorf("%d externals: call %d: %q, wait %v", externals, want+1, limit, wait)
		}
		if limit, _ := l.AllowLocal(externals, now.Add(time.Second)); limit != "" {
			t.Errorf("%d externals: the next second is still refused", externals)
		}
	}
}

func TestLimiterSessionsPerMinute(t *testing.T) {
	l := NewLimiter()
	now := time.Unix(1_800_000_030, 0)
	for i := range SessionsPerMinute {
		if limit, _ := l.AllowSession("a", now); limit != "" {
			t.Fatalf("session %d refused", i)
		}
	}
	limit, wait := l.AllowSession("a", now)
	if limit != SessionsLimit || wait != 30*time.Second {
		t.Fatalf("7th session: %q, wait %v", limit, wait)
	}
	if limit, _ := l.AllowSession("b", now); limit != "" {
		t.Fatal("another installation shares the sessions")
	}
	if limit, _ := l.AllowSession("a", now.Add(30*time.Second)); limit != "" {
		t.Fatal("the next minute is still refused")
	}
}
