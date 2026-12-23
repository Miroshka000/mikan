package echo

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// maxText is the longest text of a message of Telegram's, in characters.
const maxText = 4096

// filled is a text as long as Telegram takes: before, and behind it as many parts as fit.
func filled(before string, part func(i int) string) string {
	var b strings.Builder
	b.WriteString(before)
	for i := 0; ; i++ {
		next := part(i)
		if b.Len()+len(next) > maxText {
			return b.String()
		}
		b.WriteString(next)
	}
}

// cost is how long an update with a text and a message it answers takes, the best of three.
func cost(t *testing.T, text, quoted string) time.Duration {
	t.Helper()
	raw := `{"message":{"reply_to_message":{"chat":{"id":7},"message_id":1,"text":` + asJSON(t, quoted) + `},"text":` + asJSON(t, text) + `}}`
	best := time.Hour
	for range 3 {
		start := time.Now()
		update(t, raw)
		best = min(best, time.Since(start))
	}
	return best
}

// Updates are cleaned one after another, and a text that takes long holds the bot for everybody:
// one with an address given away by hundreds of its parts, read decoded at every layer, costs
// about as much as one of the same parts that give nothing away. Compared with that one and not
// with a clock, as the race detector makes both many times slower.
func TestCostOfAText(t *testing.T) {
	const (
		layers = `%25252541\/`
		times  = 5
	)
	always := func(s string) func(int) string { return func(int) string { return s } }
	path := filled(layers, always("/s3cret-path"))
	harmless := filled(layers, always("/s3cret-pat_"))
	limit := times * cost(t, harmless, harmless)
	for _, c := range []struct{ name, text, quoted string }{
		{"the path of the subscriptions", path, path},
		{"words past the bound", filled(layers, always("/zzzzzzzzzzzzzzzz")), filled("", func(i int) string { return fmt.Sprintf("/%x", i) })},
		{"the address of the Mini App", filled(layers+"a://", always("/s3cret-path/tg")), path},
		{"codes", filled(layers, always("/"+linkCode)), filled("", always("/start "+linkCode+" "))},
	} {
		took := cost(t, c.text, c.quoted)
		t.Logf("%s: %s of %s", c.name, took, limit)
		if took > limit {
			t.Errorf("%s: %s, want less than %s", c.name, took, limit)
		}
	}
}
