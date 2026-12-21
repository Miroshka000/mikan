package netfetch

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"mikan/internal/egress"
)

// leaks reads a text as an addon after the value would, by the standard library alone: as it is
// and with its escapes of JSON undone once and twice; each of these with its %XX undone as well;
// and what in all of them is hex or base64, decoded from any character on.
func leaks(text []byte, value string) bool {
	var views [][]byte
	for range 3 {
		views = append(views, text, unpercented(text))
		text = unquoted(text)
	}
	for _, v := range views {
		if bytes.Contains(v, []byte(value)) {
			return true
		}
		for _, run := range bytes.FieldsFunc(v, func(r rune) bool { return r >= utf8.RuneSelf || hexDigits[byte(r)] == noSymbol }) {
			for from := range min(2, len(run)) {
				whole := run[from:]
				if b, err := hex.DecodeString(string(whole[:len(whole)/2*2])); err == nil && bytes.Contains(b, []byte(value)) {
					return true
				}
			}
		}
		plain := strings.NewReplacer("-", "+", "_", "/").Replace(string(v))
		for run := range strings.FieldsFuncSeq(plain, func(r rune) bool { return r >= utf8.RuneSelf || base64Text[byte(r)] == noSymbol }) {
			for from := range min(4, len(run)) {
				whole := run[from:]
				if len(whole)%4 == 1 {
					whole = whole[:len(whole)-1]
				}
				if b, err := base64.RawStdEncoding.DecodeString(whole); err == nil && bytes.Contains(b, []byte(value)) {
					return true
				}
			}
		}
	}
	return false
}

// unquoted undoes the escapes of JSON it finds and leaves the rest.
func unquoted(text []byte) []byte {
	var out []byte
	for i := 0; i < len(text); {
		if text[i] == '\\' {
			size := 2
			if i+1 < len(text) && text[i+1] == 'u' {
				size = 6
				if i+7 < len(text) && text[i+6] == '\\' && text[i+7] == 'u' {
					size = 12
				}
			}
			var s string
			for ; size >= 2; size -= 6 {
				if i+size <= len(text) && json.Unmarshal([]byte(`"`+string(text[i:i+size])+`"`), &s) == nil {
					break
				}
			}
			if size >= 2 {
				out, i = append(out, s...), i+size
				continue
			}
		}
		out, i = append(out, text[i]), i+1
	}
	return out
}

// unpercented undoes the %XX it finds and leaves the rest.
func unpercented(text []byte) []byte {
	var out []byte
	for i := 0; i < len(text); {
		if text[i] == '%' && i+3 <= len(text) {
			if s, err := url.PathUnescape(string(text[i : i+3])); err == nil {
				out, i = append(out, s...), i+3
				continue
			}
		}
		out, i = append(out, text[i]), i+1
	}
	return out
}

// written gives value in one of the forms a server may write it in, some of its characters as %XX
// where form says so.
func written(value string, form uint8, around string, dice *rand.Rand) string {
	switch form % 5 {
	case 1:
		value = base64.StdEncoding.EncodeToString([]byte(around + value + around))
	case 2:
		value = base64.RawURLEncoding.EncodeToString([]byte(around + value + around))
	case 3:
		value = hex.EncodeToString([]byte(around + value))
	case 4:
		value = strings.ToUpper(hex.EncodeToString([]byte(value + around)))
	}
	if form/5%2 == 1 {
		value = somePercent(value, dice)
	}
	return value
}

func somePercent(s string, dice *rand.Rand) string {
	var b strings.Builder
	for i := range len(s) {
		if c := s[i]; c == '%' || dice.IntN(3) == 0 {
			fmt.Fprintf(&b, []string{"%%%02x", "%%%02X"}[dice.IntN(2)], c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// someEscapes is the inside of a text of JSON: what must be escaped is, and some of the rest.
func someEscapes(s string, dice *rand.Rand) string {
	var b strings.Builder
	for _, r := range s {
		quoted := jsonText(string(r))
		switch {
		case r == '/' && dice.IntN(2) == 0:
			b.WriteString(`\/`)
		case dice.IntN(4) == 0 && r != utf8.RuneError:
			b.WriteString(asUTF16(r, dice))
		default:
			b.WriteString(quoted[1 : len(quoted)-1])
		}
	}
	return b.String()
}

func asUTF16(r rune, dice *rand.Rand) string {
	format := []string{`\u%04x`, `\u%04X`}[dice.IntN(2)]
	if r < 0x10000 {
		return fmt.Sprintf(format, r)
	}
	r -= 0x10000
	return fmt.Sprintf(format+format, 0xd800+r>>10, 0xdc00+r&0x3ff)
}

// FuzzRedact: whatever a server writes around a value and whichever form it writes it in, the
// addon does not read the value out of the answer, and an answer in JSON is still JSON.
func FuzzRedact(f *testing.F) {
	for form := range uint8(10) {
		f.Add(token, "key=", " and more", "u:", form, uint64(form))
	}
	f.Add("ab/12cd34", "100%", "%", "", uint8(5), uint64(1))
	f.Add(`u0041\bcdef"`, `\`, `\`, "x", uint8(0), uint64(2))
	f.Add("abcd***efgh", "abcd", "efgh", "", uint8(0), uint64(3))
	f.Add("ключ-\U0001F511-значение", "\\ud83d", "\xd0", "ы", uint8(6), uint64(4))
	f.Add("%25%25%25%25", "%25", "%25", "%", uint8(5), uint64(5))
	f.Add("1234567890", "-", "e5", "7", uint8(0), uint64(6))
	f.Fuzz(func(t *testing.T, value, before, behind, around string, form uint8, seed uint64) {
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) < egress.SecretValueMinWithHosts || len(value) > 512 || len(before)+len(behind)+len(around) > 2048 {
			t.Skip()
		}
		dice := rand.New(rand.NewPCG(seed, 0))
		r := newRedactor([]string{value})
		plain := before + written(value, form, around, dice) + behind
		inText := someEscapes(plain, dice)
		for name, text := range map[string]string{
			"as it is":                  plain,
			"in a text of JSON":         inText,
			"in a text of JSON in JSON": someEscapes(inText, dice),
		} {
			if got := r.body([]byte(text)); leaks(got, value) {
				t.Fatalf("%q, form %d %s: %q gives %q", value, form, name, text, got)
			}
			if got := r.headers(map[string][]string{"X-Echo": {text}})["X-Echo"][0]; leaks([]byte(got), value) {
				t.Fatalf("%q, form %d %s, in a header: %q gives %q", value, form, name, text, got)
			}
		}
		for _, echo := range []string{inText, someEscapes(inText, dice)} {
			doc := fmt.Sprintf(`{"a":%s,"echo":"%s","n":[1,"%s"]}`, jsonText(before), echo, someEscapes(value, dice))
			if !json.Valid([]byte(doc)) {
				t.Fatalf("the test's own document is no JSON: %s", doc)
			}
			got := r.body([]byte(doc))
			if leaks(got, value) {
				t.Fatalf("%q, form %d: %s gives %s", value, form, doc, got)
			}
			if !json.Valid(got) && !strings.ContainsAny(value, `[]{},:"`) {
				t.Fatalf("%q: %s is no JSON any more: %s", value, doc, got)
			}
		}
	})
}
