package telegrambot

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// The grammar of the buttons is that of the bot of 2.x: a button under an old message has a route.
func TestRoutes(t *testing.T) {
	const commands = "m s d dc du c r p w u xu rm rd rl rn gc fp b tn pn t py tr tp x xk xp e ep bl bt ba bx ta tx" + " ru"
	b := New(Deps{})
	want := strings.Fields(commands)
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(b.routes)); !slices.Equal(got, want) {
		t.Errorf("the commands are %v, want %v", got, want)
	}
	for cmd, r := range b.routes {
		if r.draw == nil && r.act == nil {
			t.Errorf("%s does nothing", cmd)
		}
	}
	for data, want := range map[string]string{"py:3.90:a-platega": "3.90:a-platega", "m": "", "zz:1": "", "": ""} {
		if _, arg := b.routeOf(data); arg != want {
			t.Errorf("the argument of %q is %q, want %q", data, arg, want)
		}
	}
	// Paying is never behind the channel (tgbot/channel.go of 2.x).
	var ungated []string
	for cmd, r := range b.routes {
		if r.ungated && !r.aside && cmd != "gc" {
			ungated = append(ungated, cmd)
		}
	}
	slices.Sort(ungated)
	if got := strings.Join(ungated, " "); got != "ba bl bt bx e ep pn py r t tp x xk xp" {
		t.Errorf("not behind the channel: %s", got)
	}
}
