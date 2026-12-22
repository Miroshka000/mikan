package credscan

import (
	"encoding/json"
	"slices"
	"strings"

	"mikan/internal/panel/secure"
)

// Marker stands in an addon's data for a credential of the panel's taken out of it (§16.6).
const Marker = "<removed: panel credential>"

// quotedMarker is Marker as a string of JSON, for a number or a whole document of it.
const quotedMarker = `"` + Marker + `"`

const (
	// keyMarker and keyMarkerRandom letters and digits after it stand for a credential in the name
	// of a key of an addon's store, which takes neither spaces nor "<" (addonkv.ValidKey). Together
	// they are longer than maxBotSecret: after the id of a user and a colon, "123456789:", a
	// shorter mark would have the shape of a bot's token.
	keyMarker       = "removed-panel-credential-"
	keyMarkerRandom = 16
	// maxKey is the longest name of such a key.
	maxKey = 256
)

// maxPasses is how many times over a value is gone through. Past the first pass there is
// something to find only where a credential stood right beside another.
const maxPasses = 5

// Removed is a credential Redact took out: what it was and how many times it was there, never
// the credential itself.
type Removed struct {
	Kind Kind
	// APIKeyHash tells the API keys of a value apart, for the panel to say which of its own to
	// revoke: the hex sha256 of the key, as api_keys keeps it. "" for the other kinds.
	APIKeyHash string
	Count      int
}

// Redact takes the credentials out of a value an addon kept in the panel, those Scan finds in it
// with s, and puts a Marker in place of each; removed says what they were, nil when there were
// none, and then clean is value itself. s are the secrets LoadSecrets read for value, given to it
// as the same []byte. After it Scan finds nothing in clean.
//
// All else stays byte for byte. JSON stays JSON: in a string, and in JSON inside a string, the
// credential alone goes; a number becomes a string; of the names of fields that become the same
// the second gets " #2" after it, and so on. Of an address under the subscriptions' path nothing
// stays, and of a credential that is one only once its %XX, base64 or hex is decoded nothing of
// the stretch it is encoded in. A value that is no text (isBinary) keeps its length: the Marker is
// cut short or drawn out with spaces.
//
// A value past a limit of the scan was not checked to its end: it is replaced whole, and
// KindTooLarge is among removed.
func Redact(value []byte, s PanelSecrets) (clean []byte, removed []Removed) {
	text := string(value)
	r := redaction{secrets: s, json: json.Valid(value), binary: isBinary(text)}
	left, ok := r.clean(text)
	if !ok {
		left = r.whole(text)
	}
	if r.removed == nil {
		return value, nil
	}
	return []byte(left), r.removed
}

// RedactKey is Redact for the name of a key of an addon's store. What stands for a credential in it
// is different each time, so that keys told apart by one stay apart.
func RedactKey(key string, s PanelSecrets) (clean string, removed []Removed) {
	r := redaction{secrets: s}
	clean, ok := r.clean(key)
	if !ok {
		clean = r.whole(key)
	}
	if r.removed == nil {
		return key, nil
	}
	parts := strings.Split(clean, Marker)
	clean = parts[0]
	for _, part := range parts[1:] {
		clean += keyMarker + secure.Token(keyMarkerRandom) + part
	}
	if len(clean) > maxKey {
		clean = keyMarker + secure.Token(keyMarkerRandom)
	}
	return clean, r.removed
}

// redaction takes the credentials out of one value.
type redaction struct {
	secrets      PanelSecrets
	json, binary bool    // what the value is
	seen         lookups // of the pass under way
	again        bool    // the pass is not the first
	tooLarge     bool
	removed      []Removed
}

// clean is text with a Marker in place of each credential; ok is false when text was not checked
// to its end or is not clean after maxPasses.
func (r *redaction) clean(text string) (clean string, ok bool) {
	for pass := range maxPasses {
		if len(text) > MaxString {
			return "", false
		}
		r.seen, r.again = newLookups(true), pass > 0
		edits := r.edits(text, r.json)
		if r.tooLarge {
			return "", false
		}
		if len(edits) == 0 {
			return text, true
		}
		if r.binary {
			keepLength(edits)
		}
		text = apply(text, edits)
	}
	return "", false
}

// whole is what stands for a value that could not be cleaned part by part.
func (r *redaction) whole(text string) string {
	r.count(KindTooLarge, "")
	all := []edit{{span{0, len(text)}, Marker}}
	if r.json {
		all[0].with = quotedMarker
	}
	if r.binary {
		keepLength(all)
	}
	return apply(text, all)
}

// keepLength makes what edits put into a text as long as what it stands for.
func keepLength(edits []edit) {
	for i, e := range edits {
		before, after, _ := strings.Cut(e.with, Marker)
		edits[i].with = fit(before, after, e.to-e.from)
	}
}

// fit is a Marker between before and after, cut short or drawn out with spaces to n bytes in all.
// One cut short is closed all the same: a letter at its end would make a word with what stands
// beside it.
func fit(before, after string, n int) string {
	n -= len(before) + len(after)
	if n < len(Marker) {
		last := len(Marker) - 1
		return before + Marker[:max(0, n-1)] + Marker[last:last+min(1, max(0, n))] + after
	}
	return before + Marker + strings.Repeat(" ", n-len(Marker)) + after
}

// count counts a credential among the removed.
func (r *redaction) count(kind Kind, apiKeyHash string) {
	i := slices.IndexFunc(r.removed, func(c Removed) bool { return c.Kind == kind && c.APIKeyHash == apiKeyHash })
	if i < 0 {
		i = len(r.removed)
		r.removed = append(r.removed, Removed{Kind: kind, APIKeyHash: apiKeyHash})
	}
	r.removed[i].Count++
}

// edits are those that take the credentials out of text: a value, or what a string of the JSON it
// is says.
func (r *redaction) edits(text string, asJSON bool) []edit {
	var edits []edit
	if asJSON {
		edits = r.inStrings(text)
	}
	found := cuts{text: text, binary: isBinary(text)}
	for _, e := range edits {
		if e.from < e.to {
			found.within.add(e.span)
		}
	}
	for rd := range readings(text, asJSON) {
		for _, h := range r.secrets.hits(rd, r.seen) {
			r.take(&found, rd, h)
		}
	}
	if !asJSON {
		return found.parts.marked()
	}
	if len(found.parts) > 0 {
		for _, part := range found.within {
			found.parts.add(part)
		}
		var ok bool
		if edits, ok = inTokens(text, found.parts); !ok {
			r.tooLarge = true
			return nil
		}
	}
	if r.binary || len(edits) == 0 {
		return edits
	}
	return apart(text, edits)
}

// inStrings are the edits that take the credentials out of the strings and the numbers of a text
// of JSON, each read as what it says.
func (r *redaction) inStrings(text string) []edit {
	var edits []edit
	for t := range tokens(text) {
		written := text[t.from:t.to]
		if len(written) < shortest {
			continue
		}
		if t.number {
			if len(r.edits(written, false)) > 0 {
				edits = append(edits, edit{t.span, quotedMarker})
			}
			continue
		}
		said := whatSays(written)
		for _, e := range r.edits(said.text, isJSON(said.text)) {
			edits = append(edits, edit{said.source(e.span).past(t.from), jsonEscaper.Replace(e.with)})
		}
	}
	return edits
}

// jsonEscaper writes what an edit puts into a string of JSON: of the characters a string must
// have escaped, only the quotes around a Marker are ever in it.
var jsonEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`)

// cuts are what of a text is to be cut out.
type cuts struct {
	text   string
	binary bool
	within spans // found in the strings of the JSON it is
	parts  spans // found in the text itself
	found  spans // the credentials alone in parts, without what goes with them
	keys   map[apiKeyAt]struct{}
}

// apiKeyAt is an API key found at a part of a text.
type apiKeyAt struct {
	span
	hash string
}

// take puts a credential found in a reading of the text among its parts to cut, and counts it
// unless it was found before: in another reading, in the string it is in, or as a part of a
// larger one, a token in its link say. An API key in a link is still told.
func (r *redaction) take(c *cuts, rd *reading, h hit) {
	at := rd.source(h.span)
	if c.within.cover(at) {
		return
	}
	if h.kind == KindTooLarge {
		if !r.again {
			r.tooLarge = true
			return
		}
		// What is left of a word a credential was cut from, and not asked about: it goes too.
		c.parts.add(besideMarkers(c.text, at))
		return
	}
	known := c.found.cover(at)
	hash := ""
	if h.kind == KindAPIKey {
		hash = secure.SHA256Hex(rd.text[h.from:h.to])
		_, known = c.keys[apiKeyAt{at, hash}]
		if c.keys == nil {
			c.keys = map[apiKeyAt]struct{}{}
		}
		c.keys[apiKeyAt{at, hash}] = struct{}{}
	}
	if !known {
		r.count(h.kind, hash)
		c.found.add(at)
	}
	if !c.binary && !c.parts.cover(at) {
		switch {
		case rd.percent:
			at = stretch(c.text, at, addressStretch)
		case rd.code != nil:
			at = stretch(c.text, at, rd.code)
			at.to += padding.lead(c.text[at.to:], len(c.text))
		}
	}
	c.parts.add(besideMarkers(c.text, at))
}

// besideMarkers is part with the Markers right beside it, so that one stands for all.
func besideMarkers(text string, part span) span {
	part.from = len(strings.TrimSuffix(text[:part.from], Marker))
	part.to = len(text) - len(strings.TrimPrefix(text[part.to:], Marker))
	return part
}

// addressStretch are the characters a stretch of %XX goes on with: of the visible ones of ASCII
// all but quotes, angle brackets and the backslash.
var addressStretch = charsOf("!#-&(-;=?-[]-_a-~")

// stretch is part drawn out over the characters of the set around it: half an encoded address or
// half of base64 is of no use to an addon. A backslash before them is an escape's, whose letter is
// none of them.
func stretch(text string, part span, set *chars) span {
	from := part.from
	for from > 0 && set[text[from-1]] {
		from--
	}
	if from > 0 && text[from-1] == '\\' {
		if _, size := backslashEscape(text[from-1:]); size > 0 {
			from = min(from-1+size, part.from)
		}
	}
	return span{from, part.to + set.lead(text[part.to:], len(text))}
}
