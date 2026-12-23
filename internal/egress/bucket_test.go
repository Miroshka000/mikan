package egress

import (
	"testing"
	"time"
)

// Take always takes and says how long to wait: nothing within the burst, then what the debt
// takes to pay at the rate.
func TestBucketTake(t *testing.T) {
	now := noon
	b := NewBucket(1000, 500)
	for i, c := range []struct {
		after time.Duration
		n     int
		wait  time.Duration
	}{
		{0, 500, 0}, {0, 100, 100 * time.Millisecond}, {100 * time.Millisecond, 0, 0},
		{0, 250, 250 * time.Millisecond}, {0, 250, 500 * time.Millisecond}, {time.Hour, 500, 0}, {0, 1, time.Millisecond},
	} {
		now = now.Add(c.after)
		if got := b.Take(c.n, now); got != c.wait {
			t.Errorf("%d: %s, want %s", i, got, c.wait)
		}
	}
}

// Over a long time a bucket passes its rate and no more, whatever the pieces.
func TestBucketRate(t *testing.T) {
	const rate, piece = BytesPerSecond, 32 << 10
	b, now, passed := NewBucket(rate, piece), noon, 0
	for now.Sub(noon) < 10*time.Second {
		passed += piece
		now = now.Add(b.Take(piece, now))
	}
	if passed < 10*rate || passed > 10*rate+2*piece {
		t.Errorf("%d bytes in ten seconds, want about %d", passed, 10*rate)
	}
}

// TryTake takes what is there and nothing of what is not: the 21st CONNECT of a second does not
// go through, and a refused one costs nothing.
func TestBucketTryTake(t *testing.T) {
	b, now := NewBucket(ConnectsPerSecond, ConnectsPerSecond), noon
	for i := range ConnectsPerSecond {
		if !b.TryTake(1, now) {
			t.Fatalf("%d refused", i+1)
		}
	}
	for range 100 {
		if b.TryTake(1, now) {
			t.Fatal("one more in the same second")
		}
	}
	if now = now.Add(time.Second / ConnectsPerSecond); !b.TryTake(1, now) || b.TryTake(1, now) {
		t.Error("one comes back every twentieth of a second")
	}
	if b.TryTake(ConnectsPerSecond+1, now.Add(time.Hour)) {
		t.Error("more than the burst went through at once")
	}
}
