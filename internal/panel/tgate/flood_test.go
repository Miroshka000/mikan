package tgate

import (
	"testing"
	"time"
)

// A chat is deaf past floodInputs in floodWindow by the panel's clock, and no other is for it.
func TestFloodIsCountedByThePanelsClock(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	g := New(Deps{Now: func() time.Time { return now }})
	for i := range floodInputs {
		if g.flooding(1) {
			t.Fatalf("input %d is taken for a flood", i+1)
		}
	}
	if !g.flooding(1) || g.flooding(2) {
		t.Error("the flood of one chat is not held, or holds another")
	}
	now = now.Add(floodWindow)
	if g.flooding(1) {
		t.Error("the chat is deaf past the window")
	}
}
