package bottext

import (
	"errors"
	"strings"
	"testing"
)

// The built-in text is there in both languages: what the admin panel shows for an empty field
// (DefaultTexts), with the link in it and without a dash.
func TestReissuedTexts(t *testing.T) {
	for _, lang := range []string{"ru", "en"} {
		s := DefaultTexts(lang).Reissued
		if s == "" || !strings.Contains(s, "{link}") || !strings.Contains(s, "{name}") || strings.ContainsAny(s, "—–") {
			t.Errorf("%s: %q", lang, s)
		}
	}
	if DefaultTexts("ru").Reissued == DefaultTexts("en").Reissued {
		t.Error("one text for both languages")
	}
}

// The admin's text of the new link is held to the length of the other texts.
func TestReissuedTextLength(t *testing.T) {
	cfg := Default("ru")
	cfg.Texts.Reissued = strings.Repeat("я", maxText)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("%d characters: %v", maxText, err)
	}
	cfg.Texts.Reissued += "я"
	if err := cfg.Validate(); !errors.Is(err, ErrText) {
		t.Fatalf("%d characters: %v", maxText+1, err)
	}
}
