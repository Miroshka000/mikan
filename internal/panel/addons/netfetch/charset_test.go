package netfetch

import (
	"encoding/binary"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// inWide writes text in UTF-16 or, for units of 4 bytes, in UTF-32.
func inWide(text string, unit int, order binary.AppendByteOrder) string {
	var out []byte
	if unit == 4 {
		for _, r := range text {
			out = order.AppendUint32(out, uint32(r))
		}
		return string(out)
	}
	for _, u := range utf16.Encode([]rune(text)) {
		out = order.AppendUint16(out, u)
	}
	return string(out)
}

// A host that answers in UTF-16 or UTF-32 is read in UTF-8, whatever says so; one that says
// nothing has the value cut out from between its zero bytes, and bytes that are no text stay.
func TestWideAnswerIsCut(t *testing.T) {
	const jsonIn = "application/json;charset="
	le, be := binary.LittleEndian, binary.BigEndian
	doc, cut := `{"имя":"`+token+`"}`, `{"имя":"***"}`
	for name, tt := range map[string]struct{ contentType, body, want, wantType string }{
		"UTF-16BE":                     {jsonIn + "UTF-16BE", inWide(doc, 2, be), cut, jsonIn + "UTF-8"},
		"UTF-16LE":                     {jsonIn + `"utf-16le"; v=1`, inWide(doc, 2, le), cut, jsonIn + "UTF-8; v=1"},
		"UTF-16 with a mark":           {jsonIn + "utf-16", inWide("\ufeff"+doc, 2, le), cut, jsonIn + "UTF-8"},
		"UTF-16 without one, .NET":     {jsonIn + "utf-16", inWide(doc, 2, le), cut, jsonIn + "UTF-8"},
		"UTF-16 without one, Java":     {jsonIn + "utf-16", inWide(doc, 2, be), cut, jsonIn + "UTF-8"},
		"UTF-32LE":                     {jsonIn + "utf-32le", inWide(doc, 4, le), cut, jsonIn + "UTF-8"},
		"a mark alone":                 {"text/plain", inWide("\ufeff"+doc, 2, be), cut, "text/plain"},
		"UTF-32's mark alone":          {"text/plain", inWide("\ufeff"+doc, 4, le), cut, "text/plain"},
		"a pair":                       {jsonIn + "utf-16be", inWide("\U0001F511"+token, 2, be), "\U0001F511***", jsonIn + "UTF-8"},
		"nothing says so":              {"application/json", "\x00{" + inWide(token, 2, le) + "}", "\x00{***\x00}", "application/json"},
		"UTF-8 under a wrong name":     {jsonIn + "utf-16", doc, cut, jsonIn + "utf-16"},
		"an old charset":               {"text/html; charset=windows-1251", "\xea\xeb " + token, "\xea\xeb ***", "text/html; charset=windows-1251"},
		"a picture":                    {"image/png", "\x89PNG\x00\x00\xff\xfe\x00", "\x89PNG\x00\x00\xff\xfe\x00", "image/png"},
		"bytes that start like a text": {"audio/mpeg", "\xff\xfe\x00\xd8\x00\xd8", "\xff\xfe\x00\xd8\x00\xd8", "audio/mpeg"},
	} {
		h, got, err := newRedactor([]string{token}).clean(http.Header{"Content-Type": {tt.contentType}}, []byte(tt.body))
		if err != nil || string(got) != tt.want || h.Get("Content-Type") != tt.wantType {
			t.Errorf("%s: %q, %v, %v", name, got, h, err)
		}
	}
}

// A charset in which the value would not be seen is no answer, and neither is a text of the two
// orders of bytes read in the wrong one.
func TestUnreadCharsetIsRefused(t *testing.T) {
	wrongWay := inWide(strings.Repeat("\u0100", 100), 2, binary.LittleEndian) + inWide(token, 2, binary.LittleEndian)
	for name, tt := range map[string]struct{ contentType, body string }{
		"EBCDIC":          {"application/json;charset=IBM037", "\xa2\xf3\x83"},
		"UTF-7":           {"text/plain; charset=utf-7", "+AHM-"},
		"no proper type":  {";;charset = 'cp1047'", "\xa2"},
		"the wrong order": {"text/plain; charset=utf-16", wrongWay},
	} {
		h := newHost(t, answering(200, "Content-Type: "+tt.contentType, tt.body))
		r := &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s"}}
		if _, _, err := h.fetch(t, r, vault{"s": ref(token, bearer)}); refusal(t, err).Value != "encoding" {
			t.Errorf("%s: %v", name, err)
		}
		r.Secrets = nil
		if got, _, err := h.fetch(t, r, nil); err != nil || string(got.BodyBase64) != tt.body && *got.Body != tt.body {
			t.Errorf("%s without a secret: %+v, %v", name, got, err)
		}
	}
}

// The addon does not choose how the answer is written, and reads none with a secret by parts.
func TestAddonDoesNotShapeTheAnswer(t *testing.T) {
	h := newHost(t, answering(200, "", ""))
	r := &Request{Method: "GET", URL: h.at(apiHost, "/"), Headers: map[string]string{
		"accept": `text/x;charset=IBM037;q=0.5, application/json ; Charset = "utf-16" ;v=1, */*;charset=utf-7`, "Accept-Charset": "utf-16"}, Secrets: []string{"s"}}
	if _, _, err := h.fetch(t, r, vault{"s": ref(token, bearer)}); err != nil {
		t.Fatal(err)
	}
	if raw := h.request(t); !strings.Contains(raw, "Accept: text/x;q=0.5, application/json;v=1, */*\r\n") || strings.Contains(raw, "Accept-Charset") {
		t.Errorf("%s", raw)
	}
	asks := ref("application/json", manifest.Inject{Header: "Accept", Format: "{};charset=utf-16"})
	if _, _, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s"}}, vault{"s": asks}); err != nil {
		t.Fatal(err)
	}
	if raw := h.request(t); !strings.Contains(raw, "Accept: application/json\r\n") {
		t.Errorf("a secret asks for a charset: %s", raw)
	}

	sign := ref(token, manifest.Inject{SigV4: &manifest.SigV4{Service: "s3", Region: constant("eu"), KeyID: constant("AK")}})
	own := ref(token, bearer)
	own.Delivered = true
	for name, tt := range map[string]struct {
		secrets vault
		want    string
	}{
		"by reference": {vault{"s": ref(token, bearer)}, "/headers/range"}, "a signature": {vault{"s": sign}, ""}, "the addon's own": {vault{"s": own}, ""},
		"a secret's own":          {vault{"q": ref("bytes=100-", manifest.Inject{Header: "Range"})}, "/secrets/0"},
		"a signature and another": {vault{"s": sign, "q": ref(token, manifest.Inject{Query: "k"})}, "/headers/range"},
	} {
		r := &Request{Method: "GET", URL: h.at(apiHost, "/"), Headers: map[string]string{"range": "bytes=0-9"}}
		if tt.want == "/secrets/0" {
			r.Headers = nil
		}
		for secret := range tt.secrets {
			r.Secrets = append(r.Secrets, secret)
		}
		_, _, err := h.fetch(t, r, tt.secrets)
		if tt.want == "" && err != nil || tt.want != "" && refusal(t, err).Value != tt.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An Accept goes out without a charset however it is hidden, and what does not read goes with it.
func TestWithoutCharset(t *testing.T) {
	for accept, want := range map[string]string{
		"application/json": "application/json",
		"text/html, application/json;version=1; q=0.5 ,*/*;q=0.1":            "text/html, application/json;version=1;q=0.5, */*;q=0.1",
		`application/json;cha;charset="zz"rset=ISO-10646-UCS-2`:              "",
		`application/json;CharSet*0=utf-;charset*1=16, a/b;;v="1, \"2;x=3";`: `application/json, a/b;v="1, \"2;x=3"`,
		`a/b;v=";charset=utf-16", c/d;v="open, e/f;charset=utf-16, g/h`:      "a/b, e/f, g/h",
		"charset=utf-16": "",
	} {
		if got := withoutCharset(accept); got != want {
			t.Errorf("%s: %q, want %q", accept, got, want)
		}
	}
}

// Texts of the addon's own in the answer turn the guess at its order of bytes round, and another
// value among them is cut out: the secret is in the bytes all the same, so there is no answer.
func TestOrderOfBytesIsNotTheAddons(t *testing.T) {
	const known = "known-to-the-addon"
	turned := inWide(strings.Repeat("\u6100", 100)+"\u6100", 2, binary.BigEndian) + inWide(known, 2, binary.LittleEndian)
	secrets := vault{"s": ref(token, bearer), "k": ref(known, manifest.Inject{Query: "k"})}
	for name, tt := range map[string]struct{ contentType, body string }{
		"no order is named":    {"application/json;charset=ISO-10646-UCS-2", turned + inWide(token, 2, binary.BigEndian)},
		"the wrong one is":     {"application/json;charset=utf-16le", turned + inWide(token, 2, binary.BigEndian)},
		"the mark is wrong":    {"application/json;charset=utf-16be", "\xff\xfe" + turned + inWide(token, 2, binary.BigEndian)},
		"no zero byte":         {"text/plain;charset=utf-16", inWide("секретное", 2, binary.BigEndian)},
		"a mark and half pair": {"text/plain", "\xff\xfe\x00\xd8" + inWide("секретное", 2, binary.LittleEndian)},
		"JSONP behind a mark":  {"application/javascript; charset=UTF-8", "\xff\xfe" + `({"key":"` + token + `"})`},
		"a byte of no UTF-8":   {"application/json;charset=utf-16", `{"mine":"` + "\xff" + `","key":"` + token + `"}`},
		"UTF-32 out of step":   {"application/json;charset=utf-16", "abc" + inWide(token, 4, binary.LittleEndian)},
	} {
		h := newHost(t, answering(200, "Content-Type: "+tt.contentType, tt.body))
		if strings.Contains(tt.contentType, "text/plain") {
			secrets["s"] = ref("секретное", manifest.Inject{Query: "s"})
		} else {
			secrets["s"] = ref(token, bearer)
		}
		got, _, err := h.fetch(t, &Request{Method: "GET", URL: h.at(apiHost, "/"), Secrets: []string{"s", "k"}}, secrets)
		if err == nil {
			t.Errorf("%s: %+v", name, *got.Body)
		} else if refusal(t, err).Value != "encoding" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An old charset has a byte of its own for a letter beyond ASCII, and a value with one is not found by
// its bytes in UTF-8: there is no answer rather than one that may have it.
func TestAValueBeyondASCIIInAnOldCharset(t *testing.T) {
	const ascii, beyond = "a-password-of-mine", "a-pässword-of-mine"
	for _, tc := range []struct {
		value, contentType string
		refused            bool
	}{
		{beyond, "text/plain; charset=ISO-8859-1", true},
		{beyond, "text/html; charset=windows-1251", true},
		{beyond, "text/plain; charset=utf-8", false},
		{beyond, "application/json", false},
		{ascii, "text/plain; charset=ISO-8859-1", false},
	} {
		_, _, err := newRedactor([]string{tc.value}).clean(http.Header{"Content-Type": {tc.contentType}}, []byte("hello"))
		if refused := errors.Is(err, errEncoding); refused != tc.refused || !refused && err != nil {
			t.Errorf("%s in %s: %v", tc.value, tc.contentType, err)
		}
	}
}
