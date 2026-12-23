package credscan

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"mikan/internal/panel/secure"
	"mikan/internal/panel/store/db"
)

// form is a way a value holds a text: what stands around it, and how it is written and read back.
type form struct {
	name, before, after string
	write               func(said string) string
	read                func(t testing.TB, written string) string
}

func asIs(s string) string                   { return s }
func readAsIs(_ testing.TB, s string) string { return s }

// inJSON is s as a string of JSON.
func inJSON(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// inASCII is s as a string of JSON in ASCII alone, every character an escape.
func inASCII(s string) string {
	var b strings.Builder
	for _, unit := range utf16.Encode([]rune(s)) {
		fmt.Fprintf(&b, `\u%04x`, unit)
	}
	return `"` + b.String() + `"`
}

func readJSON(t testing.TB, s string) string {
	t.Helper()
	var said string
	if err := json.Unmarshal([]byte(s), &said); err != nil {
		t.Fatalf("%v: %q", err, s)
	}
	return said
}

func readJSONTwice(t testing.TB, s string) string { return readJSON(t, readJSON(t, s)) }

var forms = []form{
	{"alone", "", "", asIs, readAsIs},
	{"in a text", "до: ", " после, 100%", asIs, readAsIs},
	{"in lines of a text", "1\n", "\n2", asIs, readAsIs},
	{"in JSON", `{"n": 1, "k" : `, `, "n":2.50e+400}`, inJSON, readJSON},
	{"as a field's name", `{"a":{`, `:[true,null]}}`, inJSON, readJSON},
	{"in JSON of ASCII", ` ["x",`, `] `, inASCII, readJSON},
	{"in JSON in JSON", `["x",`, `]`, func(s string) string { return inJSON(inJSON(s)) }, readJSONTwice},
	{"in JSON of ASCII in JSON", `["x",`, `]`, func(s string) string { return inJSON(inASCII(s)) }, readJSONTwice},
	{"in JSON in JSON of ASCII", `["x",`, `]`, func(s string) string { return inASCII(inJSON(s)) }, readJSONTwice},
}

// A credential of each kind goes out of a value however its text is written, and all else in the
// value stays as it was.
func TestRedactCutsEachCredential(t *testing.T) {
	w := newWorld(t)
	for _, c := range w.credentials() {
		for _, f := range forms {
			name := c.name + " " + f.name
			value := f.before + f.write(c.text) + f.after
			clean, removed := redacted(t, value, w.loaded(t, []byte(value)))
			if want := removedOnce(c); !reflect.DeepEqual(removed, want) {
				t.Errorf("%s: removed %+v, want %+v", name, removed, want)
			}
			inner, okBefore := strings.CutPrefix(clean, f.before)
			inner, okAfter := strings.CutSuffix(inner, f.after)
			if !okBefore || !okAfter {
				t.Errorf("%s: what stood around it changed: %q", name, clean)
				continue
			}
			if left := f.read(t, inner); left != c.left {
				t.Errorf("%s: left %q, want %q", name, left, c.left)
			}
		}
	}
}

// removedOnce is what Redact says of c found once.
func removedOnce(c credential) []Removed {
	r := Removed{Kind: c.kind, Count: 1}
	if c.kind == KindAPIKey {
		r.APIKeyHash = secure.SHA256Hex(c.text)
	}
	return []Removed{r}
}

// A value with no credential comes back byte for byte, whatever it is.
func TestRedactLeavesTheRestAlone(t *testing.T) {
	for _, value := range []string{
		"", " ", "null", "0", `""`, "Привет! 100% \\ & \"кавычки\"",
		"{ \"b\":1,\r\n\t\"a\":2,\"b\":3 }", // a name twice, not in order, spaces
		`[12345678901234567890123, 1e400, -0.0, 1E-7]`,
		// Numbers that are hex of a text: "12345678901234567890" say, or a third of DECIMAL128.
		`{"balance":3132333435363738393031323334353637383930,"note":"keep me"}`, `[0.3333333333333333333333333333333333]`,
		`3132333435363738393031323334353637383930`, `{"in":"{\"id\":3132333435363738393031323334353637383930}"}`,
		`{"u":"\u0416\/\u003cb\u003e\ud83d\ude00","v":"\ud800"}`,
		`{"half": `, "a,b;c\n1,2;3\n", "%7B%22a%22%3A1%7D", "&amp;&#1046;",
		"\x80\x02}q\x00X\x04\x00\x00\x00nameq\x01K\x01s.", "\xff\xfe\x00", "m\x00i\x00",
		apiKeyPrefix + "short", "<removed: panel credential>", "removed-panel-credential-Ab3dEf9hKm5nPq7r",
		"https://example.com/catalog/items?page=2&sort=price#top",
		"data:image/png;base64," + strings.Repeat("iVBORw0KGgoAAAANSUhEUgAA", 100),
	} {
		w := newWorld(t)
		clean, removed := redacted(t, value, w.loaded(t, []byte(value)))
		if removed != nil || clean != value {
			t.Errorf("%q: left %q, removed %+v", value, clean, removed)
		}
	}
}

// What is cut out of JSON is the credential alone: names that come twice, long numbers, spaces and
// the way every other character is written stay as they were.
func TestRedactKeepsTheRestOfJSON(t *testing.T) {
	w := newWorld(t)
	value := "{ \"a\" : \"\\u0416 " + w.apiKey + "\\/\\u003c\",\r\n\t\"a\":12345678901234567890123,\"b\":1e400 , \"c\":[\"" + w.subToken + "\\n\"] }"
	want := "{ \"a\" : \"\\u0416 " + Marker + "\\/\\u003c\",\r\n\t\"a\":12345678901234567890123,\"b\":1e400 , \"c\":[\"" + Marker + "\\n\"] }"
	if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
		t.Fatalf("left %q\nwant %q", clean, want)
	}
}

// A number that is a subscription's token becomes a string: JSON stays JSON, at each depth.
func TestRedactReplacesANumber(t *testing.T) {
	digits := "123456789012345678901234"
	w := newWorld(t)
	w.rows = append(w.rows, db.CredscanSecretsRow{Source: fromUsers, Secret: digits})
	for value, want := range map[string]string{
		digits:                             `"` + Marker + `"`,
		`{"id":` + digits + `}`:            `{"id":"` + Marker + `"}`,
		`[1, -` + digits + ` ,2 ]`:         `[1, "` + Marker + `" ,2 ]`,
		`{"in":"{\"id\":` + digits + `}"}`: `{"in":"{\"id\":\"` + Marker + `\"}"}`,
		`["` + digits + `"]`:               `["` + Marker + `"]`,
	} {
		if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
			t.Errorf("%s: left %s, want %s", value, clean, want)
		}
	}
}

// Fields that were told apart by a credential in their names stay apart, in JSON inside a string
// too: the second name alike gets a number, past those a value has already.
func TestRedactKeepsFieldsApart(t *testing.T) {
	w := newWorld(t)
	a, b, c := w.subToken, secure.Token(24), secure.Token(24)
	w.rows = append(w.rows, db.CredscanSecretsRow{Source: fromUsers, Secret: b}, db.CredscanSecretsRow{Source: fromUsers, Secret: c})
	for _, v := range []struct{ name, value, want string }{
		{"names of tokens", `{"` + a + `":1,"` + b + `":2,"` + c + `":3}`, `{"` + Marker + `":1,"` + Marker + ` #2":2,"` + Marker + ` #3":3}`},
		{"names around tokens", `{"u:` + a + `:x":1,"u:` + b + `:x":2,"v:` + c + `":3}`, `{"u:` + Marker + `:x":1,"u:` + Marker + `:x #2":2,"v:` + Marker + `":3}`},
		{"names written apart", `{"u ` + a + `":1,"\u0075 ` + b + `":2}`, `{"u ` + Marker + `":1,"\u0075 ` + Marker + ` #2":2}`},
		{"in two objects", `[{"` + a + `":1},{"` + b + `":2}]`, `[{"` + Marker + `":1},{"` + Marker + ` #2":2}]`},
		{"values are no names", `{"a":"` + a + `","b":"` + b + `"}`, `{"a":"` + Marker + `","b":"` + Marker + `"}`},
		{"JSON in JSON", inJSON(`{"` + a + `":1,"` + b + `":2}`), inJSONUnescaped(`{"` + Marker + `":1,"` + Marker + ` #2":2}`)},
		{"names cut before", `{"` + a + `":1,"` + Marker + `":2,"\u003cremoved: panel credential> #2":3}`, `{"` + Marker + ` #3":1,"` + Marker + `":2,"\u003cremoved: panel credential> #2":3}`},
	} {
		if clean, _ := redacted(t, v.value, w.loaded(t, []byte(v.value))); clean != v.want {
			t.Errorf("%s: left %s, want %s", v.name, clean, v.want)
		}
	}
}

// inJSONUnescaped is s as a string of JSON with < and > as they are.
func inJSONUnescaped(s string) string {
	return strings.NewReplacer(`\u003c`, "<", `\u003e`, ">").Replace(inJSON(s))
}

// Of an address under the subscriptions' path nothing is left, up to what cannot be a part of it.
func TestRedactCutsTheWholeAddress(t *testing.T) {
	w := newWorld(t)
	link := "https://sub.example.com:8443/" + w.subPath
	for value, want := range map[string]string{
		link:                                 Marker,
		link + "/" + secure.Token(24):        Marker,
		link + "/abc?format=clash&x=1#Мой":   Marker + "Мой",
		"(" + link + "/abc), и ещё":          "(" + Marker + "), и ещё",
		"[подписка](" + link + "/abc)":       "[подписка](" + Marker + ")",
		`<a href="` + link + `/abc">тут</a>`: `<a href="` + Marker + `">тут</a>`,
		`<a href='` + link + `'>тут</a>`:     `<a href='` + Marker + `'>тут</a>`,
		"Вот: " + link + ", держите.":        "Вот: " + Marker + ", держите.",
		"Вот: " + link + ".":                 "Вот: " + Marker + ".",
		"1;" + link + "/abc;active\n2;x":     "1;" + Marker + ";active\n2;x",
		"happ://add/" + link + "/abc#VPN":    "happ://add/" + Marker,
		link + "/a " + link + "/b":           Marker + " " + Marker,
		link + "/a/" + link + "/b":           Marker,
		"HTTPS://[2001:db8::1]/" + w.subPath: Marker,
	} {
		if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
			t.Errorf("%q: left %q, want %q", value, clean, want)
		}
	}
}

// What is a credential only once its %XX are decoded goes with the whole stretch around it, up
// to the spaces and the quotes: half an encoded address is of no use to an addon.
func TestRedactCutsAnEncodedStretchWhole(t *testing.T) {
	w := newWorld(t)
	address := "https://panel.example.com:8443/" + w.subPath + "/" + w.subToken
	deep := "clash://install-config?url=" + url.QueryEscape(address) + "&name=VPN"
	share := "https://t.me/share/url?url=" + url.QueryEscape(deep)
	for value, want := range map[string]string{
		deep: Marker,
		"Нажмите " + deep + " и готово":     "Нажмите " + Marker + " и готово",
		`<a href="` + share + `">тут</a>`:   `<a href="` + Marker + `">тут</a>`,
		`{"app":"` + deep + `","n":1}`:      `{"app":"` + Marker + `","n":1}`,
		`{"app":"x\n` + deep + `\n","n":1}`: `{"app":"x\n` + Marker + `\n","n":1}`,
		`{"a":"x\n` + deep + `\n"} {}`:      `{"a":"x\n` + Marker + `\n"} {}`,
		"id=%3D" + w.subToken + " x":        Marker + " x",
		// Found as it stands, it goes alone: the name after it is no part of it.
		"https://old.example.com/" + w.subToken + "?name=%D0%9C": "https://old.example.com/" + Marker + "?name=%D0%9C",
	} {
		if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
			t.Errorf("%q: left %q, want %q", value, clean, want)
		}
	}
}

// Bytes that are no text keep their length, the mark cut short or drawn out with spaces: the
// lengths and places a format writes stay true. A letter right beside a string is a byte of the
// format's there, and hides no credential.
func TestRedactKeepsTheLengthOfBinary(t *testing.T) {
	w := newWorld(t)
	key, bot := apiKeyPrefix+secure.Token(apiKeyLen), botToken()
	drawn := Marker + strings.Repeat(" ", len(key)-len(Marker))
	short := Marker[:len(w.subToken)-1] + ">"
	for name, v := range map[string]struct{ value, want string }{
		// {"panel_key": key, "n": 65} by pickle of protocol 2, whose q puts a string by.
		"pickle":          {"\x80\x02}q\x00(X\x09\x00\x00\x00panel_keyq\x01X\x2b\x00\x00\x00" + key + "q\x02X\x01\x00\x00\x00nq\x03KAu.", "\x80\x02}q\x00(X\x09\x00\x00\x00panel_keyq\x01X\x2b\x00\x00\x00" + drawn + "q\x02X\x01\x00\x00\x00nq\x03KAu."},
		"pickle, a token": {"\x80\x02X\x18\x00\x00\x00" + w.subToken + "q\x00.", "\x80\x02X\x18\x00\x00\x00" + short + "q\x00."},
		"msgpack":         {"\x93\xb8" + w.subToken + "A\xd9\x2b" + key + "z", "\x93\xb8" + short + "A\xd9\x2b" + drawn + "z"},
		"protobuf":        {"\x0a\x2b" + key + "2\x18" + w.subToken + "\x38\x01", "\x0a\x2b" + drawn + "2\x18" + short + "\x38\x01"},
		"names beside it": {"\x01" + w.subToken + "subscription\x01", "\x01" + short + "subscription\x01"},
		"a row of SQLite": {"\x04\x2f\x3d\x01panel_key" + key + "\x07ivan" + w.subToken + "\x01", "\x04\x2f\x3d\x01panel_key" + drawn + "\x07ivan" + short + "\x01"},
		// The addon's own bot: its token is somebody's too. A number and a hash after a colon are none.
		"pickle, a bot":    {"\x80\x02X\x2e\x00\x00\x00" + bot + "q\x00X\x4a\x00\x00\x00123456789:" + strings.Repeat("ab", 32) + "q\x01.", "\x80\x02X\x2e\x00\x00\x00" + fit("", "", len(bot)) + "q\x00X\x4a\x00\x00\x00123456789:" + strings.Repeat("ab", 32) + "q\x01."},
		"a bot and a name": {"\x01" + bot + "username\x02", "\x01" + fit("", "", len(bot)) + "username\x02"},
		"a name and a bot": {"\x01ivan" + bot + "\x02", "\x01ivan" + fit("", "", len(bot)) + "\x02"},
		"in color":         {"\x1b[32m" + key + "\x1b[0m", "\x1b[32m" + drawn + "\x1b[0m"},
		"an address":       {"\xff https://203.0.113.7/" + w.subPath + "/xq\x01", "\xff " + fit("", "", len("https://203.0.113.7/"+w.subPath)) + "/xq\x01"},
		"JSON of Latin-1":  {`{"name":"Caf` + "\xe9" + `","key":"\u0020` + key + `"}`, `{"name":"Caf` + "\xe9" + `","key":"\u0020` + drawn + `"}`},
		"names of Latin-1": {`{"` + "\xe9" + `":0,"` + w.subToken + `":1}`, `{"` + "\xe9" + `":0,"` + short + `":1}`},
	} {
		if clean, _ := redacted(t, v.value, w.loaded(t, []byte(v.value))); clean != v.want {
			t.Errorf("%s: left %q\nwant %q", name, clean, v.want)
		}
	}
	digits := "123456789012345678901234"
	w.rows = append(w.rows, db.CredscanSecretsRow{Source: fromUsers, Secret: digits})
	value, want := `["`+"\xe9"+`",`+digits+`]`, `["`+"\xe9"+`","`+Marker[:len(digits)-3]+`>"]`
	if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
		t.Errorf("a number: left %q, want %q", clean, want)
	}
}

// A credential shows through each way a text is written in another: the escapes of JSON where the
// whole is no JSON, those of Markdown and HTML, %XX over and over, UTF-16, and, for the panel's
// own secrets alone, base64 and hex.
func TestRedactReadsThroughEncodings(t *testing.T) {
	w := newWorld(t)
	key, address := w.apiKey, "https://panel.example.com:8443/"+w.subPath+"/"+w.subToken
	markdown := strings.NewReplacer("_", `\_`, "-", `\-`, ".", `\.`, "=", `\=`)
	utf16LE := func(s string) string { return strings.Join(strings.Split(s, ""), "\x00") + "\x00" }
	basic := base64.StdEncoding.EncodeToString([]byte("admin:" + key))
	start := base64.RawURLEncoding.EncodeToString([]byte("sub_" + w.subToken))
	for _, v := range []struct{ name, value, want string }{
		{"lines of JSON", `{"k":"` + strings.ReplaceAll(address, "/", `\/`) + `"}` + "\n" + `{"k":"\u006d` + key[1:] + `"}`, `{"k":"` + Marker + `"}` + "\n" + `{"k":"` + Marker + `"}`},
		{"a line of a log", `12:30 INFO saved {"key":"\n` + key + `"}`, `12:30 INFO saved {"key":"\n` + Marker + `"}`},
		{"Markdown", "Ключ: *" + markdown.Replace(key) + "*", "Ключ: *" + Marker + "*"},
		{"Markdown in JSON", `{"text":` + inJSON("Ключ: "+markdown.Replace(key)) + `}`, `{"text":"Ключ: ` + Marker + `"}`},
		{"a node's key in Markdown", markdown.Replace(w.nodeKey), Marker},
		{"HTML", "<b>mk&#95;" + key[3:] + "</b>", "<b>" + Marker + "</b>"},
		{"a dash by its name in HTML", "<b>mk&UnderBar;" + key[3:] + "</b>", "<b>" + Marker + "</b>"},
		{"slashes of HTML", `<a href="` + strings.ReplaceAll(address, "/", "&#x2F;") + `">`, `<a href="` + Marker + `">`},
		{"a password in HTML", "<i>" + strings.NewReplacer("&", "&amp;", `"`, "&quot;").Replace(w.password) + "</i>", "<i>" + Marker + "</i>"},
		{"%XX in JSON in %XX", url.QueryEscape(`{"u":` + inJSON(url.QueryEscape(address)) + `}`), Marker},
		{"%XX of the escapes of JSON", url.QueryEscape(`{"k":"\u006d` + key[1:] + `"}`), Marker},
		{"UTF-16", utf16LE("ключ " + key), utf16LE("ключ ") + fit("", "", 2*len(key)-1) + "\x00"},
		{"base64", "Authorization: Basic " + basic, "Authorization: Basic " + Marker},
		{"base64 in JSON", `{"h":"Basic ` + basic + `"}`, `{"h":"Basic ` + Marker + `"}`},
		{"base64 of a start link", "https://t.me/shop_bot?start=" + start, "https://t.me/shop_bot?start=" + Marker},
		{"base64 of an address", "sub://" + base64.StdEncoding.EncodeToString([]byte(address)), "sub:" + Marker},
		{"base64 of a pickle", base64.StdEncoding.EncodeToString([]byte("\x80\x02X\x18\x00\x00\x00" + w.subToken + "q\x00.")), Marker},
		{"escapes in base64", base64.StdEncoding.EncodeToString([]byte(`{"k":"\n`+key+`"}`)) + " " + base64.StdEncoding.EncodeToString([]byte(url.QueryEscape(address))), Marker + " " + Marker},
		{"a key of the panel's in lines", "Ключ:\n" + w.minted[:20] + "\n" + w.minted[20:] + "\nend", "Ключ:\n" + Marker + "\nend"},
		{"hex", `'\x` + hex.EncodeToString([]byte("key="+key)) + `'`, `'\x` + Marker + `'`},
	} {
		if clean, _ := redacted(t, v.value, w.loaded(t, []byte(v.value))); clean != v.want {
			t.Errorf("%s: left %q\nwant %q", v.name, clean, v.want)
		}
	}
	// A shape in base64 is somebody's sign-in with a number and a password, not the panel's.
	other := "Basic " + base64.StdEncoding.EncodeToString([]byte(botToken()))
	if clean, removed := redacted(t, other, w.loaded(t, []byte(other))); removed != nil {
		t.Errorf("a shape in base64: left %q", clean)
	}
}

// Base64 broken into lines, as MIME and Python's codecs.encode(…, "base64") break it, is read
// across them: the lines a credential is in go, the others stay.
func TestRedactReadsBase64AcrossLines(t *testing.T) {
	w := newWorld(t)
	filler := "the shop is open, 12 of its 40 plans are sold out by noon" // the bytes of one line
	for name, content := range map[string]string{
		"a text":   filler + filler[:40] + " " + w.minted + " " + filler,
		"a pickle": "\x80\x02" + filler[:55] + filler[:35] + "X\x2b\x00\x00\x00" + w.minted + "q\x01" + filler,
	} {
		var lines []string
		for line := range slices.Chunk([]byte(base64.StdEncoding.EncodeToString([]byte(content))), 76) {
			lines = append(lines, string(line))
		}
		value, want := strings.Join(lines, "\n")+"\n", lines[0]+"\n"+Marker+"\n"+lines[3]+"\n"
		for _, v := range []struct{ value, want string }{
			{value, want}, {"state\n" + value + "end", "state\n" + want + "end"}, {inJSON("a\n" + value), inJSONUnescaped("a\n" + want)},
			{strings.ReplaceAll(value, "\n", "\r\n"), strings.ReplaceAll(want, "\n", "\r\n")},
		} {
			if clean, _ := redacted(t, v.value, w.loaded(t, []byte(v.value))); clean != v.want {
				t.Errorf("%s: left %q\nwant %q", name, clean, v.want)
			}
		}
	}
}

// A token joined to words by "_" or "-", as the payload of a bot's start link is, goes alone; the
// words beside it stay unless they are long enough to be a token nobody has looked up.
func TestRedactFindsTokensJoinedToWords(t *testing.T) {
	w := newWorld(t)
	long := "the-notes-of-the-subscription"
	for value, want := range map[string]string{
		"https://t.me/shop_bot?start=sub_" + w.subToken: "https://t.me/shop_bot?start=sub_" + Marker,
		"ref-" + w.subToken + "_3d":                     "ref-" + Marker + "_3d",
		"user_42_" + w.subToken:                         "user_42_" + Marker,
		long + "_" + w.subToken:                         Marker,
		long + "_" + w.subToken + "_x " + long:          Marker + "_x " + long,
	} {
		if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
			t.Errorf("%q: left %q, want %q", value, clean, want)
		}
	}
}

// A list of tokens joined by characters base64 has as well is no image, however long it is.
func TestRedactFindsTokensInALongRun(t *testing.T) {
	w := newWorld(t)
	list := slices.Repeat([]string{secure.Token(subTokenLen)}, 2*maxBlob/subTokenLen)
	for _, joint := range []string{"/", "+", "=", "-", "_", "%3D"} {
		value, want := strings.Join(append(list, w.subToken), joint), strings.Join(append(list, Marker), joint)
		if joint == "%3D" {
			want = Marker // found once decoded, so with the stretch around it
		}
		if clean, _ := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
			t.Errorf("joined by %q: left …%q", joint, clean[max(0, len(clean)-80):])
		}
	}
}

// A node's key broken into lines is the key all the same: whoever reads it skips the breaks.
func TestRedactFindsABrokenNodeKey(t *testing.T) {
	w := newWorld(t)
	var lines []string
	for part := range slices.Chunk([]byte(w.nodeKey), 76) {
		lines = append(lines, string(part))
	}
	for _, eol := range []string{"\n", "\r\n"} {
		value := "ключ:" + eol + strings.Join(lines, eol) + eol + "конец"
		want := "ключ:" + eol + Marker + eol + "конец"
		if clean, removed := redacted(t, value, w.loaded(t, []byte(value))); clean != want {
			t.Errorf("left %q\nwant %q, removed %+v", clean, want, removed)
		}
	}
}

// What was removed is counted by kind, an API key by its hash: the hash is what tells which key
// of the panel's to revoke, wherever in the value the key was.
func TestRedactCountsWhatItRemoved(t *testing.T) {
	w := newWorld(t)
	other := apiKeyPrefix + secure.Token(apiKeyLen)
	address := "https://203.0.113.7/" + w.subPath + "/" + w.subToken
	value := `{"a":"` + w.apiKey + `","b":["` + other + `","` + w.apiKey + `"],"c":"` + address + `","d":"` + w.subToken +
		`","e":"` + address + `?key=` + other + `","f":"x%3D` + w.apiKey + `%26y%3D` + other + `"}`
	_, removed := redacted(t, value, w.loaded(t, []byte(value)))
	want := []Removed{
		{Kind: KindAPIKey, APIKeyHash: secure.SHA256Hex(w.apiKey), Count: 3},
		{Kind: KindAPIKey, APIKeyHash: secure.SHA256Hex(other), Count: 3},
		{Kind: KindSubscriptionLink, Count: 2},
		{Kind: KindSubscriptionToken, Count: 1},
	}
	if !reflect.DeepEqual(removed, want) {
		t.Fatalf("removed %+v\nwant    %+v", removed, want)
	}
	if line := fmt.Sprintf("%+v", removed); strings.Contains(line, w.apiKey) || strings.Contains(line, w.subToken) {
		t.Fatalf("what was removed carries a credential: %s", line)
	}
}

// Past a limit, and where LoadSecrets was given another value, nothing of a value was checked to
// its end: it is replaced whole, a document of JSON by a string, bytes that are no text by as many.
// The API keys seen in it are told all the same.
func TestRedactReplacesWholeWhatItCannotCheck(t *testing.T) {
	w := newWorld(t)
	key := apiKeyPrefix + secure.Token(apiKeyLen)
	keyFound := Removed{Kind: KindAPIKey, APIKeyHash: secure.SHA256Hex(key), Count: 1}
	tooLarge := Removed{Kind: KindTooLarge, Count: 1}
	unread := w.loaded(t, []byte("another value"))
	many := make([]string, maxNodeKeys+1)
	for i := range many {
		many[i], _ = nodeKey(t)
	}
	keys := strings.Join(many, " ")
	for _, v := range []struct {
		name, value, want string
		s                 PanelSecrets
		removed           []Removed
	}{
		{"a text", "a-word-nobody-asked-about, " + key, Marker, unread, []Removed{keyFound, tooLarge}},
		{"JSON", `{"k":"` + key + `","w":"a-word-nobody-asked-about"}`, `"` + Marker + `"`, unread, []Removed{keyFound, tooLarge}},
		{"bytes", "\xffa-word-nobody-asked-about", fit("", "", 26), unread, []Removed{tooLarge}},
		{"more node keys than are decoded", keys, Marker, w.loaded(t, []byte(keys)), []Removed{tooLarge}},
		{"longer than a string scanned", strings.Repeat("a ", MaxString/2) + "b", Marker, PanelSecrets{}, []Removed{tooLarge}},
	} {
		clean, removed := redacted(t, v.value, v.s)
		if clean != v.want || !reflect.DeepEqual(removed, v.removed) {
			t.Errorf("%s: left %.80q, removed %+v; want %q, %+v", v.name, clean, removed, v.want, v.removed)
		}
	}
}

// Secrets loaded for a value given as JSON serve its bytes: a line break before a long word is an
// "n" at its beginning to who reads the text of the JSON, and that word was asked about too.
func TestRedactWithSecretsLoadedForJSON(t *testing.T) {
	w := newWorld(t)
	value := `{"id":"x\n550e8400-e29b-41d4-a716-446655440000","t":"` + w.subToken + `"}`
	want := strings.Replace(value, w.subToken, Marker, 1)
	if clean, removed := redacted(t, value, w.loaded(t, json.RawMessage(value))); clean != want {
		t.Fatalf("left %q, want %q; removed %+v", clean, want, removed)
	}
}

// The name of a key of an addon's store takes no spaces and no angle brackets: a credential in it
// goes with a mark of its own, different each time, so that the rows of a thousand
// subscriptions stay a thousand rows.
func TestRedactKeyKeepsRowsApart(t *testing.T) {
	w := newWorld(t)
	seen := map[string]bool{}
	for range 1000 {
		key := "sub:" + w.subToken + ":state"
		clean, removed := RedactKey(key, w.loaded(t, key))
		mark, ok := strings.CutPrefix(clean, "sub:"+keyMarker)
		mark, end := strings.CutSuffix(mark, ":state")
		if !ok || !end || len(mark) != keyMarkerRandom || seen[clean] {
			t.Fatalf("%q", clean)
		}
		seen[clean] = true
		if want := []Removed{{Kind: KindSubscriptionToken, Count: 1}}; !reflect.DeepEqual(removed, want) {
			t.Fatalf("removed %+v, want %+v", removed, want)
		}
		if again, more := RedactKey(clean, w.loaded(t, clean)); again != clean || more != nil {
			t.Fatalf("%q again: %q, %+v", clean, again, more)
		}
	}
}

// The mark in a key is no credential by its shape, whatever stands before it: after the id of a
// user in Telegram and a colon it could be the token of a bot.
func TestRedactKeyLeavesNoShape(t *testing.T) {
	w := newWorld(t)
	for _, before := range []string{"123456789:", "123456789:sub_", "state/12345:"} {
		key := before + w.subToken
		clean, removed := RedactKey(key, w.loaded(t, key))
		if len(removed) != 1 || !strings.HasPrefix(clean, before+keyMarker) {
			t.Errorf("%q became %q, removed %+v", key, clean, removed)
		}
		if f := Scan(clean, w.loaded(t, clean)); f != nil {
			t.Errorf("%q: %+v", clean, f)
		}
	}
}

// LiveOnly looks for the panel's own secrets alone: a key of a payment provider that is shaped as
// a bot's token or a webhook's secret passes, the panel's own do not.
func TestLiveOnlyComparesByValueAlone(t *testing.T) {
	w := newWorld(t)
	provider := []string{
		"12345:AA" + secure.Token(33), "123456789:" + secure.Token(35), webhookSecretPrefix + secure.Token(webhookSecretLen),
		apiKeyPrefix + secure.Token(apiKeyLen),
	}
	for _, v := range provider {
		s := w.loaded(t, v)
		if f := Scan(v, s); f == nil {
			t.Errorf("%.12s…: no shape", v)
		}
		if f := Scan(v, s.LiveOnly()); f != nil {
			t.Errorf("%.12s…: finding %+v by value alone", v, f)
		}
		if clean, removed := Redact([]byte(v), s.LiveOnly()); string(clean) != v || removed != nil {
			t.Errorf("%.12s…: removed %+v by value alone", v, removed)
		}
	}
	live, minted := []string{w.bot, w.webhook, w.apiKey, w.subToken, w.imported, w.password, w.nodeKey, marzbanToken}, newWorld(t)
	minted.apiKey, minted.webhook = apiKeyPrefix+secure.Token(apiKeyLen), webhookSecretPrefix+secure.Token(webhookSecretLen)
	minted.rows = []db.CredscanSecretsRow{{Source: fromAPIKeys, Secret: secure.SHA256Hex(minted.apiKey)}, {Source: fromWebhooks, Secret: minted.webhook}}
	for _, v := range live {
		if f := Scan(v, w.loaded(t, v).LiveOnly()); f == nil {
			t.Errorf("%.12s…: a live secret passed", v)
		}
	}
	for _, v := range []string{minted.apiKey, minted.webhook, minted.apiKey + "_old", "x_" + minted.webhook + "-2"} {
		if f := Scan(v, minted.loaded(t, v).LiveOnly()); f == nil || f.Kind == KindTooLarge {
			t.Errorf("%.12s…: finding %+v, want the live secret", v, f)
		}
	}
	s := w.loaded(t, provider[0])
	if _ = s.LiveOnly(); Scan(provider[0], s) == nil {
		t.Error("LiveOnly changed the secrets it was asked of")
	}
}

// The strings of JSON inside a string are read as what they say by a scan too, and so is each
// encoding a redaction reads: it leaves nothing a scan finds.
func TestScanReadsThroughEncodings(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		name  string
		value any
		kind  Kind
	}{
		{"an escape in JSON in a string", map[string]any{"k": `{"a":"\u006d` + w.apiKey[1:] + `"}`}, KindAPIKey},
		{"Markdown", []any{`mk\_` + w.apiKey[3:]}, KindAPIKey},
		{"base64", "Basic " + base64.StdEncoding.EncodeToString([]byte("admin:"+w.apiKey)), KindAPIKey},
		{"joined to a word", "sub_" + w.subToken, KindSubscriptionToken},
		{"at the end of a text", "Адрес: https://sub.example.com/" + w.subPath + ".", KindSubscriptionLink},
	} {
		wantKind(t, c.name, Scan(c.value, w.loaded(t, c.value)), c.kind, w.apiKey)
	}
}

// The time a value takes grows as its length does, whatever it is made of: 64 KiB of nothing but
// the beginnings of credentials, of escapes and of quotes inside of quotes take no longer than a
// blink.
func TestRedactTakesLinearTime(t *testing.T) {
	const size = 64 << 10
	w := newWorld(t)
	fill := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	nested := "x"
	for len(nested) < size/2 {
		nested = inJSON(nested)
	}
	values := map[string]string{
		"nested JSON":  nested,
		"JSON of keys": `{"` + strings.Join(slices.Repeat([]string{w.subToken}, size/40), `":1,"`) + `":1}`,
	}
	for _, unit := range []string{
		apiKeyPrefix, nodeKeyPrefix, "%25", "%2525", "%", `\`, `\\`, `\u0025`, "&", "&amp;", "&;", ":", "1234567:", "https://", "/" + w.subPath,
		"https://h/" + w.subPath + "/", "a.", "eyJ.", "_", "a_", "0", "aa ", "\x00", "\x00a", `"`, `["`, "<", w.subToken + " ", w.subToken + "%20", "mk_\x01",
		"\n", "ab\n", "YWJj\n", `\n`, w.subToken + "\n", "mikan1.\n", apiKeyPrefix + strings.Repeat("a", apiKeyLen) + `\u0041`, base64.StdEncoding.EncodeToString([]byte(w.subToken + ";;;")),
	} {
		values[fmt.Sprintf("%.24q over and over", unit)] = fill(unit)
		values[fmt.Sprintf("%.24q over and over in JSON", unit)] = inJSON(fill(unit))
	}
	for name, value := range values {
		s := w.loaded(t, []byte(value))
		began := time.Now()
		Redact([]byte(value), s)
		if took := time.Since(began); took > time.Second {
			t.Errorf("%s: %d bytes took %s", name, len(value), took)
		}
	}
}
