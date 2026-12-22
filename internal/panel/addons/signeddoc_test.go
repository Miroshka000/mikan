package addons

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A caller that leaves while the document is fetched (the admin left the page before GitHub
// answered) does not fail the fetch: it goes on, the next caller gets the document from it,
// and the cancellation is not kept as the network's failure.
func TestSignedDocCallerLeaves(t *testing.T) {
	var d SignedCache[int]
	now := time.Unix(1000, 0)
	answer := make(chan struct{})
	var fetches atomic.Int32
	fetch := func(ctx context.Context) (int, error) {
		fetches.Add(1)
		select {
		case <-answer:
			return 7, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	ctx, leave := context.WithCancel(context.Background())
	leave()
	if _, err := d.Get(ctx, now, fetch); !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller that left: %v", err)
	}
	if err := d.Refresh(ctx, now, fetch); !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller of a refresh that left: %v", err)
	}
	close(answer)
	if v, err := d.Get(context.Background(), now, fetch); err != nil || v != 7 {
		t.Fatalf("the next caller: %d %v", v, err)
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("fetched %d times: the first fetch serves both callers", n)
	}
}

// A failure of the network is kept for docRetry, so the pages do not wait on GitHub each
// time; the copy at hand, once there is one, stands in for the document meanwhile.
func TestSignedDocFailureKept(t *testing.T) {
	var d SignedCache[int]
	now := time.Unix(1000, 0)
	down := errors.New("github is down")
	var fetches atomic.Int32
	fail := func(context.Context) (int, error) { fetches.Add(1); return 0, down }
	ok := func(context.Context) (int, error) { fetches.Add(1); return 7, nil }
	for range 2 {
		if _, err := d.Get(context.Background(), now, fail); !errors.Is(err, down) {
			t.Fatalf("no copy at hand: %v", err)
		}
	}
	if n := fetches.Load(); n != 1 {
		t.Fatalf("fetched again within docRetry: %d", n)
	}
	if v, err := d.Get(context.Background(), now.Add(docRetry), ok); err != nil || v != 7 {
		t.Fatalf("after docRetry: %d %v", v, err)
	}
	if v, err := d.Get(context.Background(), now.Add(docRetry+docFresh), fail); err != nil || v != 7 {
		t.Fatalf("the copy at hand: %d %v", v, err)
	}
}

// A clock that is moved back does not keep an old copy, nor a failure, for as long as it went back.
func TestSignedDocClockMovedBack(t *testing.T) {
	var d SignedCache[int]
	now := time.Unix(100000, 0)
	if _, err := d.Get(context.Background(), now, func(context.Context) (int, error) { return 7, nil }); err != nil {
		t.Fatal(err)
	}
	never := func(context.Context) (int, error) { t.Error("fetched again"); return 0, nil }
	if v, err := d.Get(context.Background(), now.Add(-time.Millisecond), never); err != nil || v != 7 {
		t.Fatalf("a caller of a moment before the fetch: %d %v", v, err)
	}
	earlier := now.Add(-time.Hour)
	if v, err := d.Get(context.Background(), earlier, func(context.Context) (int, error) { return 8, nil }); err != nil || v != 8 {
		t.Fatalf("an hour before it was fetched: %d %v", v, err)
	}
	if err := d.Refresh(context.Background(), earlier, func(context.Context) (int, error) { return 0, errors.New("down") }); err == nil {
		t.Fatal("no failure")
	}
	if v, err := d.Get(context.Background(), earlier.Add(-time.Hour), func(context.Context) (int, error) { return 9, nil }); err != nil || v != 9 {
		t.Fatalf("an hour before the failure: %d %v", v, err)
	}
}

// A refresh fetches whatever is at hand and tells of its own failure, while the copy at hand
// stays for whoever asks for the document.
func TestSignedDocRefresh(t *testing.T) {
	var d SignedCache[int]
	now := time.Unix(1000, 0)
	next, down := 7, errors.New("github is down")
	fetch := func(context.Context) (int, error) { return next, nil }
	fail := func(context.Context) (int, error) { return 0, down }
	for range 2 {
		if err := d.Refresh(context.Background(), now, fetch); err != nil {
			t.Fatal(err)
		}
		if v := d.Known(); v == nil || *v != next {
			t.Fatalf("after a refresh: %v, want %d", v, next)
		}
		next++
	}
	if err := d.Refresh(context.Background(), now, fail); !errors.Is(err, down) {
		t.Fatalf("a refresh that failed: %v", err)
	}
	if v, err := d.Get(context.Background(), now, fail); err != nil || v != 8 {
		t.Fatalf("the copy at hand after it: %d %v", v, err)
	}
	if at, err := d.Last(); !at.Equal(now) || !errors.Is(err, down) {
		t.Fatalf("the last fetches: %v %v", at, err)
	}
}

// What the panel kept from before a restart is at hand when the network is down, is fetched anew
// all the same, and takes the place of nothing newer.
func TestSignedDocPutFromBeforeARestart(t *testing.T) {
	var d SignedCache[int]
	now := time.Unix(1000, 0)
	d.Put(5)
	if v, err := d.Get(context.Background(), now, func(context.Context) (int, error) { return 0, errors.New("down") }); err != nil || v != 5 {
		t.Fatalf("while the network is down: %d %v", v, err)
	}
	later := now.Add(docRetry)
	if v, err := d.Get(context.Background(), later, func(context.Context) (int, error) { return 7, nil }); err != nil || v != 7 {
		t.Fatalf("it is not fetched anew: %d %v", v, err)
	}
	d.Put(5)
	if v := d.Known(); v == nil || *v != 7 {
		t.Fatalf("a kept one over a fetched one: %v", v)
	}
}

// The documents of protocol 2 go by their date: none older than the one at hand is taken, nor,
// after a restart, than the newest one seen; each document counts apart in the one file.
func TestSignedDocOrderByDate(t *testing.T) {
	seen := filepath.Join(t.TempDir(), "addons", "signed-seen.json")
	day := func(n int) time.Time { return time.Date(2026, 12, n, 0, 0, 0, 0, time.UTC) }
	open := func(name, file string) *SignedCache[time.Time] {
		return &SignedCache[time.Time]{Order: byDate(name, file, func(at time.Time) time.Time { return at })}
	}
	fetch := func(d *SignedCache[time.Time], date time.Time) error {
		return d.Refresh(context.Background(), day(30), func(context.Context) (time.Time, error) { return date, nil })
	}
	for _, file := range []string{seen, ""} {
		d := open("catalog", file)
		for _, date := range []time.Time{day(10), day(10), day(11)} {
			if err := fetch(d, date); err != nil {
				t.Fatalf("%s in order: %v", date, err)
			}
		}
		if err := fetch(d, day(10)); !errors.Is(err, ErrRolledBack) {
			t.Errorf("an older one than the one at hand: %v", err)
		}
		if v := d.Known(); v == nil || !v.Equal(day(11)) {
			t.Errorf("at hand after it: %v", v)
		}
	}
	if err := fetch(open("catalog", seen), day(10)); !errors.Is(err, ErrRolledBack) {
		t.Errorf("an older one after a restart: %v", err)
	}
	if err := fetch(open("community", seen), day(10)); err != nil {
		t.Errorf("another document: %v", err)
	}
	if err := os.WriteFile(seen, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fetch(open("catalog", seen), day(9)); err != nil {
		t.Errorf("a file that cannot be read starts over: %v", err)
	}
}
