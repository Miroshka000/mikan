package tgtext

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// sample is a line of testdata/telegram: a text as a bot sends it, in a mode or with
// entities, and what comes of it. record sends the same lines to Telegram itself.
type sample struct {
	Mode string   `json:"mode"`
	Text string   `json:"text"`
	Sent []Entity `json:"sent"`

	// What is expected: Plain only where it differs from Text, Entities as shown gives them.
	Plain    *string  `json:"plain"`
	Entities []string `json:"entities"`
	Error    string   `json:"error"`
}

func (s sample) read() (Text, error) {
	if s.Sent != nil {
		return FromEntities(s.Text, s.Sent)
	}
	return Parse(Mode(s.Mode), s.Text)
}

func samplesOf(t testing.TB, path string) []sample {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []sample
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return out
}

// allSamples are the lines of every file of testdata/telegram.
func allSamples(t testing.TB) []sample {
	t.Helper()
	paths, err := filepath.Glob("testdata/telegram/*.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no samples: %v", err)
	}
	var out []sample
	for _, p := range paths {
		out = append(out, samplesOf(t, p)...)
	}
	return out
}

// shown writes entities the way the samples do: the type, the offset, the length and whatever
// else is set.
func shown(entities []Entity) []string {
	out := make([]string, 0, len(entities))
	for _, e := range entities {
		s := fmt.Sprintf("%s %d %d", e.Type, e.Offset, e.Length)
		if e.URL != "" {
			s += " " + e.URL
		}
		if e.User.ID != 0 {
			s += fmt.Sprintf(" %d", e.User.ID)
		}
		if e.Language != "" {
			s += " " + e.Language
		}
		if e.CustomEmojiID != "" {
			s += " " + e.CustomEmojiID
		}
		if e.UnixTime != 0 {
			s += fmt.Sprintf(" %d", e.UnixTime)
		}
		if e.DateTimeFormat != "" {
			s += " " + e.DateTimeFormat
		}
		out = append(out, s)
	}
	return out
}

func TestSamples(t *testing.T) {
	for _, name := range []string{"plain", "html", "markdown_v2", "markdown", "entities"} {
		for i, s := range samplesOf(t, "testdata/telegram/"+name+".json") {
			t.Run(fmt.Sprintf("%s/%d", name, i), func(t *testing.T) {
				got, err := s.read()
				if s.Error != "" {
					if err == nil || err.Error() != s.Error {
						t.Fatalf("%q: error %v,\nwant %s", s.Text, err, s.Error)
					}
					return
				}
				if err != nil {
					t.Fatalf("%q: %v", s.Text, err)
				}
				plain := s.Text
				if s.Plain != nil {
					plain = *s.Plain
				}
				if got.Plain != plain {
					t.Errorf("%q: text %q,\nwant %q", s.Text, got.Plain, plain)
				}
				if entities := shown(got.Entities); !slices.Equal(entities, s.Entities) {
					t.Errorf("%q: entities\n  %s\nwant\n  %s", s.Text, strings.Join(entities, "\n  "), strings.Join(s.Entities, "\n  "))
				}
			})
		}
	}
}
