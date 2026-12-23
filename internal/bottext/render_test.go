package bottext

import (
	"testing"
	"time"

	"mikan/internal/textutil"
)

// A template filled in reads as the text the panel renders at once; the one difference is the
// spelling of a brace in an address, which no value is put in either way.
func TestTemplateFilledIsRender(t *testing.T) {
	vars := map[string]string{"name": "{used} <b> & **x**", "used": "5 GB", "link": "https://vpn.example.com/sub/a?b=1&c=2"}
	for _, text := range append(allOf(DefaultTexts("ru")), "**{name}**: `{link}`, {unknown}, {open", "```\n{link}\n```", "> {name}\n# {used}", `\{name\} {na\*me}`) {
		if got, want := Fill(Template(text), vars), Render(text, vars); got != want {
			t.Errorf("%q:\n got %q\nwant %q", text, got, want)
		}
	}
	if got, want := Template("[{name}](https://e.com/{name})"), `<a href="https://e.com/&#123;name}">{name}</a>`; got != want {
		t.Errorf("a variable in an address: %q, want %q", got, want)
	}
}

func allOf(t Texts) []string {
	return []string{t.Welcome, t.Main, t.Renew, t.Expiring, t.Expired, t.Traffic90, t.TrafficEnd, t.Reissued, t.Channel, t.FreeButton}
}

// An empty text is the built-in one of the bot's language, each its own.
func TestAllTexts(t *testing.T) {
	c := Config{Lang: "en", Texts: Texts{Main: "Mine", Channel: " \n"}}
	want := DefaultTexts("en")
	want.Main = "Mine"
	if got := c.AllTexts(); got != want {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if c.Texts.Channel != " \n" || c.Texts.Welcome != "" {
		t.Error("the setup itself changed")
	}
}

func TestNight(t *testing.T) {
	for hour, want := range map[int]bool{21: false, 22: true, 0: true, 8: true, 9: false} {
		if got := Night(time.Date(2027, 1, 15, hour, 59, 0, 0, textutil.Zone)); got != want {
			t.Errorf("%d:59: %v", hour, got)
		}
	}
}
