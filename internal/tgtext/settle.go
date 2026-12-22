package tgtext

import (
	"cmp"
	"slices"
)

// maxEntities is how many entities of a message Telegram keeps. It passes over the rest in
// silence, and an address in a dropped "code" would then be made a link. So a text never has
// more: what is past the limit is plain text to the checks as it is to Telegram.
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
// common character holds the other.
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
	all := slices.Concat(quotes, solid, joined(styled, solid))
	slices.SortStableFunc(all, byPlace)
	return cut(all[:min(len(all), maxEntities)])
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

// joined are the styles, given in order, each as the longest runs it covers outside of code.
func joined(styled, solid []Entity) []Entity {
	var out []Entity
	code := slices.DeleteFunc(slices.Clone(solid), func(e Entity) bool { return e.Type != Code && e.Type != Pre })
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

// cut cuts the styles of entities where another entity begins, and where one that is no style
// ends.
func cut(entities []Entity) []Entity {
	var borders []int
	for _, e := range entities {
		borders = append(borders, e.Offset)
		if e.Type.layer() != styleLayer {
			borders = append(borders, e.end())
		}
	}
	slices.Sort(borders)
	var out []Entity
	for _, e := range entities {
		if e.Type.layer() == styleLayer {
			for _, border := range borders {
				if e.Offset < border && border < e.end() {
					head := e
					head.Length = border - e.Offset
					out = append(out, head)
					e.Offset, e.Length = border, e.end()-border
				}
			}
		}
		out = append(out, e)
	}
	slices.SortStableFunc(out, byPlace)
	return out
}
