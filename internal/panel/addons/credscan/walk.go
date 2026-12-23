package credscan

import (
	"bytes"
	"encoding"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// maxPath bounds the path of a finding: the keys in it are the value's own and may be long.
const maxPath = 256

// walk goes over a value depth first, the keys of an object in their order, and stops at the
// first string check finds a credential in, or at a limit.
type walk struct {
	check func(r *reading) []hit // what a reading of a string holds, in the order to report it
	nodes int
	path  []step // built as the walk goes and written out only for a finding
}

// step is one step of a path: the index of an array's item when it is not negative, a key of an
// object otherwise.
type step struct {
	key   string
	index int
}

// value is one more node of the value.
func (w *walk) value(v any) *Finding {
	if w.nodes++; w.nodes > MaxNodes {
		return w.found(KindTooLarge)
	}
	return w.decoded(v)
}

// decoded walks v by its type: a value that writes its own JSON as that JSON, one of another Go
// type by its kind (goValue).
func (w *walk) decoded(v any) *Finding {
	switch t := v.(type) {
	case nil, bool, float64:
		return nil
	case string:
		return w.text(t)
	case json.Number:
		return w.text(t.String())
	case []byte:
		return w.text(string(t))
	case json.RawMessage:
		return w.raw(t)
	case map[string]any:
		return w.object(t)
	case []any:
		return w.array(t)
	case json.Marshaler, encoding.TextMarshaler:
		return w.marshalled(v)
	}
	return w.goValue(reflect.ValueOf(v))
}

// marshalled walks a value that writes its own JSON as that JSON: it is what an addon gets.
func (w *walk) marshalled(v any) *Finding {
	raw, err := json.Marshal(v)
	if err != nil {
		// A value with no JSON form cannot be read whole: it is refused as one past a limit.
		return w.found(KindTooLarge)
	}
	return w.raw(raw)
}

// raw walks JSON text, numbers kept as they are written; what is not one JSON value is scanned
// as text, so that nothing after a first value passes unread.
func (w *walk) raw(b []byte) *Finding {
	if !json.Valid(b) {
		return w.text(string(b))
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		// Valid JSON decodes; were it not to, its text is still scanned whole.
		return w.text(string(b))
	}
	return w.decoded(v)
}

// object walks the keys and values of m in the keys' order. A key is checked where its object
// is, so that a key that is a credential is not written into the path.
func (w *walk) object(m map[string]any) *Finding {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if f := w.text(k); f != nil {
			return f
		}
		if f := w.under(step{key: pathKey(k), index: -1}, m[k]); f != nil {
			return f
		}
	}
	return nil
}

// pathKey is a key as a path writes it. A key longer than maxBlob may hold a blob that was not
// taken apart into words and compared with the panel's secrets: "…" stands for it.
func pathKey(k string) string {
	if len(k) > maxBlob {
		return "…"
	}
	return k
}

func (w *walk) array(a []any) *Finding {
	for i, v := range a {
		if f := w.under(step{index: i}, v); f != nil {
			return f
		}
	}
	return nil
}

// under walks v one step further down the path.
func (w *walk) under(s step, v any) *Finding {
	w.path = append(w.path, s)
	f := w.value(v)
	w.path = w.path[:len(w.path)-1]
	return f
}

// text checks one string of the value in each way to read it.
func (w *walk) text(str string) *Finding {
	if len(str) > MaxString {
		return w.found(KindTooLarge)
	}
	if kind := w.kindIn(str); kind != "" {
		return w.found(kind)
	}
	return nil
}

// kindIn is what check finds first in the readings of str and, when str is a text of JSON, in
// those of each string of it. JSON in a string of JSON is at least twice as long as what it
// says in the end: the strings within strings are few.
func (w *walk) kindIn(str string) Kind {
	asJSON := isJSON(str)
	for r := range readings(str, asJSON) {
		if hits := w.check(r); len(hits) > 0 {
			return hits[0].kind
		}
	}
	if !asJSON {
		return ""
	}
	for t := range tokens(str) {
		if t.number || t.to-t.from < shortest {
			continue // a number says what it is, and was read above
		}
		if kind := w.kindIn(whatSays(str[t.from:t.to]).text); kind != "" {
			return kind
		}
	}
	return ""
}

func (w *walk) found(kind Kind) *Finding {
	return &Finding{Kind: kind, Path: pathOf(w.path)}
}

// pathOf writes a path as request locations are, cut short past maxPath on a character's
// boundary.
func pathOf(steps []step) string {
	var b strings.Builder
	for _, s := range steps {
		if b.Len() > maxPath {
			break
		}
		switch {
		case s.index >= 0:
			b.WriteString("[" + strconv.Itoa(s.index) + "]")
		case b.Len() > 0:
			b.WriteString("." + s.key)
		default:
			b.WriteString(s.key)
		}
	}
	if b.Len() <= maxPath {
		return b.String()
	}
	return strings.ToValidUTF8(b.String()[:maxPath], "") + "…"
}
