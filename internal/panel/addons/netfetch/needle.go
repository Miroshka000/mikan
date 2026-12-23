package netfetch

import (
	"bytes"
	"slices"
	"strings"
	"unicode/utf8"
)

// needles are the values in every way they may be written, each a row of places that take some of
// the bytes. A text is gone over once for all of them: a set holds the places reached at every
// position, and every way to read the text there (readings) moves them on.
//
// An addon that has a host give its guesses back must learn nothing of a value from how long the
// search takes or whether it is given up, short of the value itself in the text. So the first
// headPlaces places of every needle, its head, are moved at every position whatever the text has in
// common with them, and the work is counted by the text and the number of the needles alone. What is
// behind a head is compared only where the head is found.
//
// needles search one text at a time.
type needles struct {
	list  []pattern
	takes []uint64 // the heads for each byte: bit i of a needle's for "place i takes it"
	stays []uint64 // the places of the heads a break of the line leaves as they are
	ends  []uint64 // the bit that stands for the whole head

	ahead   ring                 // the places reached at the positions the text leads to, none between searches
	inner   [utf8.UTFMax - 1]set // of the bytes inside of a reading, as they were left
	work    int                  // heads moved since the needles were made, with escapeWork for each escape
	crowded bool                 // more than runnersMax or runnersEach
}

const (
	// headPlaces are the places of a head: in a word of a set bit i stands for "i places are read",
	// and bit 0, which is so at every position, is not written down.
	headPlaces = 63
	// runnersEach bounds the heads of one needle found and followed at once, and runnersMax those of
	// all. A needle has more than a few only when its value repeats itself for longer than a head, and
	// all of them some dozens for the tails of a long address too. They cost time that is not counted
	// in work, where it would tell of a value: this many keep a search near to the time of others.
	runnersEach = 32
	runnersMax  = 64
	// searchMax bounds the heads one set of needles moves, to about a second of work: an answer of
	// the greatest length for a request with some hundreds of needles.
	searchMax = 1 << 29
	// escapeWork is what reading an escape in every way costs, in heads moved.
	escapeWork = 128
)

// tired says that the work was too much: what the needles found is not all there is.
func (n *needles) tired() bool { return n.work > searchMax || n.crowded }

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

func newNeedles(patterns []pattern) *needles {
	count := len(patterns)
	n := &needles{list: patterns, ahead: make(ring, ringSize),
		takes: make([]uint64, (1<<8)*count), stays: make([]uint64, count), ends: make([]uint64, count)}
	for k, p := range patterns {
		head := min(len(p.want), headPlaces)
		n.ends[k] = 1 << head
		for place := range head {
			if p.staysAt(place) {
				n.stays[k] |= 1 << place
			}
			for c := range p.alphabet {
				if p.takesAt(place, byte(c)) {
					n.takes[c*count+k] |= 1 << place
				}
			}
		}
	}
	for i := range n.ahead {
		n.ahead[i] = newSet(count)
	}
	for i := range n.inner {
		n.inner[i] = newSet(count)
	}
	return n
}

// takesAt says whether a place takes c.
func (p *pattern) takesAt(place int, c byte) bool {
	return p.alphabet[c]&p.known[place] == p.want[place]
}

// staysAt says whether a break of the line may stand before a place.
func (p *pattern) staysAt(place int) bool { return p.wrapped && place > 0 }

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
		spans = n.arrive(spans, last, text, here, i)
		if i == len(text) || n.tired() {
			here.reset()
			return united(spans)
		}
		if c := text[i]; (c == '\\' || c == '%') && !bytes.HasPrefix(text[i:], fourSlashes) {
			n.work += escapeWork
		}
		for _, r := range readings(text, i, buf[:0]) {
			n.read(n.ahead.at(r.next), here, r.bytes[:r.n])
		}
		here.reset()
	}
}

// arrive looks at what is reached at i, in here: it adds the needles that end there to spans, with
// their numbers in last, and has a runner go on from the head of a needle that is longer than one.
func (n *needles) arrive(spans []span, last []int, text []byte, here *set, i int) []span {
	for k, reached := range here.heads {
		switch {
		case reached&n.ends[k] == 0:
		case len(n.list[k].want) > headPlaces:
			n.follow(here, k, runner{place: headPlaces, head: i})
		default:
			spans, last[k] = n.join(spans, last[k], text, i, i, k)
		}
	}
	for _, k := range here.live {
		for _, r := range here.runners[k] {
			if r.place == len(n.list[k].want) {
				spans, last[k] = n.join(spans, last[k], text, r.head, i, k)
			}
		}
	}
	return spans
}

// join adds the match of needle k that ends at end, its head at head, to spans: to the needle's last
// one, whose number is last, when they touch. It gives the number of the span the match is in.
func (n *needles) join(spans []span, last int, text []byte, head, end, k int) (joined []span, number int) {
	floor := 0
	if last > 0 {
		floor = spans[last-1].to
	}
	if floor >= end {
		return spans, last // inside of the padding of the one before
	}
	from, to := floor, end
	if head > floor {
		from = n.start(text, head, floor, k)
	}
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

// set is the places reached at one position: those of the heads, and of what is behind the heads
// found.
type set struct {
	heads   []uint64
	runners [][]runner // of each needle, the one furthest on first
	live    []int      // the needles that have runners
	running int        // runners of all of them
}

// runner is a needle whose head is found: the place it is at and where its head ended.
type runner struct{ place, head int }

func newSet(count int) set {
	return set{heads: make([]uint64, count), runners: make([][]runner, count)}
}

func (s *set) reset() {
	clear(s.heads)
	for _, k := range s.live {
		s.runners[k] = s.runners[k][:0]
	}
	s.live, s.running = s.live[:0], 0
}

// ring holds the sets of the positions around the current one, as far as a reading leads.
type ring []set

const ringSize = 128 // over maxReading

func (r ring) at(i int) *set { return &r[i%ringSize] }

// follow adds a runner of needle k; of two at one place the one whose head ended first stays.
func (n *needles) follow(s *set, k int, r runner) {
	runners := s.runners[k]
	at := len(runners)
	for at > 0 && runners[at-1].place <= r.place { // seldom: they come in order
		at--
		if runners[at].place == r.place {
			runners[at].head = min(runners[at].head, r.head)
			return
		}
	}
	if s.running == runnersMax || len(runners) == runnersEach {
		n.crowded = true
		return
	}
	if len(runners) == 0 {
		s.live = append(s.live, k)
	}
	s.running++
	s.runners[k] = slices.Insert(runners, at, r)
}

// read moves the places of from over the bytes of one reading into to. A needle may start with the
// reading, so its first place needs nothing before it.
func (n *needles) read(to, from *set, bytes []byte) {
	for i, c := range bytes {
		next := to
		if i < len(bytes)-1 {
			next = &n.inner[i]
			next.reset()
		}
		n.readHeads(next.heads, from.heads, c, i == 0)
		n.readRunners(next, from, c)
		from = next
	}
}

// readHeads moves the heads over c, the same way whatever they have reached.
func (n *needles) readHeads(to, from []uint64, c byte, start bool) {
	n.work += len(n.list)
	first := uint64(0)
	if start {
		first = 1
	}
	takes := n.takes[int(c)*len(n.list):][:len(to)]
	from = from[:len(to)]
	for k := range to {
		to[k] |= (from[k] | first) & takes[k] << 1
	}
	if lineBreak(c) {
		for k, stays := range n.stays {
			to[k] |= from[k] & stays
		}
	}
}

// readRunners moves the runners over c. How many there are tells of a value, so they are not counted
// in work: follow bounds them.
func (n *needles) readRunners(to, from *set, c byte) {
	for _, k := range from.live {
		p := &n.list[k]
		for _, r := range from.runners[k] {
			if r.place == len(p.want) {
				continue
			}
			if lineBreak(c) && p.staysAt(r.place) {
				n.follow(to, k, r)
			}
			if p.takesAt(r.place, c) {
				n.follow(to, k, runner{r.place + 1, r.head})
			}
		}
	}
}

// start goes back from the end of a head of needle k to where it starts, the leftmost of its ways,
// and no further than floor, up to where the needle has the text already. Bit i of a word stands
// for "the places from i on are read from here to the end".
func (n *needles) start(text []byte, end, floor, k int) int {
	var buf [maxReadings]reading
	var back [ringSize]uint64
	back[end%ringSize] = n.ends[k]
	from, first := floor, end // first: the leftmost position with a place read
	for i := end - 1; i >= floor && i >= first-maxReading; i-- {
		var here uint64
		for _, r := range readings(text, i, buf[:0]) {
			if r.next <= end {
				here |= n.readBack(back[r.next%ringSize], r.bytes[:r.n], k)
			}
		}
		back[i%ringSize] = here
		if here != 0 {
			first = i
		}
		if here&1 != 0 {
			from = i
		}
	}
	return from
}

// readBack is read the other way, for one head: from the places read behind some bytes to those
// before them.
func (n *needles) readBack(places uint64, bytes []byte, k int) uint64 {
	for _, c := range slices.Backward(bytes) {
		before := places >> 1 & n.takes[int(c)*len(n.list)+k]
		if lineBreak(c) {
			before |= places & n.stays[k]
		}
		places = before
	}
	return places
}
