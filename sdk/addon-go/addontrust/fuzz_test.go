package addontrust

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"
)

// FuzzDecodeStrict holds DecodeStrict to three things on any bytes: it does not panic, what
// it takes is JSON to encoding/json too, and both read it to the same value. A document that
// passes has no repeated key, no case twin and no lone surrogate, the places where readers
// part ways, so a difference here is a bug of DecodeStrict.
func FuzzDecodeStrict(f *testing.F) {
	for _, c := range readStrictVectors(f).Cases {
		if c.Doc != nil {
			f.Add([]byte(*c.Doc))
		}
	}
	f.Add([]byte(`{"manifest": 3, "ref": "acme/hello", "permissions": [{"scope": "users:read", "limits": {"x": 1}}]}`))
	f.Fuzz(func(t *testing.T, doc []byte) {
		var sample strictSample
		_ = DecodeStrict(doc, 1<<20, &sample)
		var got any
		if err := DecodeStrict(doc, 1<<20, &got); err != nil {
			return
		}
		dec := json.NewDecoder(bytes.NewReader(doc))
		dec.UseNumber()
		var want any
		if err := dec.Decode(&want); err != nil || dec.More() {
			t.Fatalf("DecodeStrict took %q, encoding/json refuses it (%v)", doc, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: DecodeStrict read %#v, encoding/json %#v", doc, got, want)
		}
	})
}
