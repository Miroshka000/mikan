package addontrust

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// strictVectorsFile and sigVectorsFile are run by the host's tests too (step 6 of §19): both
// sides read the same bytes the same way.
const (
	strictVectorsFile = "../../../testdata/addons-v3/strict-json.json"
	sigVectorsFile    = "../../../testdata/addons-v3/signatures.json"
)

// strictSample is the target "sample" of strict-json.json.
type strictSample struct {
	Format int64             `json:"format"`
	Seq    uint64            `json:"seq"`
	Ref    string            `json:"ref"`
	OK     bool              `json:"ok"`
	CPUs   float64           `json:"cpus"`
	Note   *string           `json:"note"`
	Tags   []string          `json:"tags"`
	Names  map[string]string `json:"names"`
	Inner  strictInner       `json:"inner"`
	Extra  any               `json:"extra"`
}

type strictInner struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// strictVectors is strict-json.json.
type strictVectors struct {
	Targets struct {
		Sample map[string]string `json:"sample"`
	} `json:"targets"`
	Cases []strictCase `json:"cases"`
}

type strictCase struct {
	Name    string        `json:"name"`
	Target  string        `json:"target"`
	Max     int           `json:"max"`
	Doc     *string       `json:"doc"`
	DocHex  string        `json:"doc_hex"`
	Repeat  *strictRepeat `json:"repeat"`
	Error   bool          `json:"error"`
	Pointer *string       `json:"pointer"`
}

// strictRepeat stands for a document too long to show: the byte of doc at At is there Times
// times.
type strictRepeat struct {
	At    int `json:"at"`
	Times int `json:"times"`
}

// bytes is the document: doc as its text, or doc_hex for bytes no JSON string holds.
func (c strictCase) bytes(t testing.TB) []byte {
	t.Helper()
	if c.Doc != nil {
		doc := *c.Doc
		if r := c.Repeat; r != nil {
			doc = doc[:r.At] + strings.Repeat(doc[r.At:r.At+1], r.Times) + doc[r.At+1:]
		}
		return []byte(doc)
	}
	b, err := hex.DecodeString(c.DocHex)
	if err != nil {
		t.Fatalf("%s: doc_hex: %v", c.Name, err)
	}
	return b
}

func readStrictVectors(t testing.TB) strictVectors {
	t.Helper()
	raw, err := os.ReadFile(strictVectorsFile)
	if err != nil {
		t.Fatal(err)
	}
	var v strictVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) == 0 {
		t.Fatal("strict-json.json has no cases")
	}
	return v
}

// decodeTarget decodes doc into a fresh value of a target of strict-json.json.
func decodeTarget(t *testing.T, c strictCase, doc []byte) error {
	t.Helper()
	switch c.Target {
	case "any":
		var v any
		return DecodeStrict(doc, c.Max, &v)
	case "sample":
		var v strictSample
		return DecodeStrict(doc, c.Max, &v)
	}
	t.Fatalf("%s: unknown target %q", c.Name, c.Target)
	return nil
}

func TestStrictJSONVectors(t *testing.T) {
	for _, c := range readStrictVectors(t).Cases {
		err := decodeTarget(t, c, c.bytes(t))
		if c.Error != (err != nil) {
			t.Errorf("%s: error %v, want an error: %v", c.Name, err, c.Error)
			continue
		}
		if err == nil || c.Pointer == nil {
			continue
		}
		var de *DecodeError
		if !errors.As(err, &de) || de.Pointer != *c.Pointer {
			t.Errorf("%s: %v, want the pointer %q", c.Name, err, *c.Pointer)
		}
	}
}

// The target sample of the file and strictSample name the same fields: the host builds its
// own type from the file's description.
func TestStrictJSONSampleTarget(t *testing.T) {
	described := slices.Sorted(maps.Keys(readStrictVectors(t).Targets.Sample))
	described = slices.DeleteFunc(described, func(k string) bool { return strings.HasPrefix(k, "_") })
	var fields []string
	sample := reflect.TypeFor[strictSample]()
	for i := range sample.NumField() {
		fields = append(fields, sample.Field(i).Tag.Get("json"))
	}
	slices.Sort(fields)
	if !slices.Equal(described, fields) {
		t.Errorf("targets.sample describes %v, strictSample has %v", described, fields)
	}
}
