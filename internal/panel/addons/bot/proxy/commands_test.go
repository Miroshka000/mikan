package proxy

import (
	"fmt"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// The panel's own commands stay whatever the holder sets or deletes, and the panel remembers what the
// holder put on the face of the bot, for the change of holders.
func TestCommandsAndMenu(t *testing.T) {
	w := newWorld(t)
	sent := func(method string) string {
		calls := w.tg.Calls(0)
		last := calls[len(calls)-1]
		if last.Method != method {
			t.Errorf("Telegram got %s, want %s", last.Method, method)
		}
		return fmt.Sprint(last.Body["commands"])
	}
	face := func(menu string, languages ...string) {
		t.Helper()
		got, err := w.bot.Face(w.ctx)
		if w.must(err); got.MenuButton != menu || !slices.Equal(got.Languages, languages) {
			t.Errorf("the face is %+v, want %q %q", got, menu, languages)
		}
	}
	const set = `{"commands":[{"command":"/help","description":"theirs"},{"command":"menu","description":"m"}],"language_code":%q}`
	w.done("setMyCommands", set, "ru")
	if got := sent("setMyCommands"); got != "[map[command:/help description:theirs] map[command:menu description:m]]" {
		t.Errorf("without commands of the panel's: %s", got)
	}
	w.h.core = []any{map[string]any{"command": "help", "description": "ours"}}
	w.done("setMyCommands", set, "")
	if got := sent("setMyCommands"); got != "[map[command:help description:ours] map[command:menu description:m]]" {
		t.Errorf("merged: %s", got)
	}
	face("", "", "ru")
	w.done("deleteMyCommands", "")
	if got := sent("setMyCommands"); got != "[map[command:help description:ours]]" {
		t.Errorf("after a deletion: %s", got)
	}
	w.denied("a scope of its own", addonauth.CodeBotMethodDenied, "setMyCommands", `{"commands":[],"scope":{"type":"chat","chat_id":1}}`)

	w.denied("a menu button with an address", addonauth.CodePlaceholderDenied, "setChatMenuButton",
		`{"menu_button":{"type":"web_app","text":"x","web_app":{"url":"https://vpn.example:2096/"}}}`)
	face("", "ru")
	w.done("setChatMenuButton", `{"menu_button":{"type":"commands"}}`)
	face("commands", "ru")
	w.done("setChatMenuButton", "")
	face("", "ru")
}
