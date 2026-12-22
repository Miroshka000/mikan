package netfetch

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"mikan/internal/egress"
)

const token = "s3cr3t/T0ken+Value=="

func cutText(value, text string) string {
	r := newRedactor([]string{value})
	return string(r.body([]byte(text)))
}

// A key that is a UUID or a number in hex comes back in the case its host keeps it in.
func TestCutInAnyCase(t *testing.T) {
	const upper, lower = "3F2504E0-4F89-11D3-9A0C-0305E82C3301", "3f2504e0-4f89-11d3-9a0c-0305e82c3301"
	for value, text := range map[string]string{upper: lower, lower: upper} {
		if got := cutText(value, `{"serverToken":"`+text+`"}`); got != `{"serverToken":"***"}` {
			t.Errorf("%s: %s", value, got)
		}
	}
}

// wrapped breaks a text into lines of width characters.
func wrapped(text string, width int, lineEnd string) string {
	var lines []string
	for ; len(text) > width; text = text[width:] {
		lines = append(lines, text[:width])
	}
	return strings.Join(append(lines, text), lineEnd)
}

// Every form the contract lists leaves nothing of the value, and the text around it stays.
func TestCutForms(t *testing.T) {
	std, raw := base64.StdEncoding, base64.RawURLEncoding
	everyByte := func(s string) string {
		var b strings.Builder
		for i := range len(s) {
			fmt.Fprintf(&b, "%%%02x", s[i])
		}
		return b.String()
	}
	asRunes := func(s string) string {
		var b strings.Builder
		for i := range len(s) {
			fmt.Fprintf(&b, `\u%04X`, s[i])
		}
		return b.String()
	}
	for name, tt := range map[string]struct{ text, want string }{
		"verbatim":                 {"key " + token + ".", "key ***."},
		"the whole header":         {"Bearer " + token, "Bearer ***"},
		"twice, side by side":      {token + token + " " + token, "*** ***"},
		"base64":                   {"<" + std.EncodeToString([]byte(token)) + ">", "<***>"},
		"base64url, no padding":    {"<" + raw.EncodeToString([]byte(token)) + ">", "<***>"},
		"base64, one byte before":  {"<" + std.EncodeToString([]byte("u"+token)) + ">", "<d***>"},
		"base64, two bytes before": {"<" + std.EncodeToString([]byte("u:"+token)) + ">", "<dT***>"},
		"base64, bytes behind":     {"<" + std.EncodeToString([]byte("u:"+token+"\xff\xff\xff")) + ">", "<dT***///w==>"},
		"hex":                      {hex.EncodeToString([]byte(token)), "***"},
		"hex in capitals":          {strings.ToUpper(hex.EncodeToString([]byte(token))), "***"},
		"%XX where it must":        {"?key=" + url.QueryEscape(token) + "&a=1", "?key=***&a=1"},
		"%xx in small letters":     {"?key=" + strings.ReplaceAll(url.QueryEscape(token), "%2F", "%2f"), "?key=***"},
		"%xx everywhere":           {everyByte(token), "***"},
		"PHP's slash":              {strings.ReplaceAll(token, "/", `\/`), "***"},
		"\\u everywhere":           {asRunes(token), "***"},
		"\\u of some":              {strings.ReplaceAll(token, "+", `\u002b`), "***"},
		"base64, PHP's slash":      {strings.ReplaceAll(std.EncodeToString([]byte("??>"+token)), "/", `\/`), `Pz8+***`},
		"base64 in %XX":            {url.QueryEscape(std.EncodeToString([]byte(token))), "***"},
		"%XX inside of \\u":        {strings.ReplaceAll(url.QueryEscape(token), "%", `\u0025`), "***"},
		"base64, = as \\u":         {strings.ReplaceAll(std.EncodeToString([]byte(token)), "=", `\u003d`) + "==x", "***=x"},
		"in another case":          {"key " + strings.ToUpper(token) + ".", "key ***."},
		"base64 in lines, GitHub":  {`"` + wrapped(std.EncodeToString([]byte("u:"+token+token)), 12, `\n`) + `\n"`, `"dT***\n"`},
		"base64 in lines, MIME":    {wrapped(std.EncodeToString([]byte(token)), 7, "\r\n") + "\r\n.", "***\r\n."},
		"base64 in lines, in %XX":  {url.QueryEscape(wrapped(std.EncodeToString([]byte(token)), 7, "\n")), "***"},
		"hex in lines":             {"\n" + wrapped(hex.EncodeToString([]byte(token)), 9, "\n"), "\n***"},
		"UTF-16LE":                 {"<" + inWide(token, 2, binary.LittleEndian) + ">", "<***\x00>"},
		"UTF-16BE":                 {inWide("<"+token+">", 2, binary.BigEndian), "\x00<\x00***\x00>"},
		"UTF-16LE, base64":         {inWide(std.EncodeToString([]byte(token)), 2, binary.LittleEndian), "***\x00"},
		"JSON in a text of JSON":   {strings.ReplaceAll(token, "/", `\\\/`), "***"},
		"nothing of it":            {"s3cr3t/T0ken+Valu", "s3cr3t/T0ken+Valu"},
	} {
		if got := cutText(token, tt.text); got != tt.want {
			t.Errorf("%s: %q gives %q, want %q", name, tt.text, got, tt.want)
		}
	}
}

// A value may start or go on where another reading of the text swallows a part of it.
func TestCutReadsFromAnywhere(t *testing.T) {
	for name, tt := range map[string]struct{ value, text, want string }{
		"behind a lone percent":     {"ab/12cd34", "100%ab%2F12cd34", "100%***"},
		"behind a lone backslash":   {"u0041bcdef/", `\u0041bcdef\/`, `\***`},
		"%XX of the value itself":   {"a%2Fb cdefg", "a%2Fb%20cdefg", "***"},
		"a rune in two halves":      {"key-\U0001F511-value", `key-\ud83d\uDD11-value`, "***"},
		"the mark in the value":     {"abcd***efgh", "abcdabcd***efghefgh", "abcd███efgh"},
		"a value of one letter":     {strings.Repeat("a", 90), strings.Repeat("a", 500), "***"},
		"and one that ends in b":    {strings.Repeat("a", 90) + "b", strings.Repeat("a", 500) + "b", strings.Repeat("a", 410) + "***"},
		"places over several words": {strings.Repeat("0123456789", 30), "x" + strings.Repeat("0123456789", 30) + "y", "x***y"},
	} {
		if got := cutText(tt.value, tt.text); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}

// JSON stays JSON, and what is not cut stays byte for byte.
func TestCutJSON(t *testing.T) {
	for name, tt := range map[string]struct{ value, doc, want string }{
		"a text":                    {token, `{ "a": 1.50, "echo":"` + token + `", "b":"\u0061<" }`, `{ "a": 1.50, "echo":"***", "b":"\u0061<" }`},
		"PHP":                       {token, `{"echo":"x` + strings.ReplaceAll(token, "/", `\/`) + `y"}`, `{"echo":"x***y"}`},
		"a key":                     {token, `{"` + token + `":true}`, `{"***":true}`},
		"a number":                  {"1234567890", `{"id":1234567890,"n":[91234567890,-12]}`, `{"id":"***","n":["***",-12]}`},
		"over texts":                {`abcd","efgh`, `["abcd","efgh"]`, `["***","***"]`},
		"behind an escape":          {"nabcdefgh", `["\nabcdefgh"]`, `["***"]`},
		"up to an escape":           {`abcdefg\`, `["abcdefg\"", 1]`, `["***", 1]`},
		"half of a pair":            {token, `["\ud83d` + token + `"]`, `["\ud83d***"]`},
		"nothing but the structure": {`[[[[[[[[`, `[[[[[[[[1]]]]]]]]`, `***1]]]]]]]]`},
		"no JSON":                   {"1234567890", `id=1234567890;`, `id=***;`},
	} {
		if got := string(newRedactor([]string{tt.value}).body([]byte(tt.doc))); got != tt.want {
			t.Errorf("%s: %s, want %s", name, got, tt.want)
		}
	}
}

func TestCutHeaders(t *testing.T) {
	got := newRedactor([]string{token, "AbCdEfGh1234"}).headers(http.Header{
		"Location":           {"https://other.example.net/?next=" + url.QueryEscape(token)},
		"Refresh":            {"0; url=/x?k=" + token},
		"X-Abcdefgh1234-Key": {"1"},
		"Set-Cookie":         {"a=1", "b=" + token},
	})
	want := http.Header{"Location": {"https://other.example.net/?next=***"}, "Refresh": {"0; url=/x?k=***"}, "X-***-Key": {"1"}, "Set-Cookie": {"a=1", "b=***"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// The work of a search grows with the lengths alone: a long value is found in the longest answer,
// and neither a value of one letter nor a text of escapes comes near the most there may be.
func TestSearchOfLongTexts(t *testing.T) {
	const mib = 1 << 20
	noise := make([]byte, egress.SecretValueMaxBytes/2)
	_, _ = rand.NewChaCha8([32]byte{2}).Read(noise)
	long := hex.EncodeToString(noise)
	var parts []string
	for i := range addressPartsMax {
		parts = append(parts, fmt.Sprintf("part-%d-of-the-address", i))
	}
	for name, tt := range map[string]struct {
		values     []string
		text, want string
	}{
		"the longest value":        {[]string{long}, strings.Repeat("<a>", mib/3) + long, strings.Repeat("<a>", mib/3) + "***"},
		"a hundred of one letter":  {[]string{strings.Repeat("a", 100)}, strings.Repeat("a", mib), "***"},
		"and the last one another": {[]string{strings.Repeat("a", 99) + "b"}, strings.Repeat("a", mib), strings.Repeat("a", mib)},
		"an address of many parts": {parts, strings.Repeat("the address of a part ", mib/22), strings.Repeat("the address of a part ", mib/22)},
		"backslashes alone":        {[]string{long[:32]}, `["` + strings.Repeat(`\\`, mib/2) + long[:32] + `"]`, `["` + strings.Repeat(`\\`, mib/2) + `***"]`},
		"escapes of escapes":       {parts, strings.Repeat(`\\u005c`, mib/7), strings.Repeat(`\\u005c`, mib/7)},
	} {
		r := newRedactor(tt.values)
		if _, got, err := r.clean(nil, []byte(tt.text)); err != nil || string(got) != tt.want {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
		if r.texts.work > searchMax*2/3 {
			t.Errorf("%s: %d of %d", name, r.texts.work, searchMax)
		}
	}
}

// A text made of the beginnings of a value of thousands of characters is too much work: it ends
// soon after the most there may be, with no answer in place of one half searched.
func TestSearchGivesUp(t *testing.T) {
	value := strings.Repeat("a", egress.SecretValueMaxBytes-1)
	for name, clean := range map[string]func(*redactor) (http.Header, []byte, error){
		"in the body":  func(r *redactor) (http.Header, []byte, error) { return r.clean(nil, []byte(value+value)) },
		"in a header":  func(r *redactor) (http.Header, []byte, error) { return r.clean(http.Header{"A": {value}}, []byte("a")) },
		"found in one": func(r *redactor) (http.Header, []byte, error) { return r.clean(http.Header{"A": {value + "b"}}, nil) },
	} {
		r := newRedactor([]string{value + "b"})
		r.texts.work = searchMax - 1000
		h, body, err := clean(r)
		if !errors.Is(err, errEncoding) || h != nil || body != nil {
			t.Errorf("%s: %v, %d bytes, %v", name, h, len(body), err)
		}
		if over := r.texts.work - searchMax; over > 2*r.texts.words {
			t.Errorf("%s: %d words too many", name, over)
		}
	}
}

// The oracle of the fuzz test sees a value in every form.
func TestLeaks(t *testing.T) {
	quoted, _ := json.Marshal(token)
	for _, text := range []string{token, string(quoted), url.PathEscape(token), hex.EncodeToString([]byte("x" + token)), base64.StdEncoding.EncodeToString([]byte("xy" + token + "z")),
		strings.ReplaceAll(token, "/", `\/`), url.QueryEscape(base64.StdEncoding.EncodeToString([]byte(token)))} {
		if !leaks([]byte("a "+text+" b"), token) {
			t.Errorf("%q is not seen", text)
		}
	}
	if leaks([]byte("Bearer *** and no more"), token) {
		t.Error("a leak where there is none")
	}
}
