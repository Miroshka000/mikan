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

// styles are the types of styleLayer.
var styles = []Type{Bold, Italic, Underline, Strikethrough, Spoiler}

// outward orders the entities of one range from the outer to the inner, as TDLib does
// (get_type_priority): so code around a whole link, or in it, is the one of them that stays.
var outward = []Type{Blockquote, ExpandableBlockquote, Pre, Code, TextLink, TextMention, DateTime,
	Bold, Italic, Underline, Strikethrough, Spoiler, CustomEmoji}

func byPlace(a, b Entity) int {
	if c := cmp.Or(cmp.Compare(a.Offset, b.Offset), cmp.Compare(b.Length, a.Length)); c != 0 {
		return c
	}
	return cmp.Compare(slices.Index(outward, a.Type), slices.Index(outward, b.Type))
}

// settle brings entities to the form Telegram gives them itself (TDLib, fix_entities), so that
// Telegram has nothing to drop from what it is sent, and nothing it would drop hides an address
// from the checks. Of two that may not share a character the one that begins first stays. A
// style is one entity however many pieces it was given in, and it is cut wherever anything else
// begins, or ends unless that is a style too. In the outcome one of any two entities with a
// common character holds the other. Past maxEntities styles go first, the last of them before
// the others: they are looks alone.
func settle(entities []Entity) []Entity {
	slices.SortStableFunc(entities, byPlace)
	var quotes, solid, styled []Entity
	for _, e := range entities {
		switch e.Type.layer() {
		case quoteLayer:
			quotes = addApart(quotes, e)
		case solidLayer:
			solid = addApart(solid, e)
		case styleLayer:
			styled = append(styled, e)
		}
	}
	solid = slices.DeleteFunc(solid, func(e Entity) bool { return crossesAny(e, quotes) })
	kept := slices.Concat(quotes, solid)
	slices.SortStableFunc(kept, byPlace)
	kept = kept[:min(len(kept), maxEntities)]
	runs := joined(styled, kept)
	runs = runs[:min(len(runs), maxEntities-len(kept))]
	out := cut(kept, runs)
	for len(out) > maxEntities {
		runs = runs[:len(runs)-1]
		out = cut(kept, runs)
	}
	return out
}

// addApart adds e to entities in order unless it shares a character with the last of them.
func addApart(entities []Entity, e Entity) []Entity {
	if n := len(entities); n > 0 && e.Offset < entities[n-1].end() {
		return entities
	}
	return append(entities, e)
}

// crossesAny: e stands partly in one of the quotes, given in order, or holds one.
func crossesAny(e Entity, quotes []Entity) bool {
	i := after(quotes, e.Offset)
	if i == len(quotes) || quotes[i].Offset >= e.end() {
		return false
	}
	return quotes[i].Offset > e.Offset || quotes[i].end() < e.end()
}

// after is the first of entities, which are in order and apart, that ends behind offset.
func after(entities []Entity, offset int) int {
	i, _ := slices.BinarySearchFunc(entities, offset, func(e Entity, offset int) int {
		if e.end() > offset {
			return 1
		}
		return -1
	})
	return i
}

// joined are the styles, given in order, as the longest runs each of them covers outside of the
// code among others, in order as well.
func joined(styled, others []Entity) []Entity {
	var out []Entity
	code := slices.DeleteFunc(slices.Clone(others), func(e Entity) bool { return e.Type != Code && e.Type != Pre })
	for _, style := range styles {
		var run Entity
		for _, e := range styled {
			if e.Type != style {
				continue
			}
			if run.Length > 0 && e.Offset <= run.end() {
				run.Length = max(run.end(), e.end()) - run.Offset
				continue
			}
			out = addOutside(out, run, code)
			run = e
		}
		out = addOutside(out, run, code)
	}
	slices.SortStableFunc(out, byPlace)
	return out
}

// addOutside adds to entities the parts of run outside of code, which is in order and apart.
func addOutside(entities []Entity, run Entity, code []Entity) []Entity {
	for i := after(code, run.Offset); run.Length > 0; i++ {
		part := run
		if i == len(code) || code[i].Offset >= run.end() {
			return append(entities, part)
		}
		if part.Length = code[i].Offset - run.Offset; part.Length > 0 {
			entities = append(entities, part)
		}
		run.Offset, run.Length = code[i].end(), run.end()-code[i].end()
	}
	return entities
}

// cut cuts the runs of styles where one of them begins and where one of the others begins or
// ends, and puts all in order.
func cut(others, runs []Entity) []Entity {
	var borders []int
	for _, e := range others {
		borders = append(borders, e.Offset, e.end())
	}
	for _, e := range runs {
		borders = append(borders, e.Offset)
	}
	slices.Sort(borders)
	out := slices.Clone(others)
	for _, e := range runs {
		for _, border := range borders {
			if e.Offset < border && border < e.end() {
				head := e
				head.Length = border - e.Offset
				out = append(out, head)
				e.Offset, e.Length = border, e.end()-border
			}
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, byPlace)
	return out
}

// uncut puts the pieces of every style together again.
func uncut(entities []Entity) []Entity {
	var others, styled []Entity
	for _, e := range entities {
		if e.Type.layer() == styleLayer {
			styled = append(styled, e)
		} else {
			others = append(others, e)
		}
	}
	return append(others, joined(styled, nil)...)
}
