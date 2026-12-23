package api

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/validation"
)

const (
	// bodyWeightMax is how much of a body huma may check: each value weighs one, and an object one
	// more for each field its schema requires. huma keeps a fault for every one of them, some 500
	// bytes each, before boundedDetails sees the first.
	bodyWeightMax = 50_000
	// bodyNameMax is the longest name of a field in a body, in bytes as they came: huma writes the
	// whole path, the name in it, into every fault inside the field.
	bodyNameMax = 256
	// bodyDepthMax is how deep JSON of an addon or its page may nest where the panel puts it inside
	// an answer of its own: encoding/json refuses 10000 levels of the two together.
	bodyDepthMax = 100
)

// bodyShapeFault is what in body would cost the panel far more to refuse than to read, nil when
// nothing does: an array or a map past its limit in schema, a name past bodyNameMax, more fields the
// schema does not know than a refusal names, a weight past bodyWeightMax. It goes over the bytes once and keeps none of them. What the schema leaves free
// (json.RawMessage) is passed over, as huma finds no fault inside it. A body that is no JSON is
// huma's to refuse.
func bodyShapeFault(schemas huma.Registry, schema *huma.Schema, body []byte) *huma.ErrorDetail {
	if !json.Valid(body) {
		return nil
	}
	w := bodyWalk{schemas: schemas, body: body}
	f := w.value(schema)
	if f == nil {
		return nil
	}
	return &huma.ErrorDetail{Location: "body" + f.at, Message: f.message}
}

// bodyWalk goes over a body that is valid JSON.
type bodyWalk struct {
	schemas huma.Registry
	body    []byte
	pos     int
	weight  int
}

// shapeFault is a fault and the path to it from the value it was found under.
type shapeFault struct{ at, message string }

func (f *shapeFault) under(at string) *shapeFault {
	if f != nil {
		f.at = at + f.at
	}
	return f
}

// value goes over the value at pos, which s is the schema of; nil: the schema does not know it, and
// what is in it is weighed all the same.
func (w *bodyWalk) value(s *huma.Schema) *shapeFault {
	for s != nil && s.Ref != "" {
		s = w.schemas.SchemaFromRef(s.Ref)
	}
	if f := w.weigh(1); f != nil {
		return f
	}
	switch c := w.next(); {
	case freeSchema(s):
		w.skip()
	case c == '{':
		return w.object(s)
	case c == '[':
		return w.array(s)
	default:
		w.skip()
	}
	return nil
}

func (w *bodyWalk) object(s *huma.Schema) *shapeFault {
	if s != nil {
		if f := w.weigh(len(s.Required)); f != nil {
			return f
		}
	}
	w.pos++ // {
	unknown := 0
	for n := 1; w.next() != '}'; n++ {
		if s != nil && s.MaxProperties != nil && n > *s.MaxProperties {
			return &shapeFault{message: fmt.Sprintf(validation.MsgExpectedMaxProperties, *s.MaxProperties)}
		}
		start := w.pos
		w.skip()
		quoted := w.body[start:w.pos]
		if len(quoted)-len(`""`) > bodyNameMax {
			return &shapeFault{message: "expected names of fields of no more than " + strconv.Itoa(bodyNameMax) + " bytes"}
		}
		name := fieldName(quoted)
		w.next()
		w.pos++ // :
		field := fieldSchema(s, name)
		if field == nil && s != nil && s.AdditionalProperties == false {
			if unknown++; unknown > refusalDetailsMax {
				return &shapeFault{message: "expected no more than " + strconv.Itoa(refusalDetailsMax) + " unknown fields"}
			}
		}
		if f := w.value(field); f != nil {
			return f.under("." + name)
		}
		if w.next() == ',' {
			w.pos++
		}
	}
	w.pos++
	return nil
}

func (w *bodyWalk) array(s *huma.Schema) *shapeFault {
	var items *huma.Schema
	if s != nil {
		items = s.Items
	}
	w.pos++ // [
	for i := 0; w.next() != ']'; i++ {
		if s != nil && s.MaxItems != nil && i >= *s.MaxItems {
			return &shapeFault{message: fmt.Sprintf(validation.MsgExpectedMaxItems, *s.MaxItems)}
		}
		if f := w.value(items); f != nil {
			return f.under("[" + strconv.Itoa(i) + "]")
		}
		if w.next() == ',' {
			w.pos++
		}
	}
	w.pos++
	return nil
}

func (w *bodyWalk) weigh(n int) *shapeFault {
	if w.weight += n; w.weight > bodyWeightMax {
		return &shapeFault{message: "expected a body of no more than " + strconv.Itoa(bodyWeightMax) + " values"}
	}
	return nil
}

// next is the byte at pos once the space before it is passed.
func (w *bodyWalk) next() byte {
	for w.body[w.pos] == ' ' || w.body[w.pos] == '\t' || w.body[w.pos] == '\n' || w.body[w.pos] == '\r' {
		w.pos++
	}
	return w.body[w.pos]
}

// skip passes over the value at pos whatever is in it.
func (w *bodyWalk) skip() {
	depth := 0
	for w.pos < len(w.body) {
		switch w.body[w.pos] {
		case '"':
			w.pos = stringEnd(w.body, w.pos)
		case '{', '[':
			depth++
			w.pos++
			continue
		case '}', ']':
			if depth == 0 { // the end of what a bare number is in
				return
			}
			depth--
			w.pos++
		case ',', ':', ' ', '\t', '\n', '\r':
			if depth == 0 { // the end of a bare number, true, false or null
				return
			}
			w.pos++
			continue
		default:
			w.pos++
			continue
		}
		if depth == 0 {
			return
		}
	}
}

// stringEnd is where the JSON string that begins at start is over.
func stringEnd(b []byte, start int) int {
	for i := start + 1; i < len(b); i++ {
		switch b[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(b)
}

// fieldName is a name as JSON spells it, quotes and all, unquoted.
func fieldName(quoted []byte) string {
	var name string
	if err := json.Unmarshal(quoted, &name); err != nil {
		return string(quoted)
	}
	return name
}

// fieldSchema is the schema huma checks the field by: a name counts in any case.
func fieldSchema(s *huma.Schema, name string) *huma.Schema {
	if s == nil {
		return nil
	}
	if field, ok := s.Properties[name]; ok {
		return field
	}
	for known, field := range s.Properties {
		if strings.EqualFold(known, name) {
			return field
		}
	}
	values, _ := s.AdditionalProperties.(*huma.Schema)
	return values
}

// freeSchema: s takes any value, so huma does not look inside one.
func freeSchema(s *huma.Schema) bool {
	return s != nil && s.Type == "" && s.Ref == "" && s.Not == nil && s.Const == nil &&
		len(s.OneOf)+len(s.AnyOf)+len(s.AllOf)+len(s.Enum) == 0
}

// nestedPast: the JSON b nests deeper than limit.
func nestedPast(b []byte, limit int) bool {
	depth := 0
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '"':
			i = stringEnd(b, i) - 1
		case '{', '[':
			if depth++; depth > limit {
				return true
			}
		case '}', ']':
			depth--
		}
	}
	return false
}
