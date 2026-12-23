package netfetch

import (
	"bytes"
	"encoding/binary"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"mikan/internal/egress"
)

// charsetLabel finds the charsets a Content-Type names, one that does not parse among them: a
// client may read it all the same.
var charsetLabel = regexp.MustCompile(`(?i)(charset\s*=\s*)("[^"]*"|[^\s;,"]+)`)

// The starts of the names of the charsets whose ASCII is ASCII: a value of ASCII is found in a text
// of theirs as it is. In any other, EBCDIC or UTF-7, it is not, so what is not here is refused. The
// old ones have bytes of their own for the letters beyond it (inOldCharset).
var (
	plainCharsets = []string{"utf8", "usascii", "ascii", "ansix34", "binary"}
	oldCharsets   = []string{"iso8859", "latin", "windows125", "cp125", "windows874", "koi8", "cp866", "ibm866", "gb2312", "gbk", "gb18030",
		"big5", "shiftjis", "sjis", "windows31j", "eucjp", "euckr", "euctw", "iso2022jp", "tis620", "mac"}
)

// wideText is how a text in UTF-16 or UTF-32 is written.
type wideText struct {
	unit  int // the bytes of a unit: 2 or 4
	order binary.ByteOrder
}

// byteOrderMarks are what a text may start with to say how it is written, UTF-32's before the one of
// UTF-16 it starts with.
var byteOrderMarks = []struct {
	mark string
	text wideText
}{
	{"\xff\xfe\x00\x00", wideText{4, binary.LittleEndian}},
	{"\x00\x00\xfe\xff", wideText{4, binary.BigEndian}},
	{"\xff\xfe", wideText{2, binary.LittleEndian}},
	{"\xfe\xff", wideText{2, binary.BigEndian}},
}

// bodyText is a body as its text is read: in UTF-8 when it was in UTF-16 or UTF-32, which wide says
// how, nil for any other.
// others are the readings it was not given: the addon could make each of them out of the text, so a
// value in one of them is a value in the answer.
type bodyText struct {
	text   []byte
	wide   *wideText
	others [][]byte
}

// inUTF8 reads a body as its headers or its first bytes say that it is written. One that is not in
// UTF-16 or UTF-32 comes as it is, or errEncoding for a charset no value is found in.
func inUTF8(h http.Header, body []byte) (bodyText, error) {
	named, err := namedCharset(h)
	if err != nil {
		return bodyText{}, err
	}
	if named.unit == 0 {
		return readUnnamed(body)
	}
	return named.readNamed(body)
}

// namedCharset is the wide charset the headers name, the last one when they name several: which of
// them a client goes by is not known, so one that is refused (charsetOf) refuses the answer wherever
// it stands. It is the zero wideText when they name none that is wide.
func namedCharset(h http.Header) (wideText, error) {
	var named wideText
	for _, contentType := range h.Values(headerContentType) {
		for _, found := range charsetLabel.FindAllStringSubmatch(contentType, -1) {
			charset, ok := charsetOf(found[2])
			if !ok {
				return wideText{}, errEncoding
			}
			if charset.unit != 0 {
				named = charset
			}
		}
	}
	return named, nil
}

// readUnnamed reads a body no header calls wide. Its mark alone is no proof: bytes that only start
// like a text, or a text with a broken character, stay as they are, and what the mark would make of
// them goes to the other readings.
func readUnnamed(body []byte) (bodyText, error) {
	asItIs := bodyText{text: body}
	for _, bom := range byteOrderMarks {
		if !bytes.HasPrefix(body, []byte(bom.mark)) {
			continue
		}
		text, sound := bom.text.decode(body[len(bom.mark):])
		if sound {
			return bom.text.read(text, body)
		}
		asItIs.others = append(asItIs.others, text, bom.text.swapped(body))
	}
	return asItIs, nil
}

// readNamed reads a body the headers say is in w. A mark of the same unit is believed over the order
// they name, and a body that is UTF-8 without a zero byte over the name itself.
func (w wideText) readNamed(body []byte) (bodyText, error) {
	for _, bom := range byteOrderMarks {
		if w.unit == bom.text.unit && bytes.HasPrefix(body, []byte(bom.mark)) {
			text, _ := bom.text.decode(body[len(bom.mark):])
			return bom.text.read(text, body)
		}
	}
	if w.order == nil {
		w.order = likelyOrder(body, w.unit)
	}
	text, _ := w.decode(body)
	if bytes.IndexByte(body, 0) < 0 && utf8.Valid(body) { // the name is wrong
		return bodyText{text: body, others: [][]byte{text, w.swapped(body)}}, nil
	}
	return w.read(text, body)
}

// read is a body with the text it gave, which may be longer than what it was written as.
func (w wideText) read(text, body []byte) (bodyText, error) {
	if len(text) > egress.FetchResponseMaxBytes {
		return bodyText{}, errTooLarge
	}
	return bodyText{text: text, wide: &w, others: [][]byte{w.swapped(body)}}, nil
}

// swapped is a body read in the other order of bytes.
func (w wideText) swapped(body []byte) []byte {
	other := wideText{w.unit, binary.BigEndian}
	if w.order == other.order {
		other.order = binary.LittleEndian
	}
	text, _ := other.decode(body)
	return text
}

// charsetOf reads the name of a charset: a wide one, without an order when the name has none, or the
// zero wideText for a plain or an old one. ok is false for any other.
func charsetOf(label string) (wideText, bool) {
	bare := bareCharset(label)
	switch bare {
	case "":
		return wideText{}, true
	case "utf16", "unicode", "ucs2", "iso10646ucs2", "csunicode":
		return wideText{unit: 2}, true
	case "utf16le":
		return wideText{2, binary.LittleEndian}, true
	case "utf16be", "unicodefffe": // Microsoft's name, by the mark read in the other order
		return wideText{2, binary.BigEndian}, true
	case "utf32", "ucs4", "iso10646ucs4":
		return wideText{unit: 4}, true
	case "utf32le":
		return wideText{4, binary.LittleEndian}, true
	case "utf32be":
		return wideText{4, binary.BigEndian}, true
	}
	return wideText{}, startsWithOne(bare, plainCharsets) || startsWithOne(bare, oldCharsets)
}

// bareCharset is the name of a charset without what its spellings differ in.
func bareCharset(label string) string {
	name := strings.NewReplacer("-", "", "_", "", ".", "", ":", "").Replace(strings.ToLower(strings.Trim(label, "\" \t")))
	return strings.TrimSuffix(strings.TrimPrefix(name, "x"), "bom")
}

func startsWithOne(name string, starts []string) bool {
	return slices.ContainsFunc(starts, func(start string) bool { return strings.HasPrefix(name, start) })
}

// inOldCharset says whether the headers name a charset that writes what is not ASCII in bytes of its
// own: a value with such a letter is not found by its bytes in UTF-8.
func inOldCharset(h http.Header) bool {
	for _, contentType := range h.Values(headerContentType) {
		for _, found := range charsetLabel.FindAllStringSubmatch(contentType, -1) {
			if startsWithOne(bareCharset(found[2]), oldCharsets) {
				return true
			}
		}
	}
	return false
}

// likelyOrder is the order of bytes of a wide text that does not say it: the zeros of its ASCII
// stand in the high bytes. An addon with a text of its own in the answer can turn it round, so a
// value is looked for in the other order as well.
func likelyOrder(body []byte, unit int) binary.ByteOrder {
	first, last := 0, 0
	for i := 0; i+unit <= len(body); i += unit {
		if body[i] == 0 {
			first++
		}
		if body[i+unit-1] == 0 {
			last++
		}
	}
	if last > first {
		return binary.LittleEndian
	}
	return binary.BigEndian
}

// decode writes a text in UTF-8, U+FFFD for what is no character; sound when there was none such.
func (w wideText) decode(body []byte) (text []byte, sound bool) {
	sound = len(body)%w.unit == 0
	text = make([]byte, 0, min(len(body)*3/2, egress.FetchResponseMaxBytes+utf8.UTFMax))
	for len(body) >= w.unit {
		r, size := w.firstRune(body)
		body = body[size:]
		sound = sound && utf8.ValidRune(r) && r != utf8.RuneError
		text = utf8.AppendRune(text, r)
	}
	return text, sound
}

// firstRune reads the character a body of at least one unit starts with, and the bytes it takes. Half
// of a pair alone comes as it is and takes its own unit only: what follows it is a character still.
func (w wideText) firstRune(body []byte) (r rune, size int) {
	if w.unit == 4 {
		if c := w.order.Uint32(body); c <= utf8.MaxRune {
			return rune(c), w.unit
		}
		return utf8.RuneError, w.unit
	}
	r = rune(w.order.Uint16(body))
	if utf16.IsSurrogate(r) && len(body) >= 2*w.unit {
		if pair := utf16.DecodeRune(r, rune(w.order.Uint16(body[w.unit:]))); pair != utf8.RuneError {
			return pair, 2 * w.unit
		}
	}
	return r, w.unit
}

// encode writes a text in UTF-8 back as it was: so an addon gets the bytes of the body again.
func (w wideText) encode(text []byte) []byte {
	out := make([]byte, 0, len(text)*w.unit)
	unit := func(u uint32) {
		out = append(out, make([]byte, w.unit)...)
		if last := out[len(out)-w.unit:]; w.unit == 4 {
			w.order.PutUint32(last, u)
		} else {
			w.order.PutUint16(last, uint16(u))
		}
	}
	for _, r := range string(text) {
		if high, low := utf16.EncodeRune(r); w.unit == 2 && high != utf8.RuneError {
			unit(uint32(high))
			unit(uint32(low))
		} else {
			unit(uint32(r))
		}
	}
	return out
}

// nameUTF8 puts UTF-8 in place of the charsets a Content-Type names.
func nameUTF8(h http.Header) {
	for i, contentType := range h[headerContentType] {
		h[headerContentType][i] = charsetLabel.ReplaceAllString(contentType, "${1}UTF-8")
	}
}
