package holder

import (
	"testing"
	"time"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/panel/addons/v3auth"
)

// A notice given again goes on with the calls it had left, in its chat too, though a call there found
// it over in between.
func TestCreditGivenAgain(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := newCredits(func() time.Time { return now })
	give := func() {
		c.give("one", "itx", v3auth.InteractionNotice, Seed{TgID: 555}, now.Add(creditSweepEvery/4))
	}
	take := func() bool {
		_, given := c.TakeByChat("one", 555, "")
		return given
	}
	give()
	if !take() {
		t.Fatal("a notice gives no call in its chat")
	}
	now = now.Add(creditSweepEvery / 3)
	if take() {
		t.Error("a call is given after the end")
	}
	give()
	give()
	left := 0
	for take() {
		left++
	}
	if want := rules.Limits.CallsPerInteraction - 1; left != want {
		t.Errorf("%d calls are left, want %d", left, want)
	}
}
