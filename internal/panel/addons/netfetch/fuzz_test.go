package netfetch

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
)

const inBase64Text = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// leaks reads a text as an addon after the value would, by the standard library alone: as it is
// and with its escapes of JSON undone once and twice; each of these with its %XX undone as well;
// and what in all of them is hex or base64, decoded from any character on.
func leaks(text []byte, value string) bool {
	var views [][]byte
	text = bytes.ReplaceAll(text, []byte{0}, nil) // UTF-16 in either order
	for range 3 {
		views = append(views, text, unpercented(text))
		text = unquoted(text)
	}
	for _, v := range views {
		if bytes.Contains(v, []byte(value)) {
			return true
		}
		v = bytes.ReplaceAll(bytes.ReplaceAll(v, []byte("\r"), nil), []byte("\n"), nil) // lines of base64 and hex
		for _, run := range bytes.FieldsFunc(v, func(r rune) bool { return !strings.ContainsRune("0123456789abcdefABCDEF", r) }) {
			for from := range min(2, len(run)) {
				whole := run[from:]
				if b, err := hex.DecodeString(string(whole[:len(whole)/2*2])); err == nil && bytes.Contains(b, []byte(value)) {
					return true
				}
			}
		}
		plain := strings.NewReplacer("-", "+", "_", "/").Replace(string(v))
		for run := range strings.FieldsFuncSeq(plain, func(r rune) bool { return !strings.ContainsRune(inBase64Text, r) }) {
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

// writtenForms are the forms of written, each of them with %XX and without.
const writtenForms = 7

// written gives value in one of the forms a server may write it in, some of its characters as %XX
// where form says so.
func written(value string, form uint8, around string, dice *rand.Rand) string {
	switch form % writtenForms {
	case 1:
		value = base64.StdEncoding.EncodeToString([]byte(around + value + around))
	case 2:
		value = base64.RawURLEncoding.EncodeToString([]byte(around + value + around))
	case 3:
		value = hex.EncodeToString([]byte(around + value))
	case 4:
		value = strings.ToUpper(hex.EncodeToString([]byte(value + around)))
	case 5:
		value = wrapped(base64.StdEncoding.EncodeToString([]byte(around+value)), 1+dice.IntN(76), []string{"\n", "\r\n"}[dice.IntN(2)])
	case 6:
		value = wrapped(hex.EncodeToString([]byte(value+around)), 1+dice.IntN(76), "\n")
	}
	if form/writtenForms%2 == 1 {
		value = somePercent(value, dice)
	}
	return value
}

func ascii(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r == 0 || r > unicode.MaxASCII })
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
	for form := range uint8(2 * writtenForms) {
		f.Add(token, "key=", " and more", "u:", form, uint64(form))
	}
	f.Add("ab/12cd34", "100%", "%", "", uint8(5), uint64(1))
	f.Add(`u0041\bcdef"`, `\`, `\`, "x", uint8(0), uint64(2))
	f.Add("abcd***efgh", "abcd", "efgh", "", uint8(0), uint64(3))
	f.Add("ключ-\U0001F511-значение", "\\ud83d", "\xd0", "ы", uint8(6), uint64(4))
	f.Add("%25%25%25%25", "%25", "%25", "%", uint8(5), uint64(5))
	f.Add("1234567890", "-", "e5", "7", uint8(0), uint64(6))
	f.Add(strings.Repeat("0", 97), `"`, "", "8", uint8(1), uint64(7))
	f.Fuzz(func(t *testing.T, value, before, behind, around string, form uint8, seed uint64) {
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) < egress.SecretValueMinWithHosts || len(value) > 512 || len(before)+len(behind)+len(around) > 2048 {
			t.Skip()
		}
		dice := rand.New(rand.NewPCG(seed, 0))
		r := newRedactor([]string{value})
		// A search given up, of a value that repeats, has clean refuse the answer.
		leaks := func(text []byte, value string) bool { return !r.texts.tired() && leaks(text, value) }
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
		for label, order := range map[string]binary.AppendByteOrder{"utf-16le": binary.LittleEndian, "utf-16be": binary.BigEndian} {
			text := []byte(inWide(inText, 2, order))
			_, got, err := r.clean(http.Header{"Content-Type": {"text/plain; charset=" + label}}, text)
			if err != nil && !r.texts.tired() || leaks(got, value) {
				t.Fatalf("%q, form %d in %s: %q gives %q, %v", value, form, label, inText, got, err)
			}
			for wrong, body := range map[string]string{"a mark": inWide("\ufeff", 2, order) + plain, "a wrong charset": plain + "\xff"} {
				contentType := "text/plain"
				if wrong != "a mark" {
					contentType += "; charset=" + label
				}
				_, got, err := r.clean(http.Header{"Content-Type": {contentType}}, []byte(body))
				if err == nil && (leaks(got, value) || leaks([]byte(inWide(string(got), 2, order)), value)) {
					t.Fatalf("%q, form %d, %s says it is in %s: %q gives %q", value, form, wrong, label, body, got)
				}
			}
			if got := r.body(text); ascii(value) && leaks(got, value) {
				t.Fatalf("%q, form %d in %s that nothing says it is: %q gives %q", value, form, label, inText, got)
			}
		}
		for _, echo := range []string{inText, someEscapes(inText, dice)} {
			doc := `{"a":` + jsonText(before) + `,"echo":"` + echo + `","n":[1,"` + someEscapes(value, dice) + `"]}`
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

// FuzzInject: whatever the addon writes around it and whatever the value is, the request on the
// wire is one, to the host it was allowed for, with the value in its place alone and the rest as
// the addon wrote it; and a host that gives all of it back does not give the value away.
func FuzzInject(f *testing.F) {
	for form := range uint8(8) {
		f.Add(form, token, "/bot/send%2Fall", "a=1&key=x&b=%20", `{"a":{"n":1.5},"k":[]}`)
		f.Add(form, "a/../b?c&d=e#f%2F+\"\\", "/bot//..//x", "key&key=2;c=%zz&%6bey=3", "key=1&&a=b c&%6bey")
		f.Add(form, "ключ \U0001F511 \u2028<&>", "/bot/%d0%", "?&=", " \t{ \"a\" :{ } } ")
		f.Add(form, " \ts3cr3tT0ken ", "/", "", `{"a":{}}`)
		f.Add(form, "000000000000", "/bot/ !%2F0", "0", "0")
	}
	f.Add(uint8(6), strings.Repeat("0", 87), "/", "0", "")
	secretHost := []string{apiHost}
	open := way{hosts: map[string]uint16{apiHost: 443}}
	f.Fuzz(func(t *testing.T, form uint8, value, path, query, body string) {
		if !utf8.ValidString(value) || utf8.RuneCountInString(value) < egress.SecretValueMinWithHosts || len(value) > 512 || len(path)+len(query)+len(body) > 4096 {
			t.Skip()
		}
		s := Secret{Value: value, Hosts: secretHost}
		r := Request{Method: "POST", URL: "https://" + apiHost + path + "?" + query, Body: body, Secrets: []string{"s"}, Headers: map[string]string{"X-Mine": "1"}}
		switch form % 8 {
		case 0:
			s.Inject = &manifest.Inject{Header: "X-Key", Format: "Key {}"}
		case 1:
			s.Inject = &manifest.Inject{Query: "key"}
		case 2:
			s.Inject = &manifest.Inject{Body: "/a/key"}
		case 3:
			s.Inject = &manifest.Inject{Basic: &manifest.Basic{User: constant("me")}}
		case 4:
			s.Inject = &manifest.Inject{Path: "/bot{}/"}
		case 5:
			s.Inject = &manifest.Inject{Form: "key"}
		case 6:
			s.Inject, s.Value, r.URL = &manifest.Inject{URL: true}, "https://"+apiHost+"/hook/"+url.PathEscape(value), "?"+query
		case 7:
			s.Inject = &manifest.Inject{SigV4: &manifest.SigV4{Service: []string{"s3", "sqs"}[len(body)%2], Region: constant("eu"), KeyID: constant("AK")}}
		}
		call, err := Prepare(t.Context(), &r, open, vault{"s": s}, signedAt)
		if err != nil {
			return // refused, and nothing goes out
		}
		var wire bytes.Buffer
		if err := new(Client).request(t.Context(), call).Write(&wire); err != nil {
			t.Fatalf("net/http does not send it: %v", err)
		}
		raw := bytes.Clone(wire.Bytes())
		from := bufio.NewReader(&wire)
		got, err := http.ReadRequest(from)
		if err != nil {
			t.Fatalf("no request on the wire: %v: %q", err, raw)
		}
		sent, err := io.ReadAll(got.Body)
		if err != nil || from.Buffered() > 0 || got.Host != apiHost || got.Method != "POST" {
			t.Fatalf("not one request to the host: %v: %q", err, raw)
		}
		bare := strings.TrimSpace(value)
		checkInjected(t, form%8, value, &r, got, sent)
		for name, echo := range map[string][]byte{
			"as it came":     raw,
			"in base64":      []byte(base64.StdEncoding.EncodeToString(raw)),
			"in hex":         []byte(hex.EncodeToString(raw)),
			"in JSON":        []byte(`{"echo":` + jsonText(string(raw)) + `}`),
			"in an address":  []byte("/?next=" + url.QueryEscape(string(raw))),
			"the value only": []byte(value),
			"without blanks": []byte(bare),
		} {
			search := newRedactor(call.hidden)
			cut := search.body(echo)
			if search.texts.tired() {
				continue // a value that repeats: clean refuses the answer
			}
			if leaks(cut, value) || utf8.RuneCountInString(bare) >= egress.RedactPartMin && leaks(cut, bare) {
				t.Fatalf("form %d, given back %s: %q", form%8, name, cut)
			}
		}
	})
}

// checkInjected compares what the host reads with what the addon asked for and the value in its
// place.
func checkInjected(t *testing.T, form uint8, value string, asked *Request, got *http.Request, body []byte) {
	t.Helper()
	address, err := url.Parse(asked.URL)
	if err != nil {
		t.Fatal(err)
	}
	wantQuery, wantPath, wantBody := address.Query(), address.Path, asked.Body
	written, _, _ := strings.Cut(strings.TrimPrefix(asked.URL, "https://"+apiHost), "?")
	allowed := []string{"Accept-Encoding", "Content-Length", "User-Agent", "X-Mine"}
	switch form {
	case 0:
		allowed = append(allowed, "X-Key")
		if key := got.Header.Get("X-Key"); key != strings.TrimRight("Key "+value, " \t") {
			t.Fatalf("the header has %q for %q", key, value)
		}
	case 1:
		wantQuery["key"] = []string{value}
	case 2:
		var was, is map[string]any
		if json.Unmarshal([]byte(asked.Body), &was) != nil || json.Unmarshal(body, &is) != nil {
			t.Fatalf("%q was no JSON, or %q is none", asked.Body, body)
		}
		was["a"].(map[string]any)["key"] = value
		if !reflect.DeepEqual(was, is) {
			t.Fatalf("%q became %q", asked.Body, body)
		}
		wantBody = string(body)
	case 3:
		allowed = append(allowed, "Authorization")
		if user, pass, ok := got.BasicAuth(); !ok || user != "me" || pass != value {
			t.Fatalf("signed in as %q with %q for %q", user, pass, value)
		}
	case 4:
		rest, ok := strings.CutPrefix(got.URL.EscapedPath(), "/bot")
		segment, rest, _ := strings.Cut(rest, "/")
		read, err := url.PathUnescape(segment)
		if plain, err := url.PathUnescape(rest); !ok || err != nil || "/bot/"+plain != wantPath {
			t.Fatalf("%q became %q", wantPath, got.URL.EscapedPath())
		}
		if err != nil || read != value || strings.Contains(segment, "..") {
			t.Fatalf("the segment has %q for %q", segment, value)
		}
		wantPath = got.URL.Path
	case 5:
		allowed = append(allowed, "Content-Type")
		was, _ := url.ParseQuery(asked.Body)
		was["key"] = []string{value}
		if is, _ := url.ParseQuery(string(body)); !reflect.DeepEqual(was, is) {
			t.Fatalf("%q became %q", asked.Body, body)
		}
		wantBody = string(body)
	case 6:
		wantPath, written = "/hook/"+value, "/hook/"
	case 7:
		allowed = append(allowed, "Authorization", "X-Amz-Date", "X-Amz-Content-Sha256")
		written = got.URL.EscapedPath() // S3 has %2F for a slash
		wantQuery = got.URL.Query()     // sorted, and what does not read is kept as a text
	}
	if wantPath == "" {
		wantPath, written = "/", "/"
	}
	if string(body) != wantBody || got.URL.Path != wantPath || strings.Count(got.URL.EscapedPath(), "/") != strings.Count(written, "/") || !reflect.DeepEqual(got.URL.Query(), wantQuery) {
		t.Fatalf("form %d: %q %q\nbecame %q %q", form, asked.URL, asked.Body, got.URL, body)
	}
	for name := range got.Header {
		if !slices.Contains(allowed, name) {
			t.Fatalf("a header nobody set: %s: %q", name, got.Header[name])
		}
	}
}
