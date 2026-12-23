package holder

import (
	"encoding/json"
	"strings"
	"testing"
)

var testField = mikanField{Account: "acc_A", Interaction: "itx_1"}

const written = `"mikan":{"account":"acc_A","interaction":"itx_1"}}`

// A field mikan that came goes, however it is written, and the rest stays as it was.
func TestWithMikan(t *testing.T) {
	for in, want := range map[string]string{
		`{}`: `{` + written,
		`{"update_id": 12345678901234567890, "a":{"mikan":1}}`: `{"update_id": 12345678901234567890,"a":{"mikan":1},` + written,
		`{"mikan":{"account":"acc_B"},"a":1,"mikan":2}`:        `{"a":1,` + written,
		`{ "Mikan" : 1 , "m\u0069\u212aan":2, "a" : [1, 2] }`:  `{"a" : [1, 2],` + written,
	} {
		got, err := withMikan([]byte(in), testField)
		if err != nil || string(got) != want {
			t.Errorf("%s: %s, %v; want %s", in, got, err, want)
		}
	}
	if _, err := withMikan([]byte(`[1]`), testField); err == nil {
		t.Error("an array is taken")
	}
}

func FuzzWithMikan(f *testing.F) {
	f.Add(`{"update_id":1,"mikan":{"account":"acc_B"},"message":{"text":"a\ud83d"}}`)
	f.Add(`{"MIKAN":1,"":{},"a":[{"mikan":2}]}`)
	f.Fuzz(func(t *testing.T, in string) {
		got, err := withMikan([]byte(in), testField)
		if err != nil {
			return
		}
		if !json.Valid(got) {
			if json.Valid([]byte(in)) {
				t.Fatalf("%q became %q", in, got)
			}
			return
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(got, &top); err != nil {
			t.Fatal(err)
		}
		for name, value := range top {
			if strings.EqualFold(name, fieldName) && (name != fieldName || string(value) != strings.TrimSuffix(strings.TrimPrefix(written, `"mikan":`), "}")) {
				t.Fatalf("%q has %q: %s", in, name, value)
			}
		}
	})
}
