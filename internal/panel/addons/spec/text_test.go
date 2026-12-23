package spec

import (
	"maps"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

func TestCleanLine(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"plain", "Bonus for a friend", "Bonus for a friend"},
		{"another script", "Дни за друга – 友だち", "Дни за друга – 友だち"},
		{"an override that turns the rest around", "Read\u202edrow eht\u202c names", "Readdrow eht names"},
		{"isolates", "\u2066a\u2067b\u2068c\u2069", "abc"},
		{"marks of direction", "a\u200e\u200f\u061cb", "ab"},
		{"characters of no width", "pay\u200b\u200c\u200d\u2060\ufeffment", "payment"},
		{"fillers that show nothing", "a\u115f\u1160\u3164\uffa0\u034fb", "ab"},
		{"tags", "a\U000e0041\U000e007fb", "ab"},
		{"control characters", "a\x00\x1b[31mb\x7f\u0085c", "a[31mb c"},
		{"what was no text", "a\ufffdb", "ab"},
		{"lines and spaces", "  one\r\n\ttwo\u2028three\u00a0 \u3000four ", "one two three four"},
		{"a pile of marks", "a" + strings.Repeat("\u0301", 9) + "b" + strings.Repeat("\u0301\u200d", 9), "a" + strings.Repeat("\u0301", 4) + "b" + strings.Repeat("\u0301", 4)},
		{"marks of a script", "ที่ผู้", "ที่ผู้"},
		{"nothing to show", "\u200b \u202e\u3164", ""},
		{"an emoji", "Gift 🎁", "Gift 🎁"},
	} {
		if got := CleanLine(tc.text, 100); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCleanLineCuts(t *testing.T) {
	for _, tc := range []struct {
		text  string
		limit int
		want  string
	}{
		{"ёжик", 4, "ёжик"}, {"ёжик", 1, "…"}, {"ёжик", 0, "…"}, {"", 0, ""},
		{"ёжики", 4, "ёжи…"},
		{"one two", 5, "one…"},
		{strings.Repeat("я", 501), 500, strings.Repeat("я", 499) + "…"},
	} {
		if got := CleanLine(tc.text, tc.limit); got != tc.want {
			t.Errorf("%q in %d: %q, want %q", tc.text, tc.limit, got, tc.want)
		}
	}
}

// A text that shows nothing in a language is not in it, and the manifest's own stays.
func TestCleanText(t *testing.T) {
	text := manifest.Text{"ru": "Имя\u202e", "en": "\u200b", "de": "Name", "fr": "\u2800"}
	if got, want := CleanText(text, 80), (manifest.Text{"ru": "Имя", "de": "Name"}); !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if text["ru"] != "Имя\u202e" || len(text) != 4 {
		t.Errorf("the text changed to %v", text)
	}
}

// Every word of the author's the panel shows is clean, whatever the check of the manifest says.
func TestTextsOf(t *testing.T) {
	const evil = `Fri\u202eend\u200b`
	m := manifestWith(t, installs["community"], `
		"name": {"en": "`+evil+`"}, "description": {"en": "`+evil+`"}, "homepage": "https://acme.dev/a",
		"contacts": {"window_days": 30, "why": {"en": "`+evil+`"}},
		"permissions": [{"scope": "users:grant", "why": {"en": "`+evil+`"}}],
		"egress": [{"host": "api.acme.dev"}],
		"secrets": {"key": {"title": {"en": "`+evil+`"}, "description": {"en": "`+evil+`"}, "hosts": ["api.acme.dev"], "inject": {"query": "k"}}},
		"contributes": {"ui": {"bundle": "sha256:`+strings.Repeat("ab", 32)+`", "pages": [{"id": "stats", "title": {"en": "`+evil+`"}}]}}`)
	got := TextsOf(m)
	for what, text := range map[string]manifest.Text{
		"name": got.Name, "description": got.Description, "contacts": got.Contacts, "why": got.Why["users:grant"],
		"a secret's title": got.Secrets["key"].Title, "a secret's description": got.Secrets["key"].Description, "a page": got.Pages["stats"],
	} {
		if text["en"] != "Friend" {
			t.Errorf("%s: %q", what, text["en"])
		}
	}
	if got.Homepage != "https://acme.dev/a" {
		t.Errorf("homepage %q", got.Homepage)
	}
	for _, bad := range []string{"https://acme.dev@evil.dev/", "https://acme.dev/\u202egnp.exe", "https:///x", "https://acme.dev/" + strings.Repeat("a", 300)} {
		m.Homepage = bad
		if got := TextsOf(m).Homepage; got != "" {
			t.Errorf("homepage %q is linked to", got)
		}
	}
}

// A text the schema requires says something once clean: an invisible name is none.
func TestCheckManifestWords(t *testing.T) {
	const nothing = `{"en": "\u200b", "ru": "\u202e\u2800", "de": "Etwas"}`
	checkRules(t, "community", []rule{
		{"the name", `"name": ` + nothing, "manifest_invalid /name"},
		{"the description", `"description": ` + nothing, "manifest_invalid /description"},
		{"the why of contacts", `"contacts": {"window_days": 30, "why": ` + nothing + `}`, "manifest_invalid /contacts/why"},
		{"no why of contacts", `"contacts": {"window_days": 30}`, ""},
		{"a secret's title", `"secrets": {"key": {"title": ` + nothing + `}}`, "manifest_invalid /secrets/key/title"},
		{"a page's title", `"contributes": {"ui": {"bundle": "sha256:` + strings.Repeat("ab", 32) + `", "pages": [{"id": "a", "title": {"en": "A"}}, {"id": "b", "title": ` + nothing + `}]}}`,
			"manifest_invalid /contributes/ui/pages/1/title"},
		{"a field of the form", `"settings": {"type": "object", "properties": {"a": {"type": "string", "title": ` + nothing + `}}}`, "manifest_invalid /settings/properties/a/title"},
		{"a command of a later phase", `"contributes": {"bot": {"commands": [{"command": "a", "description": ` + nothing + `}]}}`, "manifest_invalid /contributes/bot/commands/0/description"},
		{"a button of the menu", `"contributes": {"bot": {"menu": [{"id": "a", "text": ` + nothing + `}]}}`, "manifest_invalid /contributes/bot/menu/0/text"},
		{"a channel", `"contributes": {"notify": {"channels": [{"id": "a", "title": ` + nothing + `, "address": "email"}]}}`, "manifest_invalid /contributes/notify/channels/0/title"},
		{"a name of a filler that is a letter", `"name": {"en": "\u3164"}`, "manifest_invalid /name"},
		{"a name of an emoji", `"name": {"en": "🎁"}`, ""},
	})
}
