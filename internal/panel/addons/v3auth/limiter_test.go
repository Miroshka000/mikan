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
		if ok, _ := l.Allow("a", 1, true, now); !ok {
			t.Fatalf("mutation %d refused", i)
		}
	}
	ok, wait := l.Allow("a", 1, true, now)
	if ok || wait != 750*time.Millisecond {
		t.Fatalf("6th mutation: %v, wait %v", ok, wait)
	}
	for i := range 15 {
		if ok, _ := l.Allow("a", 1, false, now); !ok {
			t.Fatalf("read %d refused", i)
		}
	}
	if ok, _ := l.Allow("a", 1, false, now); ok {
		t.Fatal("21st request in a second let through")
	}
	if ok, _ := l.Allow("b", 1, false, now); !ok {
		t.Fatal("another installation shares the count")
	}
	if ok, _ := l.Allow("a", 1, false, now.Add(time.Second)); !ok {
		t.Fatal("the next second is still refused")
	}
	if ok, _ := l.Allow("a", 2, true, now.Add(time.Second)); !ok {
		t.Fatal("a new epoch does not start the count over")
	}
}

func TestLimiterSessionsPerMinute(t *testing.T) {
	l := NewLimiter()
	now := time.Unix(1_800_000_030, 0)
	for i := range SessionsPerMinute {
		if ok, _ := l.AllowSession("a", now); !ok {
			t.Fatalf("session %d refused", i)
		}
	}
	ok, wait := l.AllowSession("a", now)
	if ok || wait != 30*time.Second {
		t.Fatalf("7th session: %v, wait %v", ok, wait)
	}
	if ok, _ := l.AllowSession("b", now); !ok {
		t.Fatal("another installation shares the sessions")
	}
	if ok, _ := l.AllowSession("a", now.Add(30*time.Second)); !ok {
		t.Fatal("the next minute is still refused")
	}
}
