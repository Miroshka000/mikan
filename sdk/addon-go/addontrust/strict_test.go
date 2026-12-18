package addontrust

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// manifestLimit is the largest manifest (trust.yaml documents.manifest.max_bytes).
const manifestLimit = 65536

// padded is a manifest-like document of exactly n bytes.
func padded(t *testing.T, n int) []byte {
	t.Helper()
	head := `{"manifest": 3, "ref": "acme/hello", "description": {"en": "`
	tail := `"}}`
	if n < len(head)+len(tail) {
		t.Fatalf("no document of %d bytes", n)
	}
	return []byte(head + strings.Repeat("a", n-len(head)-len(tail)) + tail)
}

func TestDecodeStrictSizeLimit(t *testing.T) {
	var v any
	if err := DecodeStrict(padded(t, manifestLimit), manifestLimit, &v); err != nil {
		t.Errorf("a document of exactly the limit: %v", err)
	}
	err := DecodeStrict(padded(t, manifestLimit+1), manifestLimit, &v)
	var de *DecodeError
	if !errors.As(err, &de) || de.Pointer != "" {
		t.Errorf("65537 bytes under a limit of 65536: %v, want a refusal of the document", err)
	}
}

func TestDecodeStrictNeedsAPointerAndALimit(t *testing.T) {
	var v any
	var nilMap *map[string]any
	for name, call := range map[string]func() error{
		"nil":             func() error { return DecodeStrict([]byte(`{}`), 10, nil) },
		"not a pointer":   func() error { return DecodeStrict([]byte(`{}`), 10, v) },
		"a nil pointer":   func() error { return DecodeStrict([]byte(`{}`), 10, nilMap) },
		"a limit of zero": func() error { return DecodeStrict([]byte(`{}`), 0, &v) },
		"a negative one":  func() error { return DecodeStrict([]byte(`{}`), -1, &v) },
	} {
		err := call()
		var de *DecodeError
		if err == nil || errors.As(err, &de) {
			t.Errorf("%s: %v, want an error of the call, not of the document", name, err)
		}
	}
}

// v gets a value only from a whole document, and then a fresh one.
func TestDecodeStrictReplacesTheTargetOnlyOnSuccess(t *testing.T) {
	note := "kept"
	v := strictSample{Ref: "before", Note: &note, Tags: []string{"x"}}
	if err := DecodeStrict([]byte(`{"ref":"after","format":1.5}`), 100, &v); err == nil {
		t.Fatal("format 1.5: no error")
	}
	if v.Ref != "before" || v.Note != &note || len(v.Tags) != 1 {
		t.Errorf("a refused document changed the target: %+v", v)
	}
	if err := DecodeStrict([]byte(`{"ref":"after"}`), 100, &v); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v, strictSample{Ref: "after"}) {
		t.Errorf("%+v, want only ref: the fields the document leaves out are zero", v)
	}
}

// A manifest is checked in steps (§3.4): the syntax of the whole document, then its version,
// then the rest. json.RawMessage holds a part's bytes for the next step, read by the same rules.
func TestDecodeStrictInSteps(t *testing.T) {
	doc := []byte(`{"manifest": 3, "engines": {"addon-api": ">=3.0 <4"}, "contributes": {"bot" : {"x": 1.0}}}`)
	var head map[string]json.RawMessage
	if err := DecodeStrict(doc, manifestLimit, &head); err != nil {
		t.Fatal(err)
	}
	var version int
	if err := DecodeStrict(head["manifest"], manifestLimit, &version); err != nil || version != 3 {
		t.Errorf("manifest: %d (%v)", version, err)
	}
	if got := string(head["contributes"]); got != `{"bot" : {"x": 1.0}}` {
		t.Errorf("contributes: %s, want the bytes as they are", got)
	}
	repeated := []byte(`{"manifest": 3, "contributes": {"bot": {"x": 1, "x": 2}}}`)
	if err := DecodeStrict(repeated, manifestLimit, &head); err == nil {
		t.Error("a repeated key under a raw part: no error")
	}
}

func TestDecodeStrictAnyValue(t *testing.T) {
	var v any
	if err := DecodeStrict([]byte(`{"a":[1.0,"s",true,null,{}],"b":-0}`), 100, &v); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": []any{json.Number("1.0"), "s", true, nil, map[string]any{}}, "b": json.Number("-0")}
	if !reflect.DeepEqual(v, want) {
		t.Errorf("%#v, want %#v", v, want)
	}
}

type (
	tagged struct {
		Name    string `json:"name,omitempty"`
		Skipped string `json:"-"`
		Plain   string
		hidden  string //nolint:unused // proves an unexported field takes no part
	}
	label    string
	labels   map[label]label
	small    struct{ N int8 }
	tiny     struct{ N uint8 }
	narrow   struct{ F float32 }
	nested   struct{ P **strictInner }
	embedded struct{ strictInner }
	asString struct {
		N int `json:"n,string"`
	}
	withChan  struct{ C chan int }
	withBytes struct{ B []byte }
	intKeys   struct{ M map[int]string }
	withIface struct{ E error }
	withArray struct{ A [2]int }
)

// sameName is a struct with two fields of one JSON name, made at run time: go vet refuses to
// let one be written down.
func sameName() any {
	return reflect.New(reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeFor[string](), Tag: `json:"x"`},
		{Name: "B", Type: reflect.TypeFor[string](), Tag: `json:"x"`},
	})).Interface()
}

func TestDecodeStrictGoTypes(t *testing.T) {
	cases := []struct {
		doc  string
		into any
		want any
	}{
		{`{"name":"n","Plain":"p"}`, &tagged{}, &tagged{Name: "n", Plain: "p"}},
		{`{"a":"b"}`, &labels{}, &labels{"a": "b"}},
		{`{"N":-128}`, &small{}, &small{N: -128}},
		{`{"N":255}`, &tiny{}, &tiny{N: 255}},
		{`{"F":3.25e38}`, &narrow{}, &narrow{F: 3.25e38}},
		{`{"P":{"id":7}}`, &nested{}, func() any { p := &strictInner{ID: 7}; return &nested{P: &p} }()},
		{`{"P":null}`, &nested{}, &nested{}},
	}
	for _, c := range cases {
		if err := DecodeStrict([]byte(c.doc), 100, c.into); err != nil {
			t.Errorf("%s into %T: %v", c.doc, c.into, err)
			continue
		}
		if !reflect.DeepEqual(c.into, c.want) {
			t.Errorf("%s into %T: %+v, want %+v", c.doc, c.into, reflect.ValueOf(c.into).Elem(), reflect.ValueOf(c.want).Elem())
		}
	}
}

// What a type cannot hold, or a field DecodeStrict does not read, is refused at its pointer.
func TestDecodeStrictRefusesAtTheField(t *testing.T) {
	cases := []struct {
		doc     string
		into    any
		pointer string
	}{
		{`{"N":128}`, &small{}, "/N"},
		{`{"N":-1}`, &tiny{}, "/N"},
		{`{"F":3.5e39}`, &narrow{}, "/F"},
		{`{"-":"x"}`, &tagged{}, "/-"},
		{`{"Skipped":"x"}`, &tagged{}, "/Skipped"},
		{`{"plain":"x"}`, &tagged{}, "/plain"},
		{`{"hidden":"x"}`, &tagged{}, "/hidden"},
	}
	for _, c := range cases {
		err := DecodeStrict([]byte(c.doc), 100, c.into)
		var de *DecodeError
		if !errors.As(err, &de) || de.Pointer != c.pointer {
			t.Errorf("%s into %T: %v, want a refusal at %q", c.doc, c.into, err, c.pointer)
		}
	}
}

// A Go type DecodeStrict cannot fill is the caller's fault: no *DecodeError, which a panel
// would answer as a bad document.
func TestDecodeStrictUnsupportedTypes(t *testing.T) {
	for _, c := range []struct {
		doc  string
		into any
	}{
		{`{"id":1}`, &embedded{}},
		{`{"n":"1"}`, &asString{}},
		{`{"C":1}`, &withChan{}},
		{`{"B":[1]}`, &withBytes{}},
		{`{"B":"AQ=="}`, &withBytes{}},
		{`{"M":{"1":"a"}}`, &intKeys{}},
		{`{"E":"x"}`, &withIface{}},
		{`{"E":null}`, &withIface{}},
		{`{"A":[1,2]}`, &withArray{}},
		{`{"x":"a"}`, sameName()},
	} {
		err := DecodeStrict([]byte(c.doc), 100, c.into)
		var de *DecodeError
		if err == nil || errors.As(err, &de) {
			t.Errorf("%s into %T: %v, want an error that is no *DecodeError", c.doc, c.into, err)
		}
	}
}

// Keys come from the document: Error quotes them, so a line break cannot forge a log line.
func TestDecodeErrorQuotesThePointer(t *testing.T) {
	var v strictSample
	err := DecodeStrict([]byte(`{"a\nlevel=ERROR \u202e":1}`), 100, &v)
	var de *DecodeError
	if !errors.As(err, &de) || de.Pointer != "/a\nlevel=ERROR \u202e" {
		t.Fatalf("%v, want an unknown field", err)
	}
	if msg := err.Error(); strings.ContainsAny(msg, "\n\u202e") {
		t.Errorf("%q carries the key's controls as they are", msg)
	}
}

// The table of a struct's fields is shared by every decoding at once.
func TestDecodeStrictConcurrently(t *testing.T) {
	doc := []byte(`{"format":3,"ref":"acme/hello","inner":{"id":1,"name":"n"},"tags":["a"]}`)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			var v strictSample
			if err := DecodeStrict(doc, 1000, &v); err != nil || v.Inner.ID != 1 {
				t.Errorf("%+v (%v)", v, err)
			}
		})
	}
	wg.Wait()
}
