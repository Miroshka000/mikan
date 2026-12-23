package credscan

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"math/rand/v2"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/secure"
)

// placeOp in what the fuzzer gives has a credential put in: the byte after it says which, the one
// after that how it is written. The credentials are new in each process, so what the fuzzer
// keeps names them and never holds one.
const placeOp = 0xff

// writing is a way to write a text in another. code: it is base64 or hex, in which only the
// panel's own secrets are looked for, and one inside another is not.
type writing struct {
	write func(string) string
	code  bool
}

func escaped(s string) string { return strings.Trim(inJSON(s), `"`) }

var writings = []writing{
	{write: asIs},
	{write: escaped},
	{write: func(s string) string { return strings.Trim(inASCII(s), `"`) }},
	{write: url.QueryEscape},
	{write: func(s string) string { return "%" + strings.ToUpper(hex.EncodeToString([]byte(s[:1]))) + s[1:] }},
	{write: func(s string) string {
		return regexp.MustCompile(`..`).ReplaceAllString(hex.EncodeToString([]byte(s)), "%$0")
	}},
	{write: strings.NewReplacer("_", `\_`, "-", `\-`, ".", `\.`, "=", `\=`, "+", `\+`, "#", `\#`, "!", `\!`, "(", `\(`, ")", `\)`).Replace},
	{write: strings.NewReplacer("&", "&amp;", `"`, "&quot;", "/", "&#x2F;", "_", "&#95;", "=", "&#61;", "<", "&lt;", ">", "&gt;").Replace},
	{write: func(s string) string { return strings.Join(strings.Split(s, ""), "\x00") + "\x00" }},
	{write: func(s string) string { return base64.StdEncoding.EncodeToString([]byte("a: " + s + ", b")) }, code: true},
	{write: func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }, code: true},
	{write: func(s string) string { return hex.EncodeToString([]byte("k=" + s)) }, code: true},
}

// planted is a credential put into a value: its secret part, and whether a scan must find it.
type planted struct {
	secret string
	live   bool // the panel's own, not only shaped as one
	alone  bool // what stands on both sides of it ends a word
	layers int  // of escapes it is under
	codes  int  // of base64 and hex
}

// sure: a scan finds it, as it reads three layers of escapes and one of a code, in that the
// panel's own alone, and nothing hides where it begins and ends.
func (p planted) sure() bool {
	return p.alone && p.layers <= maxLayers && (p.codes == 0 || p.codes == 1 && p.live)
}

// ends are the bytes that stand around a credential and are no part of a word, of an escape or of
// an encoding.
const ends = " \t\n\"'(){}[]<>,;|"

// place makes a value of what the fuzzer gives.
func (w world) place(given []byte) (value string, put []planted) {
	creds := w.credentials()
	var b strings.Builder
	for i := 0; i < len(given); i++ {
		if given[i] != placeOp || i+2 >= len(given) {
			b.WriteByte(given[i])
			continue
		}
		c := creds[int(given[i+1])%len(creds)]
		p := planted{secret: w.secretPart(c), live: w.isLive(c)}
		p.alone = (i == 0 || strings.IndexByte(ends, given[i-1]) >= 0) && (i+3 == len(given) || strings.IndexByte(ends, given[i+3]) >= 0)
		text := c.text
		for _, by := range []byte{given[i+2] & 0xf, given[i+2] >> 4} {
			text = p.under(writings[int(by)%len(writings)], text)
		}
		b.WriteString(text)
		put = append(put, p)
		i += 2
	}
	return b.String(), put
}

// under is text written by w, p being in it.
func (p *planted) under(w writing, text string) string {
	written := w.write(text)
	switch {
	case w.code:
		p.codes++
	case written != text:
		p.layers++
	}
	return written
}

// pieces are what composed texts are made of besides credentials.
var pieces = []string{
	" ", "\n", "\r\n", "\t", ",", ";", ":", "=", "/", "//", "https://", "http://h.example.com/", "?q=", "&", "#", ".", "-", "_", "+", "%", "%2", "%25", "%2F", "%00", "\\", `\\`, `\"`, `\n`, `\u00`, `\u0041`, "&amp;", "&#",
	"a", "Z9", "sub_", "mk_", "mikan1.", "bot", "привет", "—", "\"", "'", "<", ">", "{", "}", "[", "]", `{"a":"`, `"}`, `","b":`, "123456789012345678901234", "550e8400-e29b-41d4-a716-446655440000", Marker, Marker + " #2", "=====",
	strings.Repeat("ab", 20), strings.Repeat("0f", 600), "\x00", "\x01", "\xe9", "\xf0\x9f\x98\x80", "eyJhbGciOiJIUzI1NiJ9.", `{"n":` + numberOfHex + `}`,
}

// numberOfHex is a number that is hex of a word long enough to be a token.
const numberOfHex = "3132333435363738393031323334353637383930"

// compose is a value the dice make: a text of pieces and credentials, JSON of such, or one of
// them written in another, depth deep.
func (w world) compose(dice *rand.Rand, depth int) (value string, put []planted) {
	if depth == 0 || dice.IntN(4) == 0 {
		var given []byte
		tidy := dice.IntN(2) == 0
		for range 1 + dice.IntN(5) {
			if dice.IntN(2) == 0 {
				given = append(given, pieces[dice.IntN(len(pieces))]...)
				continue
			}
			by := byte(dice.IntN(256))
			if dice.IntN(2) == 0 {
				by &= 0xf
			}
			credential := []byte{placeOp, byte(dice.IntN(256)), by}
			if tidy {
				credential = append(append([]byte{ends[dice.IntN(len(ends))]}, credential...), ends[dice.IntN(len(ends))])
			}
			given = append(given, credential...)
		}
		return w.place(given)
	}
	inner, put := w.compose(dice, depth-1)
	switch dice.IntN(4) {
	case 0: // in JSON, beside another
		other, more := w.compose(dice, depth-1)
		name, value := inJSON(inner), inJSON(other)
		return []string{"{" + name + ":" + value + "}", "[" + name + ", " + value + "]", `{"n":{` + name + `:1.50,"m":` + value + "}}"}[dice.IntN(3)], underAll(append(put, more...), 1, 0)
	case 1: // as a part of a text
		return pieces[dice.IntN(len(pieces))] + " " + inner + "\n" + pieces[dice.IntN(len(pieces))], put
	}
	by := writings[dice.IntN(len(writings))]
	if by.code {
		return by.write(inner), underAll(put, 0, 1)
	}
	return by.write(inner), underAll(put, 1, 0)
}

// underAll are the planted under as many more layers and codes.
func underAll(put []planted, layers, codes int) []planted {
	for i := range put {
		put[i].layers += layers
		put[i].codes += codes
	}
	return put
}

// secretPart is what of a credential is a secret: of an address the path all of them share, of a
// signed token the signature.
func (w world) secretPart(c credential) string {
	switch c.kind {
	case KindBotToken, KindAddonToken:
		return c.text[strings.LastIndexAny(strings.TrimSuffix(c.text, "/getMe"), ":")+1:][:30]
	case KindSubscriptionLink:
		return w.subPath
	case KindSubscriptionToken:
		if strings.HasPrefix(c.text, "https://") {
			return w.subToken
		}
		return c.text[strings.LastIndexByte(c.text, '.')+1:]
	}
	return c.text
}

// isLive: c is the panel's own, not only shaped as one.
func (w world) isLive(c credential) bool {
	return !strings.Contains(c.name, "shape") && c.kind != KindSupportToken && c.kind != KindAddonToken
}

var (
	percents   = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
	backslash  = regexp.MustCompile(`(\\u[0-9A-Fa-f]{4})+|\\["\\/bfnrt]`)
	markdown   = regexp.MustCompile(`\\([^0-9A-Za-z\s])`)
	base64Runs = regexp.MustCompile(`[0-9A-Za-z+/_-]{12,}`)
	hexRuns    = regexp.MustCompile(`[0-9A-Fa-f]{12,}`)
)

// leaks: an addon that has text can make a secret out of it, half of one or more, with nothing
// but the standard library: as it stands, or with escapes undone and base64 and hex decoded,
// layers of them.
func leaks(text, secret string, layers int) bool {
	const half = 12
	for part := range slices.Chunk([]byte(secret), half) {
		if len(part) == half && strings.Contains(text, string(part)) {
			return true
		}
	}
	if layers == 0 {
		return false
	}
	for _, undone := range []string{
		percents.ReplaceAllStringFunc(text, func(e string) string { s, _ := url.PathUnescape(e); return s }),
		backslash.ReplaceAllStringFunc(text, func(e string) string { var s string; _ = json.Unmarshal([]byte(`"`+e+`"`), &s); return s }),
		markdown.ReplaceAllString(text, "$1"), html.UnescapeString(text), strings.ReplaceAll(text, "\x00", ""),
	} {
		if undone != text && leaks(undone, secret, layers-1) {
			return true
		}
	}
	for _, run := range hexRuns.FindAllString(text, -1) {
		for skip := range 2 {
			if b, err := hex.DecodeString(run[skip : skip+(len(run)-skip)/2*2]); err == nil && leaks(string(b), secret, layers-1) {
				return true
			}
		}
	}
	for _, run := range base64Runs.FindAllString(strings.NewReplacer("-", "+", "_", "/").Replace(text), -1) {
		for skip := range 4 {
			whole := run[skip : skip+(len(run)-skip)/4*4]
			if b, err := base64.RawStdEncoding.DecodeString(whole); err == nil && leaks(string(b), secret, layers-1) {
				return true
			}
		}
	}
	return false
}

// shapeOf is a document of JSON token by token, what its strings and numbers say apart from it.
func shapeOf(doc string) (shape []string, says []string) {
	d := json.NewDecoder(strings.NewReader(doc))
	d.UseNumber()
	for {
		tok, err := d.Token()
		if err != nil {
			return shape, says
		}
		switch v := tok.(type) {
		case json.Delim:
			shape = append(shape, v.String())
		case string:
			shape, says = append(shape, "says"), append(says, v)
		case json.Number:
			shape, says = append(shape, "says"), append(says, v.String())
		default:
			shape = append(shape, "word")
		}
	}
}

// Whatever a value holds and however it is written: what redacted checks of every value, and what
// judge does.
func FuzzRedact(f *testing.F) {
	for i, seed := range []string{
		"", "\xff\x00\x00", `{"k":"` + "\xff\x01\x01" + `"}`, `{"` + "\xff\x02\x02" + `":[1,"` + "\xff\x03\x11" + `"],"a":2}`, "a,\xff\x04\x03;\xff\x05\x33\n\xff\x06\x04|x",
		"\x80\x02X\x18\x00\x00\x00\xff\x0a\x00q\x01.", "<b>\xff\x07\x07</b> \xff\x08\x06 \xff\x09\x16", "'\xff\x0a\x0a' \xff\x0b\x09 (\xff\x0c\x0b)", "\xff\x0d\x08 \xff\x0e\x05", "\xff\x0f\x39 \xff\x10\xa3",
		"sub_\xff\x0a\x00_3d mk_\xff\x11\x00%3D\xff\x0f\x00", `{"a":"{\"b\":\"` + "\xff\x0b\x11" + `\",\"c\":123456789012345678901234}"}`, "\xff\x0a\x00\xff\x0b\x00\xff\x0c\x00\xff\x0f\x00", `\` + "\xff\x0a\x00" + `\n` + "\xff\x0f\x00",
		`["` + "\xe9\xff\x0a\x00" + `",1]`, "clash://install-config?url=\xff\x09\x03&name=VPN", "line\n\xff\x0f\x0a\nline", Marker + "\xff\x0a\x00" + Marker, "%\xff\x0a\x00%41\\u0041&#65;",
		`{"balance":` + numberOfHex + `,"note":"keep me"}`,
	} {
		f.Add([]byte(seed), uint64(0))
		f.Add([]byte(seed), uint64(i+1))
	}
	w := newWorld(f)
	f.Fuzz(func(t *testing.T, given []byte, seed uint64) {
		if len(given) > 4<<10 {
			t.Skip("long")
		}
		value, put := w.place(given)
		if seed != 0 {
			composed, more := w.compose(rand.New(rand.NewPCG(seed, 0)), 3)
			value, put = composed+value, append(put, more...)
			for i := range put {
				put[i].alone = put[i].alone && len(given) == 0 // what the given stands beside is not known to end anything
			}
		}
		clean, removed := redacted(t, value, w.loaded(t, []byte(value)))
		if err := judge(value, clean, removed, put); err != nil {
			t.Fatalf("%v\nvalue %.2000q\nleft  %.2000q\nremoved %+v", err, value, clean, removed)
		}
	})
}

// A few thousand values the dice make, the same each time: what the fuzzer looks for in depth.
func TestRedactComposedValues(t *testing.T) {
	w := newWorld(t)
	judged := 0
	for seed := range uint64(4000) {
		value, put := w.compose(rand.New(rand.NewPCG(seed, 1)), 3)
		clean, removed := redacted(t, value, w.loaded(t, []byte(value)))
		if err := judge(value, clean, removed, put); err != nil {
			t.Fatalf("seed %d: %v\nvalue %.2000q\nleft  %.2000q\nremoved %+v", seed, err, value, clean, removed)
		}
		if slices.ContainsFunc(put, planted.sure) {
			judged++
		}
	}
	if judged < 1000 {
		t.Fatalf("a credential a scan must find is in %d values alone", judged)
	}
}

// judge says what is wrong with what is left of a value: something of a credential with ends
// around it that an addon can put together; or that not all else is left, the parts of a text in
// their order, of JSON each string that had no credential. The values given are far within the limits
// of a scan, so one with nothing put into it is never too large.
func judge(value, clean string, removed []Removed, put []planted) error {
	sure := !slices.ContainsFunc(put, func(p planted) bool { return !p.sure() })
	for _, p := range put {
		if sure && len(clean) < 2<<10 && leaks(clean, p.secret, 2) {
			return fmt.Errorf("something of %.12s… is left", p.secret)
		}
	}
	tooLarge := slices.ContainsFunc(removed, func(r Removed) bool { return r.Kind == KindTooLarge })
	if tooLarge && len(put) == 0 {
		return errors.New("it was not checked to its end")
	}
	if isBinary(value) || tooLarge {
		return nil
	}
	if !json.Valid([]byte(value)) {
		rest := value
		for _, part := range strings.Split(clean, Marker) {
			at := strings.Index(rest, part)
			if at < 0 {
				return fmt.Errorf("%q is none of the value's, or not in its place", part)
			}
			rest = rest[at+len(part):]
		}
		return nil
	}
	had, said := shapeOf(value)
	has, says := shapeOf(clean)
	if !slices.Equal(had, has) {
		return errors.New("it is another document")
	}
	for i := range said {
		if says[i] != said[i] && !strings.Contains(says[i], Marker) {
			return fmt.Errorf("%q became %q", said[i], says[i])
		}
	}
	return nil
}

// The name of a key of an addon's store stays one, whatever is cut from it, and holds nothing a
// scan finds.
func FuzzRedactKey(f *testing.F) {
	for _, seed := range []string{"sub:\xff\x0a\x00:state", "\xff\x0f\x00", "user_\xff\x0a\x00_\xff\x0c\x00", "123456789:\xff\x0a\x00", "https://h/\xff\x09\x00/x", strings.Repeat("a", 240) + ":\xff\x0a\x00"} {
		f.Add([]byte(seed))
	}
	w := newWorld(f)
	keyChars := regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,256}$`) // addonkv.ValidKey
	f.Fuzz(func(t *testing.T, given []byte) {
		key, _ := w.place(given)
		if !keyChars.MatchString(key) {
			t.Skip("no key")
		}
		clean, removed := RedactKey(key, w.loaded(t, key))
		if !keyChars.MatchString(clean) || (removed == nil) != (clean == key) {
			t.Fatalf("%q became %q, removed %+v", key, clean, removed)
		}
		if again := Scan(clean, w.loaded(t, clean)); again != nil {
			t.Fatalf("%q became %q: %+v", key, clean, again)
		}
	})
}

// What the fuzzer is judged by sees a secret where there is one.
func TestLeaksSeesWhatIsLeft(t *testing.T) {
	secret := secure.Token(40)
	for i, w := range writings {
		if !leaks("x "+w.write(secret+"_")+" y", secret, 2) {
			t.Errorf("writing %d hides a secret from leaks", i)
		}
	}
	if leaks("x "+Marker+" y "+secure.Token(40), secret, 2) {
		t.Error("leaks sees a secret where there is none")
	}
}
