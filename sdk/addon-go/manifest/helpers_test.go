package manifest

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

func number(n int) json.Number { return json.Number(strconv.Itoa(n)) }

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
