package credscan

import (
	"encoding/json"
	"iter"
	"slices"
	"strconv"
	"strings"
)

// jsonSpace is what may stand between the tokens of JSON.
const jsonSpace = " \t\r\n"

// numberChars are those of a number of JSON.
var numberChars = charsOf("0-9+.eE-")

// isJSON: text is an object, an array or a string of JSON. A number or a word alone is a text
// like any other.
func isJSON(text string) bool {
	start := strings.TrimLeft(text, jsonSpace)
	return start != "" && strings.IndexByte(`{["`, start[0]) >= 0 && json.Valid([]byte(text))
}

// token is a string of a text of JSON, without its quotes, or a number of it.
type token struct {
	span
	number bool
	name   bool // the name of an object's field
}

// tokens yields the strings and the numbers of text, which is valid JSON, in their order.
func tokens(text string) iter.Seq[token] {
	return func(yield func(token) bool) {
		for i := 0; i < len(text); {
			t := token{span: span{i, i}}
			switch c := text[i]; {
			case c == '"':
				t.from = i + 1
				t.to = stringEnd(text, t.from)
				i = t.to + 1
				t.name = strings.HasPrefix(strings.TrimLeft(text[i:], jsonSpace), ":")
			case c == '-' || digits[c]:
				t.number = true
				t.to = i + numberChars.lead(text[i:], len(text))
				i = t.to
			default:
				i++
				continue
			}
			if !yield(t) {
				return
			}
		}
	}
}

// stringEnd is where the quote stands that closes the string whose first character is at from.
func stringEnd(text string, from int) int {
	for text[from] != '"' {
		if text[from] == '\\' {
			from++
		}
		from++
	}
	return from
}

// whatSays is what a string of JSON says, written without its quotes.
func whatSays(written string) *reading {
	whole := &reading{text: written}
	if said := whole.undone(backslashEscape); said != nil {
		return said
	}
	return whole
}

// inTokens are the edits that take parts out of a text of JSON and leave it JSON: whole escapes of
// a string, a whole number. ok is false when a part reaches past the string or the number it
// begins in.
func inTokens(text string, parts spans) (edits []edit, ok bool) {
	for t := range tokens(text) {
		if len(parts) == 0 {
			break
		}
		if parts[0].from < t.from {
			return nil, false
		}
		var cut spans
		for len(parts) > 0 && parts[0].from < t.to {
			if parts[0].to > t.to {
				return nil, false
			}
			cut.add(parts[0])
			parts = parts[1:]
		}
		if len(cut) > 0 && t.number {
			edits = append(edits, edit{t.span, quotedMarker})
			continue
		}
		cut.wholeEscapes(text, t.span)
		edits = append(edits, cut.marked()...)
	}
	return edits, len(parts) == 0
}

// wholeEscapes draws the parts out to the ends of the escapes they cut through in within, the
// string of JSON they are in.
func (s *spans) wholeEscapes(text string, within span) {
	if len(*s) == 0 {
		return
	}
	text = text[:within.to]
	for from := within.from; ; {
		at, size, _ := escape(backslashEscape).next(text, from)
		if size == 0 {
			return
		}
		from = at + size
		if part := (span{at, from}); s.overlap(part) {
			s.add(part)
		}
	}
}

// field is the name of an object's field that edits change.
type field struct {
	end  int    // where in the text the name ends
	name string // what it says after them
}

// apart tells the fields of a text of JSON apart again whose names lost to edits what told them
// apart: a name like one the text has gets a number after it.
func apart(text string, edits []edit) []edit {
	var changed []field
	taken := map[string]bool{}
	rest := edits
	for t := range tokens(text) {
		for len(rest) > 0 && rest[0].from < t.from {
			rest = rest[1:]
		}
		var own []edit
		for ; len(rest) > 0 && rest[0].from < t.to; rest = rest[1:] {
			own = append(own, edit{rest[0].past(-t.from), rest[0].with})
		}
		if !t.name {
			continue
		}
		name := whatSays(apply(text[t.from:t.to], own)).text
		if len(own) > 0 {
			changed = append(changed, field{t.to, name})
		} else if strings.Contains(name, Marker) {
			taken[name] = true
		}
	}
	return slices.SortedStableFunc(slices.Values(append(edits, numbers(changed, taken)...)), func(a, b edit) int { return a.from - b.from })
}

// numbers are the edits that put a number after each of the names changed that is taken, from 2
// on.
func numbers(changed []field, taken map[string]bool) []edit {
	var edits []edit
	last := map[string]int{}
	for _, f := range changed {
		name, number := f.name, ""
		for taken[name] {
			last[f.name]++
			number = " #" + strconv.Itoa(last[f.name]+1)
			name = f.name + number
		}
		taken[name] = true
		if number != "" {
			edits = append(edits, edit{span{f.end, f.end}, number})
		}
	}
	return edits
}
