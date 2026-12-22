package tgtext

import (
	"cmp"
	"slices"
)

// maxEntities is how many entities of a message Telegram keeps. The limit is not documented,
// but known to those who write to it (python-telegram-bot, MessageLimit.MESSAGE_ENTITIES).
// Telegram passes over the rest in silence, and an address in a "code" it passed over would
// become a link. So a text never has more, in the most pieces it may be sent in, and what is
// past the limit is plain text to the checks as well.
const maxEntities = 100

// layer tells what an entity may stand in and hold, by the rules of the Bot API. A quotation
// holds anything but a quotation. Solid entities hold no other, code and pre do not even stand
// in a style. A style holds and stands in anything else.
type layer int

const (
	styleLayer layer = iota
	solidLayer
	quoteLayer
)

func (t Type) layer() layer {
	switch t {
	case Blockquote, ExpandableBlockquote:
		return quoteLayer
	case Bold, Italic, Underline, Strikethrough, Spoiler:
		return styleLayer
	}
	return solidLayer
}

// outward orders the entities of one range from the outer to the inner, as TDLib does
// (get_type_priority): so code around a whole link, or in it, is the one of them that stays.
// The last place is for a type that is none of these.
var outward = []Type{Blockquote, ExpandableBlockquote, Pre, Code, TextLink, TextMention, DateTime,
	Bold, Italic, Underline, Strikethrough, Spoiler, CustomEmoji, ""}

// span is an entity while it is being settled: where it lies, its type by the place in outward,
// and where in the list it came from the rest of it is. A text may bring thousands, and these
// are light to sort.
type span struct {
	start, end int // in UTF-16 units
	kind       int
	from       int
}

func spansOf(entities []Entity) []span {
	out := make([]span, len(entities))
	for i := range entities {
		e := &entities[i]
		kind := slices.Index(outward, e.Type)
		if kind < 0 {
			kind = len(outward) - 1
		}
		out[i] = span{start: e.Offset, end: e.Offset + e.Length, kind: kind, from: i}
	}
	return out
}

func entitiesAt(spans []span, entities []Entity) []Entity {
	var out []Entity
	for _, s := range spans {
		e := entities[s.from]
		e.Offset, e.Length = s.start, s.end-s.start
		out = append(out, e)
	}
	return out
}

func (s span) layer() layer { return outward[s.kind].layer() }

func byPlace(a, b span) int {
	return cmp.Or(cmp.Compare(a.start, b.start), cmp.Compare(b.end, a.end), cmp.Compare(a.kind, b.kind), cmp.Compare(a.from, b.from))
}

// settle brings entities to the form Telegram gives them itself (TDLib, fix_entities), so that
// Telegram has nothing to drop from what it is sent, and nothing it would drop hides an address
// from the checks. Of two that may not share a character the one that begins first stays. A
// style is one entity however many pieces it was given in, and it is cut wherever anything else
// begins, or ends unless that is a style too. In the outcome one of any two entities with a
// common character holds the other. Past maxEntities styles go first, the last of them before
// the others: they are looks alone.
func settle(entities []Entity) []Entity {
	spans := spansOf(entities)
	slices.SortFunc(spans, byPlace)
	var quotes, solid, styled []span
	for _, s := range spans {
		switch s.layer() {
		case quoteLayer:
			quotes = addApart(quotes, s)
		case solidLayer:
			solid = addApart(solid, s)
		case styleLayer:
			styled = append(styled, s)
		}
	}
	solid = slices.DeleteFunc(solid, func(s span) bool { return crossesAny(s, quotes) })
	kept := slices.Concat(quotes, solid)
	slices.SortFunc(kept, byPlace)
	kept = kept[:min(len(kept), maxEntities)]
	runs := joined(styled, kept)
	runs = runs[:min(len(runs), maxEntities-len(kept))]
	out := cut(kept, runs)
	for len(out) > maxEntities {
		runs = runs[:len(runs)-1]
		out = cut(kept, runs)
	}
	return entitiesAt(out, entities)
}

// addApart adds s to spans in order unless it shares a character with the last of them.
func addApart(spans []span, s span) []span {
	if n := len(spans); n > 0 && s.start < spans[n-1].end {
		return spans
	}
	return append(spans, s)
}

// crossesAny: s stands partly in one of the quotes, which are in order and apart, or holds one.
func crossesAny(s span, quotes []span) bool {
	i := after(quotes, s.start)
	if i == len(quotes) || quotes[i].start >= s.end {
		return false
	}
	return quotes[i].start > s.start || quotes[i].end < s.end
}

// after is the first of spans, which are in order and apart, that ends behind offset.
func after(spans []span, offset int) int {
	i, _ := slices.BinarySearchFunc(spans, offset, func(s span, offset int) int {
		if s.end > offset {
			return 1
		}
		return -1
	})
	return i
}

// joined are the styles, given in order, as the longest runs each of them covers outside of the
// code among others, in order as well.
func joined(styled, others []span) []span {
	code := slices.DeleteFunc(slices.Clone(others), func(s span) bool {
		return outward[s.kind] != Code && outward[s.kind] != Pre
	})
	open := make([]span, len(outward)) // the run of every style that is not over yet
	var out []span
	for _, s := range styled {
		run := &open[s.kind]
		if run.end > 0 && s.start <= run.end {
			run.end = max(run.end, s.end)
			continue
		}
		out = addOutside(out, *run, code)
		*run = s
	}
	for _, run := range open {
		out = addOutside(out, run, code)
	}
	slices.SortFunc(out, byPlace)
	return out
}

// addOutside adds to spans the parts of run outside of code, which is in order and apart.
func addOutside(spans []span, run span, code []span) []span {
	for i := after(code, run.start); run.start < run.end; i++ {
		if i == len(code) || code[i].start >= run.end {
			return append(spans, run)
		}
		if part := run; run.start < code[i].start {
			part.end = code[i].start
			spans = append(spans, part)
		}
		run.start = code[i].end
	}
	return spans
}

// cut cuts the runs of styles where one of them begins and where one of the others begins or
// ends, and puts all in order.
func cut(others, runs []span) []span {
	var borders []int
	for _, s := range others {
		borders = append(borders, s.start, s.end)
	}
	for _, s := range runs {
		borders = append(borders, s.start)
	}
	slices.Sort(borders)
	out := slices.Clone(others)
	for _, s := range runs {
		for _, border := range borders {
			if head := s; s.start < border && border < s.end {
				head.end = border
				out = append(out, head)
				s.start = border
			}
		}
		out = append(out, s)
	}
	slices.SortFunc(out, byPlace)
	return out
}

// uncut puts the pieces of every style together again.
func uncut(entities []Entity) []Entity {
	var others, styled []span
	for _, s := range spansOf(entities) {
		if s.layer() == styleLayer {
			styled = append(styled, s)
		} else {
			others = append(others, s)
		}
	}
	return entitiesAt(append(others, joined(styled, nil)...), entities)
}
