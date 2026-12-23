package chats

import (
	"errors"
	"testing"
)

// A chat is named by its number, its public name or a link to it or to a message there; a link that
// names no chat is refused.
func TestParseRef(t *testing.T) {
	for ref, want := range map[string]string{
		"-1001234567890": "-1001234567890", " 5550123 ": "5550123", "@Acme_News": "@Acme_News",
		"https://t.me/acme_news": "@acme_news", "t.me/acme_news/15?single": "@acme_news", "https://telegram.me/acme_news#x": "@acme_news",
		"https://t.me/s/acme_news": "@acme_news", "https://t.me/c/1234567890/12/345": "-1001234567890",
		"https://t.me/+AbCdEfGh": "", "https://t.me/joinchat/AbCd": "", "https://t.me/addlist/AbCd": "", "https://t.me/c/-5/1": "", "https://t.me/c/x": "",
		"https://evil.dev/t.me/acme": "", "https://t.me.evil.dev/acme": "", "acme_news": "", "@": "", "@a b": "", "-0": "", "": "", "t.me/": "",
	} {
		got, err := parseRef(ref)
		if got != want || (want == "") != errors.Is(err, ErrRef) {
			t.Errorf("%q: %q %v, want %q", ref, got, err, want)
		}
	}
}
