package netfetch

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"
)

// needles are the values in every way they may be written, each a row of places that take some of
// the bytes. A text is gone over once for all of them: a set holds the places reached at every
// position, a bit for each, and every way to read the text there (readings) moves them on. So the
// work grows with the lengths of the text and of the values alone, and a stranger's text that
// repeats a value's beginnings over and over makes the most of it: searchMax bounds that.
//
// needles search one text at a time.
type needles struct {
	list  []needle
	words int        // of a set, all needles together
	takes []uint64   // a set for each byte: bit i of a needle's words for "place i takes it"
	first [256][]int // for each byte, the first words of the needles that may start with it
	owner []int      // the needle of each word
	stays []uint64   // a set: the places a break of the line leaves as they are

	ahead ring  // the places reached at the positions the text leads to, none between searches
	back  ring  // of start, as it was left
	inner []set // of the bytes inside of a reading, as they were left
	work  int   // words moved since the needles were made, with escapeWork for each escape
}

// searchMax bounds the words one set of needles moves, to less than a second of work. The longest
// answer comes near it only when it is made of the beginnings of a value of thousands of characters.
const searchMax = 1 << 26

// escapeWork is what reading an escape in every way costs, in words moved.
const escapeWork = 32

// tired says that the work was too much: what the needles found is not all there is.
func (n *needles) tired() bool { return n.work > searchMax }

// needle has words of its own in a set, from word on. In a search bit i of them stands for "i
// places are read"; bit 0, which is so at every position, is not written down.
type needle struct {
	word, words int
	places      int
	padded      bool // the equals signs behind it belong to it
}

// pattern is one way to write a value: place i takes the bytes that stand for want[i] in alphabet,
// compared in the bits of known[i].
type pattern struct {
	alphabet    *alphabet
	want, known []byte
	padded      bool
	wrapped     bool // the text it is in may be broken into lines
}

// alphabet gives what a byte stands for in one way of writing; noSymbol for one it does not use.
type alphabet [256]byte

const noSymbol = 0x80

var (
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

// letterByLetter is value as it is, in any case: a host that keeps a key as a UUID or a number
// writes its letters in a case of its own, and net/http does so with the names of headers.
func letterByLetter(value string) pattern {
	p := pattern{alphabet: anyCase, want: make([]byte, len(value)), known: make([]byte, len(value))}
	for i := range len(value) {
		p.want[i], p.known[i] = anyCase[value[i]], 0xff
	}
	return p
}

func inHex(value string) pattern {
	p := pattern{alphabet: hexDigits, wrapped: true}
	for i := range len(value) {
		p.want, p.known = append(p.want, value[i]>>4, value[i]&0xf), append(p.known, 0xff, 0xff)
	}
	return p
}

// inBase64 is value inside of a text in base64, shift bytes behind the start of a group of three.
// The first and the last character may hold bits of what stands next to the value: such a place
// takes all characters that agree in the bits of the value.
func inBase64(value string, shift int) pattern {
	const sextet, octet = 6, 8
	from, bits := octet*shift, octet*len(value)
	p := pattern{alphabet: base64Text, padded: true, wrapped: true}
	for at := from / sextet * sextet; at < from+bits; at += sextet {
		var want, known byte
		for bit := range sextet {
			want, known = want<<1, known<<1
			if i := at + bit - from; i >= 0 && i < bits {
				want |= value[i/octet] >> (octet - 1 - i%octet) & 1
				known |= 1
			}
		}
		p.want, p.known = append(p.want, want), append(p.known, known|noSymbol)
	}
	return p
}

// lineBreak says whether c breaks a line, which base64 and hex go on behind.
func lineBreak(c byte) bool { return c == '\r' || c == '\n' }

const wordBits = 64

func newNeedles(patterns []pattern) *needles {
	n := new(needles)
	for i, p := range patterns {
		size := len(p.want)/wordBits + 1
		n.list = append(n.list, needle{word: n.words, words: size, places: len(p.want), padded: p.padded})
		n.owner = append(n.owner, slices.Repeat([]int{i}, size)...)
		n.words += size
	}
	n.takes, n.stays = make([]uint64, len(n.first)*n.words), make([]uint64, n.words)
	for i, p := range patterns {
		word := n.list[i].word
		for place := 1; p.wrapped && place < len(p.want); place++ {
			n.stays[word+place/wordBits] |= 1 << (place % wordBits)
		}
		for c, symbol := range p.alphabet {
			takes := n.takes[c*n.words+word:]
			for place, want := range p.want {
				if symbol&p.known[place] == want {
					takes[place/wordBits] |= 1 << (place % wordBits)
				}
			}
			if takes[0]&1 != 0 {
				n.first[c] = append(n.first[c], word)
			}
		}
	}
	n.ahead, n.back = newSets(ringSize, n.words), newSets(ringSize, n.words)
	n.inner = newSets(utf8.UTFMax-1, n.words)
	return n
}

// span is a part of a text, from its first byte to behind its last.
type span struct{ from, to int }

// find gives the parts of text that needles take, in order and apart from each other; not all of
// them when that is too much work (tired).
func (n *needles) find(text []byte) []span {
	if n.tired() {
		return nil
	}
	var spans []span
	var buf [maxReadings]reading
	last := make([]int, len(n.list)) // the needle's last span, counted from 1
	for i := 0; ; i++ {
		here := n.ahead.at(i)
		for _, word := range here.live {
			if k := n.owner[word]; n.whole(k, here) {
				spans, last[k] = n.join(spans, last[k], text, i, k)
			}
		}
		if i == len(text) || n.tired() {
			here.reset()
			return united(spans)
		}
		for _, r := range n.readings(text, i, buf[:0]) {
			n.read(n.ahead.at(r.next), here, r.bytes[:r.n])
		}
		here.reset()
	}
}

// readings are the ways to read text at i, counted into the work.
func (n *needles) readings(text []byte, i int, out []reading) []reading {
	out = readings(text, i, out)
	if (text[i] == '\\' || text[i] == '%') && !bytes.HasPrefix(text[i:], fourSlashes) {
		n.work += escapeWork
	}
	return out
}

// whole says whether all places of needle k are read at here.
func (n *needles) whole(k int, here *set) bool {
	at := n.list[k]
	return here.bits[at.word+at.places/wordBits]>>(at.places%wordBits)&1 != 0
}

// join adds the match of needle k that ends at end to spans: to the needle's last one, whose number
// is last, when they touch. It gives the number of the span the match is in.
func (n *needles) join(spans []span, last int, text []byte, end, k int) (joined []span, number int) {
	floor := 0
	if last > 0 {
		floor = spans[last-1].to
	}
	if floor >= end {
		return spans, last // the needle has more words than one at this position
	}
	from, to := n.start(text, end, floor, k), end
	if n.list[k].padded {
		to = paddingEnd(text, end)
	}
	if last > 0 && from == floor {
		spans[last-1].to = to
		return spans, last
	}
	return append(spans, span{from, to}), len(spans) + 1
}

// paddingEnd is behind the equals signs at i that fill up a text in base64, two at most.
func paddingEnd(text []byte, i int) int {
	for range 2 {
		c, next := nestedChar(text, i)
		if r, ok := unpercent(text, i); ok {
			c, next = r.bytes[0], r.next
		}
		if c != '=' {
			break
		}
		i = next
	}
	return i
}

// united joins the spans that touch or lie over each other.
func united(spans []span) []span {
	slices.SortFunc(spans, func(a, b span) int { return a.from - b.from })
	out := spans[:0]
	for _, s := range spans {
		if last := len(out) - 1; last >= 0 && s.from <= out[last].to {
			out[last].to = max(out[last].to, s.to)
		} else {
			out = append(out, s)
		}
	}
	return out
}

// set is the places reached at one position.
type set struct {
	bits []uint64
	live []int // the words that are not zero
}

func (s *set) add(word int, bits uint64) {
	if bits == 0 {
		return
	}
	if s.bits[word] == 0 {
		s.live = append(s.live, word)
	}
	s.bits[word] |= bits
}

func (s *set) reset() {
	for _, word := range s.live {
		s.bits[word] = 0
	}
	s.live = s.live[:0]
}

// ring holds the sets of the positions around the current one, as far as a reading leads.
type ring []set

const ringSize = 128 // over maxReading

func (r ring) at(i int) *set { return &r[i%ringSize] }

func newSets(count, words int) []set {
	sets, bits := make([]set, count), make([]uint64, count*words)
	for i := range sets {
		sets[i].bits = bits[i*words : (i+1)*words]
	}
	return sets
}

// inside is the set between two bytes of one reading, empty.
func (n *needles) inside(i int) *set {
	s := &n.inner[i]
	s.reset()
	return s
}

// read moves the places of from over the bytes of one reading into to. A needle may start with the
// reading, so its first place needs nothing before it.
func (n *needles) read(to, from *set, bytes []byte) {
	for i, c := range bytes {
		next := to
		if i < len(bytes)-1 {
			next = n.inside(i)
		}
		if i == 0 {
			for _, word := range n.first[c] {
				next.add(word, 1<<1)
			}
			n.work += len(n.first[c])
		}
		takes := n.takes[int(c)*n.words:]
		n.work += len(from.live)
		for _, word := range from.live {
			taken := from.bits[word] & takes[word]
			next.add(word, taken<<1)
			if taken>>(wordBits-1) != 0 {
				next.add(word+1, 1)
			}
			if lineBreak(c) {
				next.add(word, from.bits[word]&n.stays[word])
			}
		}
		from = next
	}
}

// start goes back from the end of a match of needle k to where it starts, the leftmost of its ways,
// and no further than floor, up to where the needle has the text already. Bit i of a set stands
// for "the places from i on are read from here to the end".
func (n *needles) start(text []byte, end, floor, k int) int {
	var buf [maxReadings]reading
	at, back := n.list[k], n.back
	back.at(end).reset()
	back.at(end).add(at.places/wordBits, 1<<(at.places%wordBits))
	from, first := floor, end // first: the leftmost position with a place read
	for i := end - 1; i >= floor && i >= first-maxReading; i-- {
		here := back.at(i)
		here.reset()
		for _, r := range n.readings(text, i, buf[:0]) {
			if r.next <= end {
				n.readBack(here, back.at(r.next), r.bytes[:r.n], at)
			}
		}
		if len(here.live) > 0 {
			first = i
		}
		if here.bits[0]&1 != 0 {
			from = i
		}
	}
	return from
}

// readBack is read the other way, for one needle: from the places read behind some bytes to those
// before them.
func (n *needles) readBack(to, from *set, bytes []byte, at needle) {
	for i := len(bytes) - 1; i >= 0; i-- {
		next := to
		if i > 0 {
			next = n.inside(i - 1)
		}
		takes := n.takes[int(bytes[i])*n.words+at.word:]
		n.work += len(from.live)
		for _, word := range from.live {
			places := from.bits[word]
			next.add(word, places>>1&takes[word])
			if word > 0 {
				next.add(word-1, places<<(wordBits-1)&takes[word-1])
			}
			if lineBreak(bytes[i]) {
				next.add(word, places&n.stays[at.word+word])
			}
		}
		from = next
	}
}
