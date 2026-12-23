package kv

import (
	"testing"
	"time"
)

// What an option means nothing for is a mistake, told before anything is sent.
func TestOptions(t *testing.T) {
	ctx, s := t.Context(), Store{}
	_, incr := s.Incr(ctx, "k", 1, IfVersion(3))
	_, batch := s.Batch(ctx, Read("k"), Write("k", []byte("not JSON")))
	_, removed := s.Batch(ctx, Remove("k", TTL(time.Minute)))
	for name, err := range map[string]error{
		"no time": s.Put(ctx, "k", nil, TTL(0)), "both conditions": s.Put(ctx, "k", nil, IfAbsent(), IfVersion(1)),
		"a deletion of the absent": s.Delete(ctx, "k", IfAbsent()), "a counter of a version": incr, "bytes in a batch": batch, "a time of a deletion": removed,
	} {
		if err == nil {
			t.Errorf("%s is taken", name)
		}
	}
	if w, _ := writeOf([]Option{TTL(1500 * time.Millisecond)}); w.ttl != 2 {
		t.Errorf("a second and a half is %d seconds", w.ttl)
	}
	if results, err := s.Batch(ctx); err != nil || results != nil {
		t.Errorf("no operations give %v, %v", results, err)
	}
}
