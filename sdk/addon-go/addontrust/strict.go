package addontrust

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

// byteOrderMark is UTF-8's: a signed document does not start with it.
var byteOrderMark = []byte{0xef, 0xbb, 0xbf}

// DecodeError is a document DecodeStrict refused.
type DecodeError struct {
	// Pointer is the JSON pointer (RFC 6901) of the value or member at fault, such as
	// /permissions/2/limits; empty for a fault of the document as a whole.
	Pointer string
	// Reason is the rule the document broke.
	Reason string
}

// Error quotes the pointer: its keys come from the document and may hold line breaks or
// bidi controls, which must not reach a log as they are.
func (e *DecodeError) Error() string {
	if e.Pointer == "" {
		return "addontrust: " + e.Reason
	}
	return "addontrust: at " + strconv.Quote(e.Pointer) + ": " + e.Reason
}

// DecodeStrict reads b, a document of at most limit bytes, into v, a non-nil pointer, by the
// rules every signed document of trust v3 is read by (§2.3, trust.yaml strict_json): Go,
// Rust and TypeScript must not read one set of bytes two ways, or the admin would approve one
// manifest and the host run another. It refuses
//   - a document over limit bytes, invalid UTF-8 and a byte-order mark;
//   - anything but one JSON value (RFC 8259) with JSON's whitespace around it, nesting deeper
//     than 64 and a lone surrogate in an escape;
//   - a key twice in an object, also in another case of the ASCII letters A-Z;
//   - in a struct, a key that matches no field's JSON name byte for byte, unknown fields
//     included: there is no case folding as encoding/json does it;
//   - an object without a field its struct tags strict:"required", as soon as the object ends:
//     a list of a million empty objects costs no more memory than its first;
//   - for an integer, a fraction, an exponent, -0 and a value its type cannot hold;
//   - null where Go has no nil: only pointers and interfaces take it.
//
// The whole document passes the first three rules before any field is read, so a document
// that breaks them is refused before an unknown field is looked at, in the order a manifest
// is checked in (§3.4, §14.2).
//
// v takes bool, strings, integers, floats, pointers, slices but []byte, maps with string
// keys, structs by their exported fields and json tags (embedded fields and the ,string
// option are not supported), empty interfaces, json.RawMessage, which gets the value's bytes
// as they are, and json.Number, which gets a number's text as it is and no string. An empty
// interface gets map[string]any, []any, string, json.Number, bool or nil. A float gets the
// value nearest to the number, however long its digits and its exponent are. A type with an
// UnmarshalJSON, UnmarshalText or UnmarshalJSONFrom of its own, as time.Time and netip.Addr
// have, is not supported: DecodeStrict calls none of them, so a check written there would be
// skipped, and calling one would let a type loosen the rules.
//
// v's type is checked before the document is read: a v DecodeStrict cannot fill gives an
// error that is no *DecodeError on the first call, whatever the document holds, as the fault
// is the caller's. A refused document gives a *DecodeError. v changes only when the whole
// document is read: it gets a fresh value, not a merge with what it held.
func DecodeStrict(b []byte, limit int, v any) error {
	target := reflect.ValueOf(v)
	if target.Kind() != reflect.Pointer || target.IsNil() {
		return errors.New("addontrust: DecodeStrict needs a non-nil pointer")
	}
	if limit <= 0 {
		return errors.New("addontrust: DecodeStrict needs a limit above zero")
	}
	plan := planFor(target.Elem().Type())
	if plan.err != nil {
		return plan.err
	}
	if err := checkDocument(b, limit); err != nil {
		return err
	}
	out := reflect.New(target.Elem().Type())
	d := decoder{scanner: scanner{data: b}, structs: plan.structs}
	d.skipSpace()
	if err := d.value(out.Elem()); err != nil {
		return err
	}
	target.Elem().Set(out.Elem())
	return nil
}

// checkDocument refuses what is not strict JSON, whatever it is decoded into.
func checkDocument(b []byte, limit int) error {
	switch {
	case len(b) > limit:
		return &DecodeError{Reason: fmt.Sprintf("the document is %d bytes, over its limit of %d", len(b), limit)}
	case bytes.HasPrefix(b, byteOrderMark):
		return &DecodeError{Reason: "the document starts with a byte-order mark"}
	case !utf8.Valid(b):
		return &DecodeError{Reason: "the document is not valid UTF-8"}
	}
	s := scanner{data: b}
	s.skipSpace()
	if s.atEnd() {
		return &DecodeError{Reason: "the document has no JSON value"}
	}
	if err := s.checkValue(); err != nil {
		return err
	}
	s.skipSpace()
	if !s.atEnd() {
		return &DecodeError{Reason: "text after the JSON value"}
	}
	return nil
}

// checkValue reads one value by the syntax rules.
func (s *scanner) checkValue() error {
	var err error
	switch c := s.peek(); {
	case c == '{':
		err = s.checkObject()
	case c == '[':
		err = s.array(func(int) error { return s.checkValue() })
	case c == '"':
		_, err = s.str()
	case c == '-' || isDigit(c):
		_, err = s.number()
	default:
		_, err = s.literal()
	}
	return err
}

// checkObject reads an object and refuses a key it already has, also in another case.
// Folding only A-Z keeps the rule one that every language reads alike, and Go's
// encoding/json, which folds more, never reads these documents: DecodeStrict matches field
// names byte for byte.
func (s *scanner) checkObject() error {
	var keys map[string]string // made for the first key: a list of empty objects costs none
	return s.object(func(key string) error {
		folded := foldASCII(key)
		if prev, seen := keys[folded]; seen {
			if prev == key {
				return s.fail("the key is repeated")
			}
			return s.fail(fmt.Sprintf("the key repeats %q in another case", prev))
		}
		if keys == nil {
			keys = map[string]string{}
		}
		keys[folded] = key
		return s.checkValue()
	})
}

// foldASCII turns the ASCII capitals of s into small letters and leaves the rest; a key
// without capitals, the usual one, comes back as it is, with nothing allocated.
func foldASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}
