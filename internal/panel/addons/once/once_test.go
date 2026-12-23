package once

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
)

// A value is worked out once for a version of its key, and an error or a panic is kept for nobody.
func TestLatest(t *testing.T) {
	var l Latest[string]
	worked := 0
	get := func(key, version string, fail error) (string, error) {
		return l.Get(t.Context(), key, version, func(context.Context) (string, error) {
			worked++
			return key + version, fail
		})
	}
	broken := errors.New("broken")
	for _, step := range []struct {
		key, version string
		fail         error
		worked       int
	}{
		{"a", "1", broken, 1},
		{"a", "1", nil, 2},
		{"a", "1", nil, 2},
		{"b", "1", nil, 3},
		{"a", "2", nil, 4},
		{"b", "1", nil, 4},
		{"a", "1", nil, 5}, // only the last version is kept
	} {
		got, err := get(step.key, step.version, step.fail)
		if !errors.Is(err, step.fail) || err == nil && got != step.key+step.version {
			t.Errorf("%s at %s: %q, %v", step.key, step.version, got, err)
		}
		if worked != step.worked {
			t.Errorf("%s at %s: worked out %d times, want %d", step.key, step.version, worked, step.worked)
		}
	}
	if _, err := l.Get(t.Context(), "p", "1", func(context.Context) (string, error) { panic("of a pattern") }); err == nil || !strings.Contains(err.Error(), "of a pattern") {
		t.Errorf("a panic: %v", err)
	}
	for i := range 2 * keysMax {
		if _, err := get(strconv.Itoa(i), "1", nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(l.kept) > keysMax {
		t.Errorf("%d keys are kept", len(l.kept))
	}
}

// The request that began the work may leave: the work goes on for the others, on a context of its own.
func TestLatestOutlivesItsFirstCaller(t *testing.T) {
	var l Latest[string]
	first, leave := context.WithCancel(t.Context())
	started, finish := make(chan struct{}), make(chan struct{})
	left := make(chan error)
	go func() {
		_, err := l.Get(first, "a", "1", func(ctx context.Context) (string, error) {
			close(started)
			<-finish
			return "worked", ctx.Err()
		})
		left <- err
	}()
	<-started
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Errorf("the first caller: %v", err)
	}
	close(finish)
	got, err := l.Get(t.Context(), "a", "1", func(context.Context) (string, error) { return "again", nil })
	if err != nil || got != "worked" {
		t.Errorf("the next caller: %q, %v", got, err)
	}
}
