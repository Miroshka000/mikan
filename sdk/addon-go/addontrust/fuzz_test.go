package addontrust

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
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
		want, err := referenceRead(doc)
		if err != nil {
			t.Fatalf("DecodeStrict took %q, encoding/json refuses it (%v)", doc, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: DecodeStrict read %#v, encoding/json %#v", doc, got, want)
		}
	})
}

// referenceRead is encoding/json's reading of doc as one JSON value, numbers kept as their
// text, with nothing after it but JSON's whitespace. Decoder.More would not do for the end:
// it is false before a ] or a }, as it speaks of the array or object around a value.
func referenceRead(doc []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if rest := doc[dec.InputOffset():]; len(bytes.TrimLeft(rest, " \t\r\n")) != 0 {
		return nil, fmt.Errorf("text after the value: %q", rest)
	}
	return v, nil
}

// The oracle of the fuzz test refuses any text after the value, a closing bracket too.
func TestReferenceReadRefusesTextAfterTheValue(t *testing.T) {
	for _, doc := range []string{`{}]`, `{} ]`, `1}`, `[]]`, `{} {}`, `{}x`} {
		if v, err := referenceRead([]byte(doc)); err == nil {
			t.Errorf("%q: read as %#v, want an error", doc, v)
		}
	}
	v, err := referenceRead([]byte(" {\"a\":1.0} \t\r\n"))
	if want := map[string]any{"a": json.Number("1.0")}; err != nil || !reflect.DeepEqual(v, want) {
		t.Errorf("%#v (%v), want %#v", v, err, want)
	}
}

// The host reads the same documents in Rust and has only the vectors to run: what the fuzz test
// found is a case of strict-json.json too.
func TestFuzzFindingsAreVectors(t *testing.T) {
	files, err := filepath.Glob("testdata/fuzz/FuzzDecodeStrict/*")
	if err != nil {
		t.Fatal(err)
	}
	cases := readStrictVectors(t).Cases
	for _, file := range files {
		doc := readFinding(t, file)
		if !slices.ContainsFunc(cases, func(c strictCase) bool { return bytes.Equal(c.bytes(t), doc) }) {
			t.Errorf("%s: strict-json.json has no case with %q", file, doc)
		}
	}
}

// readFinding is the input go test -fuzz wrote to file: a line with its version, then the one
// argument as Go writes it, []byte("...").
func readFinding(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	_, arg, _ := strings.Cut(string(raw), "\n")
	arg = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(arg), "[]byte("), ")")
	doc, err := strconv.Unquote(arg)
	if err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return []byte(doc)
}
