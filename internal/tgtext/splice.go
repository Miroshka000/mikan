package tgtext

import (
	"cmp"
	"slices"
	"sort"
	"strings"
)

// Replacement puts With in the place of the bytes of a text from Start to End. With Start equal
// to End it goes in between two characters. Both stand on the borders of characters, as the
// offsets package strings gives do.
type Replacement struct {
	Start, End int
	With       string
}

// Edit is a text with pieces of it replaced, and where the rest of it went.
type Edit struct {
	text   string
	pieces []piece
}

// piece is one replacement by offsets in UTF-16 units.
type piece struct {
	from, to   int // what was replaced, in the text before
	start, end int // what stands there, in the text after
}

// NewEdit replaces pieces of plain, given in any order. Pieces that overlap go as one, and what
// the first of them puts in stands for all: nothing of a replaced piece is ever left.
func NewEdit(plain string, at []Replacement) *Edit {
	e := &Edit{}
	var out strings.Builder
	done, before, after := 0, 0, 0 // the bytes of plain gone by, and the units of both texts
	for _, r := range inOrder(at) {
		kept := plain[done:r.Start]
		n := Len(kept)
		p := piece{from: before + n, start: after + n}
		p.to, p.end = p.from+Len(plain[r.Start:r.End]), p.start+Len(r.With)
		e.pieces = append(e.pieces, p)
		out.WriteString(kept)
		out.WriteString(r.With)
		done, before, after = r.End, p.to, p.end
	}
	out.WriteString(plain[done:])
	e.text = out.String()
	return e
}

// inOrder are the replacements from the first to the last, those that overlap made one.
func inOrder(at []Replacement) []Replacement {
	byStart := func(a, b Replacement) int { return cmp.Or(cmp.Compare(a.Start, b.Start), cmp.Compare(a.End, b.End)) }
	at = slices.Clone(at)
	if !slices.IsSortedFunc(at, byStart) {
		slices.SortStableFunc(at, byStart)
	}
	out := at[:0]
	for _, r := range at {
		if n := len(out); n > 0 && r.Start < out[n-1].End {
			out[n-1].End = max(out[n-1].End, r.End)
			continue
		}
		out = append(out, r)
	}
	return out
}

// Text is the text after the replacements.
func (e *Edit) Text() string { return e.text }

// Range tells where a range of the text before is in the text after, both in UTF-16 units, as
// the offset and the length of an entity. What replaced a piece belongs to a range that held the
// whole of it; a range that held a part keeps the rest; what was put in at the edge of a range
// stays outside it. ok is false when nothing of the range is left.
func (e *Edit) Range(offset, length int) (newOffset, newLength int, ok bool) {
	start, end := e.start(offset), e.end(offset+length)
	return start, end - start, start < end
}

// start is where a range that began at p begins: behind a piece p was inside of, and behind
// what was put in at p.
func (e *Edit) start(p int) int {
	i := sort.Search(len(e.pieces), func(i int) bool { return e.pieces[i].to > p })
	if i < len(e.pieces) && e.pieces[i].from < p {
		return e.pieces[i].end
	}
	return p + e.moved(i)
}

// end is where a range that ended at p ends: before a piece p was inside of, and before what
// was put in at p.
func (e *Edit) end(p int) int {
	i := sort.Search(len(e.pieces), func(i int) bool { return e.pieces[i].to > p || e.pieces[i].from == p })
	if i < len(e.pieces) && e.pieces[i].from < p {
		return e.pieces[i].start
	}
	return p + e.moved(i)
}

// moved is how far the text behind the first n pieces went.
func (e *Edit) moved(n int) int {
	if n == 0 {
		return 0
	}
	return e.pieces[n-1].end - e.pieces[n-1].to
}

// move puts the entities where their text went, in place, and drops those with nothing of it
// left.
func (e *Edit) move(entities []Entity) []Entity {
	left := entities[:0]
	for _, x := range entities {
		var ok bool
		if x.Offset, x.Length, ok = e.Range(x.Offset, x.Length); ok {
			left = append(left, x)
		}
	}
	return left
}

// Splice is a text Parse or FromEntities gave with pieces of it replaced, its entities moved
// along (Edit.Range) and in the same form as before. A style counts whole here, so what is put
// in between two pieces of it is in that style. No entity but a style is ever dropped for the
// limit of settle: what hid an address from Telegram before still hides it.
func (t Text) Splice(at []Replacement) Text {
	edit := NewEdit(t.Plain, at)
	return Text{Plain: edit.Text(), Entities: settle(edit.move(uncut(t.Entities)))}
}
