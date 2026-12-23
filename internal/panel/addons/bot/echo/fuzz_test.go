package echo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

// Whatever is around a secret in a document, none of its forms is left, and a document without
// one stays as it is.
func FuzzRedact(f *testing.F) {
	for _, s := range []string{
		`{"text":"SECRET","entities":[{"type":"url","offset":0,"length":6}]}`,
		`{"result":{"caption":"а SECRET.","caption_entities":[{"type":"bold","offset":1,"length":3}]}}`,
		`{"reply_to_message":{"chat":{"id":7},"message_id":1,"text":"SECRET"},"quote":{"text":"SECRET","position":0}}`,
		`{"a":[1e400,-0,"\ud83c\udf4a SECRET\/x?y=%2f"],"SECRET":null}`,
		`{"pinned_message":{"text":"SECRET"},"b":"sub://U0VDUkVU"}`,
	} {
		f.Add(s)
	}
	secrets := []string{link, happ, "/start " + linkCode, "https://t.me/b?start=" + linkCode, "x://y?u=" + url.QueryEscape(link), "sub://" + base64.StdEncoding.EncodeToString([]byte(link))}
	r, _ := newTest()
	f.Fuzz(func(t *testing.T, doc string) {
		once, err := r.Updates(context.Background(), "iid", [][]byte{[]byte(doc)})
		if err != nil {
			return
		}
		again, err := r.Updates(context.Background(), "iid", once)
		if err != nil || !bytes.Equal(again[0], once[0]) {
			t.Fatalf("%q is cleaned to %q, and that to %q, %v", doc, once, again, err)
		}
		for _, secret := range secrets {
			// A letter may be glued to its end, but to base64, where it changes the text.
			behind := "x "
			if strings.HasPrefix(secret, "sub://") {
				behind = " "
			}
			filled := strings.ReplaceAll(doc, "SECRET", " "+secret+behind)
			out, err := r.Answer(context.Background(), "iid", nil, []byte(filled))
			if err != nil {
				continue
			}
			if !json.Valid(out) {
				t.Fatalf("%q is no JSON", out)
			}
			for _, left := range []string{token, linkCode, "happ://crypt", "aHR0cHM6Ly9zdWIu"} {
				if strings.Contains(string(out), left) {
					t.Fatalf("%q is left of %q: %q", left, filled, out)
				}
			}
		}
	})
}
