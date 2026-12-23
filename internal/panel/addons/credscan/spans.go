package credscan

import (
	"slices"
	"sort"
	"strings"
)

// span is a part of a text, from its first byte to the one past its last.
type span struct{ from, to int }

// past is the span in a text that has offset bytes more before it.
func (s span) past(offset int) span { return span{s.from + offset, s.to + offset} }

// spans are parts of one text in their order, no two of them touching.
type spans []span

// add puts one more part in, made one with those it touches.
func (s *spans) add(part span) {
	first := sort.Search(len(*s), func(i int) bool { return (*s)[i].to >= part.from })
	last := first
	for ; last < len(*s) && (*s)[last].from <= part.to; last++ {
		part.from, part.to = min(part.from, (*s)[last].from), max(part.to, (*s)[last].to)
	}
	*s = slices.Replace(*s, first, last, part)
}

// cover: the whole of part is in one of the spans.
func (s spans) cover(part span) bool {
	i := sort.Search(len(s), func(i int) bool { return s[i].to >= part.to })
	return i < len(s) && s[i].from <= part.from
}

// overlap: a character of part is in one of the spans.
func (s spans) overlap(part span) bool {
	i := sort.Search(len(s), func(i int) bool { return s[i].to > part.from })
	return i < len(s) && s[i].from < part.to
}

// marked are the edits that put a Marker in place of each of the spans.
func (s spans) marked() []edit {
	edits := make([]edit, len(s))
	for i, part := range s {
		edits[i] = edit{part, Marker}
	}
	return edits
}

// edit puts with in place of a part of a text; where the part has no length, it is put in.
type edit struct {
	span
	with string
}

// apply is text with edits made, which are in their order and do not overlap.
func apply(text string, edits []edit) string {
	var b strings.Builder
	from := 0
	for _, e := range edits {
		b.WriteString(text[from:e.from])
		b.WriteString(e.with)
		from = e.to
	}
	b.WriteString(text[from:])
	return b.String()
}
