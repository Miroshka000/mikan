package manifest

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

func number(n int) json.Number { return json.Number(strconv.Itoa(n)) }

// longZero is 1e-90000, which is 0 to a float64 and 1 to strconv.ParseFloat.
var longZero = json.Number("1" + strings.Repeat("0", 10000) + "e-100000")

// codeOf is the code of a refusal, "" for none.
func codeOf(e *Error) string {
	if e == nil {
		return ""
	}
	return e.Code
}

// decodeTree reads doc as Parse does before it checks it against the schema.
func decodeTree(t testing.TB, doc []byte) any {
	t.Helper()
	var tree any
	if err := addontrust.DecodeStrict(doc, 1<<20, &tree); err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return tree
}
