//go:build goexperiment.jsonv2

package addontrust

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"testing"
)

// streamedKind checks its value the json/v2 way, in a method encoding/json calls when it runs
// on json/v2.
type streamedKind string

func (k *streamedKind) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	if tok.String() != "container" && tok.String() != "external" {
		return errors.New("unknown runtime type")
	}
	*k = streamedKind(tok.String())
	return nil
}

func TestDecodeStrictRefusesAJSONv2Method(t *testing.T) {
	var v struct{ Type streamedKind }
	if err := json.Unmarshal([]byte(`{"Type":"evil"}`), &v); err == nil {
		t.Fatal("encoding/json does not call UnmarshalJSONFrom: the case proves nothing")
	}
	for _, doc := range []string{`{"Type":"container"}`, `{}`} {
		err := DecodeStrict([]byte(doc), 100, &v)
		var de *DecodeError
		if err == nil || errors.As(err, &de) {
			t.Errorf("%s: %v, want an error that is no *DecodeError", doc, err)
		}
	}
}
