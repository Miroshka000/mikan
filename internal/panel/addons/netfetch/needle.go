package netfetch

import "strings"

// needle is a value written in one way, as a row of places: which bytes of a text each place
// takes. Any byte of the text may be read in more than one way (readings), so the search keeps
// every place the needle may have got to at once, a bit for each, and its time does not hang on
// how a stranger's text or an odd value repeats itself.
type needle struct {
	places int
	words  int      // of a set of places, the one behind the last included
	takes  []uint64 // words for each byte: bit i for "place i takes it"
}

// alphabet gives what a byte stands for in one way of writing; noSymbol for one it does not use.
type alphabet [256]byte

const noSymbol = 0x80

var (
	plainText  = newAlphabet(func(c byte) byte { return blank(c) })
	anyCase    = newAlphabet(func(c byte) byte { return blank(lower(c)) })
	hexDigits  = newAlphabet(func(c byte) byte { return digit("0123456789abcdef", lower(c)) })
	base64Text = newAlphabet(func(c byte) byte {
		switch c {
		case '-': // base64url
			c = '+'
		case '_':
			c = '/'
		}
		return digit("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/", c)
	})
)

func newAlphabet(symbol func(byte) byte) *alphabet {
	var a alphabet
	for c := range a {
		a[c] = symbol(byte(c))
	}
	return &a
}

// blank reads the plus of a form as the space it stands for; a plus of a value reads the same.
func blank(c byte) byte {
	if c == '+' {
		return ' '
	}
	return c
}

func lower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func digit(digits string, c byte) byte {
	if i := strings.IndexByte(digits, c); i >= 0 {
		return byte(i)
	}
	return noSymbol
}

// newNeedle makes the needle whose place i takes the bytes that stand for want[i] in a, compared
// in the bits of known[i].
func newNeedle(a *alphabet, want, known []byte) *needle {
	n := &needle{places: len(want), words: len(want)/64 + 1}
	n.takes = make([]uint64, len(a)*n.words)
	for c, symbol := range a {
		takes := n.takes[c*n.words:]
		for i := range want {
			if symbol&known[i] == want[i] {
				takes[i/64] |= 1 << (i % 64)
			}
		}
	}
	return n
}

// writtenAs is value letter by letter in a.
func writtenAs(a *alphabet, value string) *needle {
	want, known := make([]byte, len(value)), make([]byte, len(value))
	for i := range len(value) {
		want[i], known[i] = a[value[i]], 0xff
	}
	return newNeedle(a, want, known)
}

func inHex(value string) *needle {
	var want, known []byte
	for i := range len(value) {
		want, known = append(want, value[i]>>4, value[i]&0xf), append(known, 0xff, 0xff)
	}
	return newNeedle(hexDigits, want, known)
}

// inBase64 is value inside of a text in base64, shift bytes behind the start of a group of three.
// The first and the last character may hold bits of what stands next to the value: such a place
// takes all characters that agree in the bits of the value.
func inBase64(value string, shift int) *needle {
	const sextet, octet = 6, 8
	from, bits := octet*shift, octet*len(value)
	var want, known []byte
	for at := from / sextet * sextet; at < from+bits; at += sextet {
		var w, k byte
		for bit := range sextet {
			w, k = w<<1, k<<1
			if i := at + bit - from; i >= 0 && i < bits {
				w |= value[i/octet] >> (octet - 1 - i%octet) & 1
				k |= 1
			}
		}
		want, known = append(want, w), append(known, k|noSymbol)
	}
	return newNeedle(base64Text, want, known)
}

// span is a part of a text, from its first byte to behind its last.
type span struct{ from, to int }

// find gives the parts of text the needle takes, in order, joined where they touch.
func (n *needle) find(text []byte) []span {
	if len(text) < n.places {
		return nil // no way to read a text gives more bytes than it has
	}
	var spans []span
	var buf [maxReadings]reading
	ahead, back := newRing(n.words), newRing(n.words)
	last := -1 // the furthest position with a place reached
	for i := 0; ; i++ {
		if last < i {
			i = n.nextStart(text, i)
		}
		here := ahead.at(i)
		if here[n.places/64]>>(n.places%64)&1 != 0 {
			spans = n.join(spans, text, i, back)
		}
		if i == len(text) {
			return spans
		}
		here[0] |= 1 // a value may start anywhere
		for _, r := range readings(text, i, buf[:0]) {
			if n.forward(ahead.at(r.next), here, r.bytes[:r.n]) {
				last = max(last, r.next)
			}
		}
		clear(here)
	}
}

// nextStart is the next position the needle may start at, from i on; the end of the text at last.
func (n *needle) nextStart(text []byte, i int) int {
	for i < len(text) && !readTwice(text[i]) && n.takes[int(text[i])*n.words]&1 == 0 {
		i++
	}
	return i
}

// join adds the match that ends at end to spans.
func (n *needle) join(spans []span, text []byte, end int, rows ring) []span {
	floor := 0
	if len(spans) > 0 {
		floor = spans[len(spans)-1].to
	}
	from := n.start(text, end, floor, rows)
	if len(spans) > 0 && from == floor {
		spans[len(spans)-1].to = end
		return spans
	}
	return append(spans, span{from, end})
}

// start goes back from the end of a match to where it starts, the leftmost of its ways, and no
// further than floor, up to where the text is cut already.
func (n *needle) start(text []byte, end, floor int, rows ring) int {
	var buf [maxReadings]reading
	goal := rows.at(end)
	clear(goal)
	goal[n.places/64] = 1 << (n.places % 64)
	from, first := floor, end // first: the leftmost position with a place reached
	for i := end - 1; i >= floor && i >= first-maxReading; i-- {
		here := rows.at(i)
		clear(here)
		for _, r := range readings(text, i, buf[:0]) {
			if r.next <= end && n.backward(here, rows.at(r.next), r.bytes[:r.n]) {
				first = i
			}
		}
		if here[0]&1 != 0 {
			from = i
		}
	}
	return from
}

// row is a set of places: bit i for "the places before i are read".
type row = []uint64

// ring holds the rows of the positions around the current one, as far as a reading leads.
type ring struct {
	words int
	bits  []uint64
}

const ringSize = 128 // a power of two over maxReading

func newRing(words int) ring { return ring{words, make([]uint64, ringSize*words)} }

func (r ring) at(i int) row {
	i %= ringSize
	return r.bits[i*r.words : (i+1)*r.words]
}

// forward moves the places reached before some bytes over them, to those reached behind; false:
// none of them takes the bytes.
func (n *needle) forward(to, from row, read []byte) bool {
	for ; len(read) > 1; read = read[1:] {
		between := make(row, n.words)
		n.step(between, from, read[0])
		from = between
	}
	return n.step(to, from, read[0])
}

func (n *needle) step(to, from row, c byte) bool {
	takes := n.takes[int(c)*n.words:]
	var moved, carry uint64
	for w, places := range from {
		taken := places & takes[w]
		to[w] |= taken<<1 | carry
		carry = taken >> 63
		moved |= taken
	}
	return moved != 0
}

// backward is forward the other way: from the places read behind some bytes to those before.
func (n *needle) backward(to, from row, read []byte) bool {
	for ; len(read) > 1; read = read[:len(read)-1] {
		between := make(row, n.words)
		n.stepBack(between, from, read[len(read)-1])
		from = between
	}
	return n.stepBack(to, from, read[0])
}

func (n *needle) stepBack(to, from row, c byte) bool {
	takes := n.takes[int(c)*n.words:]
	var moved uint64
	for w := range from {
		places := from[w] >> 1
		if w+1 < len(from) {
			places |= from[w+1] << 63
		}
		places &= takes[w]
		to[w] |= places
		moved |= places
	}
	return moved != 0
}
