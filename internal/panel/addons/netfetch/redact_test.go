package netfetch

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

const token = "s3cr3t/T0ken+Value=="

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
		if got := string(cut(newRedactor([]string{token}).needles, []byte(tt.text))); got != tt.want {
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
		"the mark completes it":     {"abcd***efgh", "abcdabcd***efghefgh", "***"},
		"a value of one letter":     {strings.Repeat("a", 90), strings.Repeat("a", 500), "***"},
		"and one that ends in b":    {strings.Repeat("a", 90) + "b", strings.Repeat("a", 500) + "b", strings.Repeat("a", 410) + "***"},
		"places over several words": {strings.Repeat("0123456789", 30), "x" + strings.Repeat("0123456789", 30) + "y", "x***y"},
	} {
		if got := string(cut(newRedactor([]string{tt.value}).needles, []byte(tt.text))); got != tt.want {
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

// The time of a search does not hang on how a value and a stranger's text repeat themselves: the
// longest value there may be, in an answer made of it, takes seconds and not hours.
func TestCutTakesBoundedTime(t *testing.T) {
	value := strings.Repeat("a", 8191) + "b"
	start := time.Now()
	text := bytes.Repeat([]byte("a"), 1<<20)
	if got := newRedactor([]string{value}).body(text); !bytes.Equal(got, text) {
		t.Error("the text changed")
	}
	t.Logf("%s without a match", time.Since(start))
	start = time.Now()
	if got := newRedactor([]string{value[1:8000]}).body(text); string(got) != cutMark {
		t.Errorf("%d bytes left", len(got))
	}
	t.Logf("%s with one at every byte", time.Since(start))
	if took := time.Since(start); took > time.Minute {
		t.Errorf("it took %s", took)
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
