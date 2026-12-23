package spec

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"mikan/internal/textutil"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The most characters of the author's words the panel shows in one place: of a name or a title,
// of the addon's description or a why, and of the help beside a field of the form, as long as
// the schema lets it be. A longer text is cut, and textCut says so.
const (
	titleMax     = 120
	paragraphMax = 500
	helpMax      = 2000
	textCut      = "…"
)

// homepageMax bounds the address of the project's page in bytes.
const homepageMax = 300

// Texts are the author's words of a manifest as the panel shows them to people (§3.2, §4.8):
// CleanText of each. A language whose text shows nothing is not there.
type Texts struct {
	Name, Description manifest.Text
	// Homepage is an https address to link to, "" without one fit for that.
	Homepage string
	// Contacts is why the addon wants its window of contacts, Why why it needs each scope.
	Contacts manifest.Text
	Why      map[string]manifest.Text
	// Secrets are the titles and descriptions of the secrets by name.
	Secrets map[string]SecretTexts
	// Pages are the titles of the pages of the admin by id.
	Pages map[string]manifest.Text
}

// SecretTexts are the author's words for the field of a secret in the form.
type SecretTexts struct {
	Title, Description manifest.Text
}

// TextsOf are the words of a manifest, installed or not.
func TextsOf(m *manifest.Manifest) Texts {
	t := Texts{
		Name: CleanText(m.Name, titleMax), Description: CleanText(m.Description, paragraphMax), Contacts: CleanText(m.Contacts.Why, paragraphMax),
		Why: make(map[string]manifest.Text, len(m.Permissions)), Secrets: make(map[string]SecretTexts, len(m.Secrets)),
	}
	if textutil.ValidLink(m.Homepage, textutil.LinkRules{MaxLen: homepageMax}) && !strings.ContainsFunc(m.Homepage, hidden) {
		t.Homepage = m.Homepage
	}
	for _, p := range m.Permissions {
		t.Why[p.Scope] = CleanWhy(p.Why)
	}
	for name, s := range m.Secrets {
		t.Secrets[name] = SecretTexts{Title: CleanText(s.Title, titleMax), Description: CleanText(s.Description, helpMax)}
	}
	if ui := m.Contributes.UI; ui != nil {
		t.Pages = make(map[string]manifest.Text, len(ui.Pages))
		for _, p := range ui.Pages {
			t.Pages[p.ID] = CleanText(p.Title, titleMax)
		}
	}
	return t
}

// CleanText is a text of an addon's author fit to stand among the panel's own: in each language
// one line of at most limit characters, without those that hide, or reorder what is around them. A
// language with nothing to read is left out.
// It is plain text still: whoever puts it into a page escapes it.
func CleanText(t manifest.Text, limit int) manifest.Text {
	out := make(manifest.Text, len(t))
	for lang, s := range t {
		if s = CleanLine(s, limit); readable(s) {
			out[lang] = s
		}
	}
	return out
}

// CleanWhy is what an addon says of a scope it wants, fit to be shown as the why of a manifest is
// (Texts.Why).
func CleanWhy(t manifest.Text) manifest.Text { return CleanText(t, paragraphMax) }

// marksMax is how many marks one letter carries: scripts put a few over and under it, and a pile
// of them is drawn over the lines around.
const marksMax = 4

// CleanLine is CleanText of a text in one language.
func CleanLine(s string, limit int) string {
	words := strings.FieldsFunc(s, unicode.IsSpace)
	line := make([]string, 0, len(words))
	for _, w := range words {
		marks := 0
		w = strings.Map(func(r rune) rune {
			switch {
			case hidden(r):
				return -1
			case !unicode.IsMark(r):
				marks = 0
				return r
			}
			if marks++; marks > marksMax {
				return -1
			}
			return r
		}, w)
		if w != "" {
			line = append(line, w)
		}
	}
	out := strings.Join(line, " ")
	if utf8.RuneCountInString(out) <= limit {
		return out
	}
	kept := []rune(out)[:max(0, limit-utf8.RuneCountInString(textCut))]
	return strings.TrimRight(string(kept), " ") + textCut
}

// hidden says whether a character is none to look at, or changes how others look: a control
// character (Cc), a format one (Cf), the bidi marks U+202A–202E and U+2066–2069 among them, a
// separator of lines or paragraphs, one that shows as nothing whatever the font, and U+FFFD,
// which stands for what was no text.
func hidden(r rune) bool {
	return r == utf8.RuneError || unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Other_Default_Ignorable_Code_Point)
}

// shown says whether a text has something to read in ru or en, one of which every text the schema
// requires has: a why of invisible characters explains nothing.
func shown(t manifest.Text) bool {
	return readable(t["ru"]) || readable(t["en"])
}

// blankPattern is the Braille pattern without dots: a symbol that looks like a space.
const blankPattern = '\u2800'

func readable(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return unicode.In(r, unicode.L, unicode.N, unicode.P, unicode.S) && r != blankPattern && !hidden(r)
	})
}
