package addons

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/release"
)

// What a source file says: its title, the key that signed it, and the entries that may be
// installed, each checked and cleaned.

// sourceFile is what a source's document has beside its entries: a title, and the public key
// its signature must verify with. A catalog lists its entries under adapters (as the official
// one does, whose own "version" is a number); a file without that is one entry.
type sourceFile struct {
	Title    string          `json:"title"`
	Key      string          `json:"key"`
	Adapters json.RawMessage `json:"adapters"`
}

var validVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._+-]{0,63}$`)

// cleanText keeps what is readable and short: a source's words are shown to the admin, and
// the page is never handed more than it can show.
func cleanText(t Text, maxRunes int) Text {
	out := Text{}
	// The same languages survive every time: the ones the page shows first, then by name.
	langs := slices.Sorted(maps.Keys(t))
	slices.SortStableFunc(langs, func(a, b string) int { return langRank(a) - langRank(b) })
	for _, lang := range langs {
		if len(out) >= 8 {
			break
		}
		if len(lang) == 0 || len(lang) > 8 {
			continue
		}
		s := strings.Map(func(r rune) rune {
			if r == '\n' || r == '\t' || !unicode.IsControl(r) && r != utf8.RuneError {
				return r
			}
			return -1
		}, t[lang])
		if r := []rune(s); len(r) > maxRunes {
			s = string(r[:maxRunes])
		}
		if s = strings.TrimSpace(s); s != "" {
			out[lang] = s
		}
	}
	return out
}

func langRank(l string) int {
	switch l {
	case "en":
		return 0
	case "ru":
		return 1
	}
	return 2
}

// checkSourceEntry says why a source's entry cannot be installed, "" when it can; on success
// it leaves the entry clean. A source offers protocol 2 addons only (no payment adapter: it
// would decide where money goes), pinned by digest: no tag a source could move.
func checkSourceEntry(e *Entry, panelVersion string) string {
	switch {
	case !ValidID(e.ID):
		return "id_invalid"
	case e.ID == OfficialBotID:
		return "id_taken"
	case e.Kind == KindPayment || e.Protocol == Protocol:
		return "payment"
	case e.Protocol != Protocol2 || !e.normalize():
		return "invalid"
	case !ValidImage(e.Image) || !spec.PublicRegistry(e.Image):
		return "image_invalid"
	case !release.ValidDigest(e.Digest):
		return "digest_invalid"
	case !validVersion.MatchString(e.Version):
		return "version_invalid"
	case e.MinPanel != "" && panelVersion != "dev" && release.Newer(e.MinPanel, panelVersion):
		return "min_panel"
	}
	e.Name, e.Description = cleanText(e.Name, 80), cleanText(e.Description, 500)
	// The page links it: a scheme other than https must not reach the link.
	if u, err := url.Parse(e.Homepage); err != nil || u.Scheme != "https" || u.Host == "" || len(e.Homepage) > 300 {
		e.Homepage = ""
	}
	return ""
}

// parseSourceDoc reads a source file and checks the signature, when there is one, against
// the key the file names. It returns the key the file is signed with ("" unsigned).
func (m *Manager) parseSourceDoc(data []byte, sig []byte, fallbackTitle, pinKey string) (SourceDoc, error) {
	var f sourceFile
	if err := json.Unmarshal(data, &f); err != nil {
		return SourceDoc{}, fmt.Errorf("%w: %v", ErrSourceBadAnswer, err)
	}
	doc := SourceDoc{Title: cleanLine(f.Title, 60)}
	if doc.Title == "" {
		doc.Title = fallbackTitle
	}
	if sig != nil {
		key, err := sourceSigner(data, sig, pinKey, f.Key)
		if err != nil {
			return SourceDoc{}, err
		}
		doc.Key = key
	}
	entries, err := sourceEntries(data, f)
	if err != nil {
		return SourceDoc{}, err
	}
	m.takeEntries(&doc, entries)
	return doc, nil
}

// sourceSigner is the key, in base64, that signed data with sig. A signature names no key: it
// is checked against the one the admin holds (pinKey: given on add, or pinned), else the one
// the file declares (fileKey). A file signed by another key than the pinned one comes out with
// that key, for FetchSource to call it a change.
func sourceSigner(data, sig []byte, pinKey, fileKey string) (string, error) {
	for _, k := range []string{pinKey, fileKey} {
		if p, ok := ParseSourceKey(k); ok && release.Verify(data, string(sig), p) == nil {
			return base64.StdEncoding.EncodeToString(p), nil
		}
	}
	if pinKey == "" && fileKey == "" {
		return "", ErrSourceKeyNeeded
	}
	return "", ErrSourceSignature
}

// sourceEntries are the entries of a source file: its list of adapters, or the file itself as
// its one entry.
func sourceEntries(data []byte, f sourceFile) ([]Entry, error) {
	if f.Adapters != nil {
		var entries []Entry
		if err := json.Unmarshal(f.Adapters, &entries); err != nil {
			return nil, fmt.Errorf("%w: adapters: %v", ErrSourceBadAnswer, err)
		}
		return entries, nil
	}
	var e Entry
	if err := json.Unmarshal(data, &e); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSourceBadAnswer, err)
	}
	return []Entry{e}, nil
}

// takeEntries puts into doc the entries that can be installed, MaxSourceEntries at most and
// each id once; the others go among the skipped with the reason.
func (m *Manager) takeEntries(doc *SourceDoc, entries []Entry) {
	seen := map[string]bool{}
	for _, e := range entries {
		if len(doc.Entries) >= MaxSourceEntries {
			doc.Skipped = append(doc.Skipped, SourceSkip{ID: skipID(e.ID), Reason: "too_many"})
			continue
		}
		if reason := checkSourceEntry(&e, m.version); reason != "" {
			doc.Skipped = append(doc.Skipped, SourceSkip{ID: skipID(e.ID), Reason: reason})
			continue
		}
		if seen[e.ID] {
			doc.Skipped = append(doc.Skipped, SourceSkip{ID: e.ID, Reason: "duplicate"})
			continue
		}
		seen[e.ID] = true
		doc.Entries = append(doc.Entries, e)
	}
}

// skipID is an id as shown in a skipped list: short and printable, whatever the source wrote.
func skipID(id string) string { return cleanLine(id, 40) }

func cleanLine(s string, maxRunes int) string {
	s = strings.Join(strings.FieldsFunc(s, unicode.IsControl), " ")
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[:maxRunes])
	}
	return strings.TrimSpace(s)
}
