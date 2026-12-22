package netfetch

import (
	"encoding/binary"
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
	if raw := h.request(t); !strings.Contains(raw, "Accept: text/x;q=0.5, application/json ;v=1, */*\r\n") || strings.Contains(raw, "Accept-Charset") {
		t.Errorf("%s", raw)
	}

	sign := ref(token, manifest.Inject{SigV4: &manifest.SigV4{Service: "s3", Region: constant("eu"), KeyID: constant("AK")}})
	own := ref(token, bearer)
	own.Delivered = true
	for name, tt := range map[string]struct {
		secrets vault
		want    string
	}{
		"by reference": {vault{"s": ref(token, bearer)}, "/headers/range"}, "a signature": {vault{"s": sign}, ""}, "the addon's own": {vault{"s": own}, ""},
		"a signature and another": {vault{"s": sign, "q": ref(token, manifest.Inject{Query: "k"})}, "/headers/range"},
	} {
		r := &Request{Method: "GET", URL: h.at(apiHost, "/"), Headers: map[string]string{"range": "bytes=0-9"}}
		for secret := range tt.secrets {
			r.Secrets = append(r.Secrets, secret)
		}
		_, _, err := h.fetch(t, r, tt.secrets)
		if tt.want == "" && err != nil || tt.want != "" && refusal(t, err).Value != tt.want {
			t.Errorf("%s: %v", name, err)
		}
	}
}
