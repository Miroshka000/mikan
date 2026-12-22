package netfetch

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"mikan/internal/egress"
)

const token = "s3cr3t/T0ken+Value=="

func cutText(value, text string) string {
	r := newRedactor([]string{value})
	return string(r.cut([]byte(text), r.texts.find([]byte(text))))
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
		"base64":                   {"<" + std.EncodeToString([]byte(token)) + ">", "<***=>"},
		"base64url, no padding":    {"<" + raw.EncodeToString([]byte(token)) + ">", "<***>"},
		"base64, one byte before":  {"<" + std.EncodeToString([]byte("u"+token)) + ">", "<d***>"},
		"base64, two bytes before": {"<" + std.EncodeToString([]byte("u:"+token)) + ">", "<dT***==>"},
		"base64, bytes behind":     {"<" + std.EncodeToString([]byte("u:"+token+"\xff\xff\xff")) + ">", "<dT***///w==>"},
		"hex":                      {hex.EncodeToString([]byte(token)), "***"},
		"hex in capitals":          {strings.ToUpper(hex.EncodeToString([]byte(token))), "***"},
		"%XX where it must":        {"?key=" + url.QueryEscape(token) + "&a=1", "?key=***&a=1"},
		"%xx in small letters":     {"?key=" + strings.ReplaceAll(url.QueryEscape(token), "%2F", "%2f"), "?key=***"},
		"%xx everywhere":           {everyByte(token), "***"},
		"PHP's slash":              {strings.ReplaceAll(token, "/", `\/`), "***"},
		"\\u everywhere":           {asRunes(token), "***"},
		"\\u of some":              {strings.ReplaceAll(token, "+", `\u002b`), "***"},
		"base64, PHP's slash":      {strings.ReplaceAll(std.EncodeToString([]byte("??>"+token)), "/", `\/`), `Pz8+***=`},
		"base64 in %XX":            {url.QueryEscape(std.EncodeToString([]byte(token))), "***%3D"},
		"%XX inside of \\u":        {strings.ReplaceAll(url.QueryEscape(token), "%", `\u0025`), "***"},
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

// The work of a search is bounded, whatever a value and a stranger's text have in common: a long
// value is found in the longest answer, and one that text and value make endless gives no answer.
func TestSearchIsBounded(t *testing.T) {
	const mib = 1 << 20
	noise := make([]byte, egress.SecretValueMaxBytes/2)
	_, _ = rand.NewChaCha8([32]byte{2}).Read(noise)
	long := hex.EncodeToString(noise)
	var addresses []string
	for i := range addressPartsMax {
		addresses = append(addresses, fmt.Sprintf("part-%d-of-the-address", i))
	}
	for name, tt := range map[string]struct {
		values []string
		text   string
		want   string // "" for no answer
	}{
		"the longest value":           {[]string{long}, strings.Repeat("<a>", mib/3) + long, strings.Repeat("<a>", mib/3) + "***"},
		"a hundred of one letter":     {[]string{strings.Repeat("a", 100)}, strings.Repeat("a", mib), "***"},
		"and the last one another":    {[]string{strings.Repeat("a", 99) + "b"}, strings.Repeat("a", mib), strings.Repeat("a", mib)},
		"an address of many parts":    {addresses, strings.Repeat("the address of a part ", mib/22), strings.Repeat("the address of a part ", mib/22)},
		"escapes alone":               {addresses, strings.Repeat(`\`, mib), strings.Repeat(`\`, mib)},
		"escapes of escapes":          {addresses, strings.Repeat(`\u005c`, mib/6), strings.Repeat(`\u005c`, mib/6)},
		"thousands of one letter":     {[]string{strings.Repeat("a", egress.SecretValueMaxBytes-1) + "b"}, strings.Repeat("a", mib), ""},
		"found again at every letter": {[]string{strings.Repeat("a", egress.SecretValueMaxBytes)}, strings.Repeat("a", mib), ""},
	} {
		start := time.Now()
		r := newRedactor(tt.values)
		_, got, err := r.clean(nil, []byte(tt.text))
		took := time.Since(start)
		t.Logf("%s: %s, %d of %d", name, took, r.texts.work, searchMax)
		if string(got) != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("%s: %d bytes, %v", name, len(got), err)
		}
		if took > 30*time.Second {
			t.Errorf("%s: it took %s", name, took)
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
