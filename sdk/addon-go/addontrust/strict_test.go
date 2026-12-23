package addontrust

import (
	"encoding/json"
	"errors"
	"math"
	"net/netip"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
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
	label   string
	labels  map[label]label
	small   struct{ N int8 }
	tiny    struct{ N uint8 }
	narrow  struct{ F float32 }
	nested  struct{ P **strictInner }
	numbers struct {
		N json.Number  `json:"n"`
		P *json.Number `json:"p"`
	}
	linked struct {
		Name string  `json:"name"`
		Next *linked `json:"next"`
	}
	tree []tree

	demanding struct {
		ID   int         `json:"id" strict:"required"`
		Next *demanding  `json:"next" strict:"required"`
		List []demanding `json:"list"`
	}
	mistagged struct {
		N int `json:"n" strict:"requird"`
	}

	embedded struct{ strictInner }
	asString struct {
		N int `json:"n,string"`
	}
	withChan     struct{ C chan int }
	withBytes    struct{ B []byte }
	intKeys      struct{ M map[int]string }
	withIface    struct{ E error }
	withArray    struct{ A [2]int }
	withTime     struct{ Expires time.Time }
	withAddr     struct{ IP netip.Addr }
	withRuntime  struct{ Type runtimeKind }
	withHost     struct{ Host checkedHost }
	withHostKeys struct{ Hosts map[checkedHost]string }
	withTimes    struct{ At []*time.Time }
	selfPointer  *selfPointer
)

// runtimeKind and checkedHost check their values in methods of their own, which encoding/json
// calls and DecodeStrict would skip.
type (
	runtimeKind string
	checkedHost string
)

func (k *runtimeKind) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s != "container" && s != "external" {
		return errors.New("unknown runtime type")
	}
	*k = runtimeKind(s)
	return nil
}

func (h *checkedHost) UnmarshalText(b []byte) error {
	if strings.ContainsAny(string(b), "/@ ") {
		return errors.New("not a host name")
	}
	*h = checkedHost(b)
	return nil
}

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

// An object without a field its struct requires is refused at the object, as serde refuses it in
// the host. A null is a value: only a type without a nil refuses it.
func TestDecodeStrictWantsTheRequiredFields(t *testing.T) {
	for _, c := range []struct {
		doc     string
		pointer string
		missing string // "" for a document that is taken
	}{
		{`{"id":0,"list":[{"id":1,"next":null}],"next":null}`, "", ""},
		{`{"id":0,"next":{"next":null,"id":0}}`, "", ""},
		{`{}`, "", "id"},
		{`{"next":null,"list":[]}`, "", "id"},
		{`{"id":0}`, "", "next"},
		{`{"id":0,"next":{"id":1}}`, "/next", "next"},
		{`{"id":0,"next":null,"list":[{"id":1,"next":null},{},{}]}`, "/list/1", "id"},
	} {
		var v demanding
		err := DecodeStrict([]byte(c.doc), 100, &v)
		if c.missing == "" {
			if err != nil {
				t.Errorf("%s: %v", c.doc, err)
			}
			continue
		}
		var de *DecodeError
		if !errors.As(err, &de) || de.Pointer != c.pointer || de.Reason != "the field "+c.missing+" is required" {
			t.Errorf("%s: %v, want a refusal at %q for want of %s", c.doc, err, c.pointer, c.missing)
		}
	}
}

// A Go type DecodeStrict cannot fill is the caller's fault, found before the document is
// read: no *DecodeError, which a panel would answer as a bad document, and the same error
// whether the document holds the field, leaves it out or is broken. A type that decodes
// itself is one: its check would be skipped, or it would take what the rules refuse.
func TestDecodeStrictRefusesTheTypeWhateverTheDocument(t *testing.T) {
	for _, c := range []struct {
		into any
		doc  string // the field as encoding/json would take it
	}{
		{&embedded{}, `{"id":1}`},
		{&asString{}, `{"n":"1"}`},
		{&mistagged{}, `{"n":1}`},
		{&withChan{}, `{"C":1}`},
		{&withBytes{}, `{"B":"AQ=="}`},
		{&withBytes{}, `{"B":[1]}`},
		{&intKeys{}, `{"M":{"1":"a"}}`},
		{&withIface{}, `{"E":null}`},
		{&withArray{}, `{"A":[1,2]}`},
		{sameName(), `{"x":"a"}`},
		{&withTime{}, `{"Expires":"2027-01-10T00:00:00Z"}`},
		{&withAddr{}, `{"IP":"192.0.2.1"}`},
		{&withRuntime{}, `{"Type":"container"}`},
		{&withHost{}, `{"Host":"example.com"}`},
		{&withHostKeys{}, `{"Hosts":{"example.com":"x"}}`},
		{&withTimes{}, `{"At":[null]}`},
		{new(time.Time), `"2027-01-10T00:00:00Z"`},
		{new(selfPointer), `null`},
	} {
		for _, doc := range []string{c.doc, `{}`, `"x"`, `{"a":1,"a":2}`} {
			err := DecodeStrict([]byte(doc), 100, c.into)
			var de *DecodeError
			if err == nil || errors.As(err, &de) {
				t.Errorf("%s into %T: %v, want an error that is no *DecodeError", doc, c.into, err)
			}
		}
	}
}

// json.Number gets a number's text as it is, as an empty interface does, and no string:
// encoding/json would take "1" too, a second form of the same number.
func TestDecodeStrictNumber(t *testing.T) {
	var v numbers
	if err := DecodeStrict([]byte(`{"n":-0.50e+3,"p":123456789012345678901234567890}`), 100, &v); err != nil {
		t.Fatal(err)
	}
	if v.N != "-0.50e+3" || v.P == nil || *v.P != "123456789012345678901234567890" {
		t.Errorf("%+v, want the numbers' text as it is", v)
	}
	for _, doc := range []string{`{"n":"1"}`, `{"n":"NaN"}`, `{"n":null}`, `{"n":true}`, `{"p":"1"}`} {
		err := DecodeStrict([]byte(doc), 100, &v)
		var de *DecodeError
		if !errors.As(err, &de) || de.Pointer == "" {
			t.Errorf("%s: %v, want a refusal at the field", doc, err)
		}
	}
}

// A float is the nearest to the number, as the host reads it, whatever the length of its zeros
// and its exponent: strconv.ParseFloat keeps five digits of an exponent, so 9999 zeros after the
// point and an exponent of 100000 would make 1.
func TestDecodeStrictReadsTheNearestFloat(t *testing.T) {
	zeros := func(n int) string { return strings.Repeat("0", n) }
	for _, c := range []struct {
		text string
		want float64
	}{
		{"0.1", 0.1},
		{"-93.31137037688033", -93.31137037688033},
		{"123456789012345678901234567890", 123456789012345678901234567890},
		{"9007199254740993.00000000000000000001", 9007199254740994},
		{"2.5E+2", 250},
		{"1e-400", 0},
		{"-0", math.Copysign(0, -1)},
		{"-0.00e+7", math.Copysign(0, -1)},
		{"0e99999999999999999999", 0},
		{"1e-99999999999999999999", 0},
		{"0." + zeros(9999) + "1e10000", 1},
		{"0." + zeros(699999) + "1e700000", 1},
		{"-25" + zeros(100000) + "e-100002", -0.25},
		{"1" + zeros(10000) + "e-100000", 0},
	} {
		var v struct{ F float64 }
		if err := DecodeStrict([]byte(`{"F":`+c.text+`}`), 1<<20, &v); err != nil {
			t.Errorf("%.40s (%d characters): %v", c.text, len(c.text), err)
			continue
		}
		if math.Float64bits(v.F) != math.Float64bits(c.want) {
			t.Errorf("%.40s (%d characters): %v, want %v", c.text, len(c.text), v.F, c.want)
		}
	}
	for _, text := range []string{"-1e309", "1e99999999999999999999", "0." + zeros(9999) + "1e100000"} {
		var v struct{ F float64 }
		err := DecodeStrict([]byte(`{"F":`+text+`}`), 1<<20, &v)
		var de *DecodeError
		if !errors.As(err, &de) || de.Pointer != "/F" {
			t.Errorf("%.40s (%d characters): %v read as %v, want a number out of range", text, len(text), err, v.F)
		}
	}
}

// A type that holds itself is checked once and read as deep as the document goes.
func TestDecodeStrictRecursiveTypes(t *testing.T) {
	var list linked
	err := DecodeStrict([]byte(`{"name":"a","next":{"name":"b","next":null}}`), 100, &list)
	if err != nil || list.Next == nil || list.Next.Name != "b" || list.Next.Next != nil {
		t.Errorf("%+v (%v)", list, err)
	}
	var nodes tree
	if err := DecodeStrict([]byte(`[[],[[]]]`), 100, &nodes); err != nil || len(nodes) != 2 || len(nodes[1]) != 1 {
		t.Errorf("%v (%v)", nodes, err)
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
