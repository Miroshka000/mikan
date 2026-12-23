package manifest

import (
	"cmp"
	"encoding/json"
	"iter"
	"maps"
	"slices"
)

// Settings is the form the admin fills in, a closed subset of JSON Schema (§3.3).
type Settings struct {
	Type       string            `json:"type"`
	Properties map[string]*Field `json:"properties"`
	Required   []string          `json:"required,omitempty"`
	// Raw is settings as the file has it, for the form: it shows the fields in the author's
	// order, which Properties does not keep. The texts in it are the author's as they are.
	Raw json.RawMessage `json:"-"`
}

// Field is a field of the form, a field of an object in it or the items of an array.
type Field struct {
	Type        string   `json:"type,omitempty"` // empty: one of Enum
	Enum        []any    `json:"enum,omitempty"` // strings and json.Number
	Title       Text     `json:"title,omitempty"`
	Description Text     `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	MinLength   *int64   `json:"minLength,omitempty"` // characters
	MaxLength   *int64   `json:"maxLength,omitempty"`
	MinItems    *int64   `json:"minItems,omitempty"`
	MaxItems    *int64   `json:"maxItems,omitempty"`
	Pattern     string   `json:"pattern,omitempty"` // RE2
	Format      string   `json:"format,omitempty"`
	Items       *Field   `json:"items,omitempty"`

	Properties map[string]*Field `json:"properties,omitempty"`
	Required   []string          `json:"required,omitempty"`

	// Ref says the value is the id of an object of the panel of this kind, such as tariff. On an
	// array it speaks of each item.
	Ref string `json:"x-mikan-ref,omitempty"`
	// Egress opens the host of the value, or of each item, to the addon on EgressPorts after
	// the admin's consent; Links lets the bot's messages link to it.
	Egress      bool  `json:"x-mikan-egress,omitempty"`
	EgressPorts []int `json:"x-mikan-egress-ports,omitempty"`
	Links       bool  `json:"x-mikan-links,omitempty"`
}

// The formats of a string Field.
const (
	FormatURL   = "url"
	FormatEmail = "email"
	FormatHost  = "host"
)

const pointerSettings = "/settings"

// All goes over every field of the form, those of objects and the items of arrays too, each
// with its JSON pointer in the manifest, in one order.
func (s *Settings) All() iter.Seq2[string, *Field] {
	return func(yield func(string, *Field) bool) {
		if s != nil {
			eachField(pointerSettings, s.Properties, yield)
		}
	}
}

// eachField yields the fields of the object at the pointer at, false once yield wants no more.
func eachField(at string, fields map[string]*Field, yield func(string, *Field) bool) bool {
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		for f, fieldAt := fields[name], join(at+"/properties", name); f != nil; f, fieldAt = f.Items, fieldAt+"/items" {
			if !yield(fieldAt, f) || !eachField(fieldAt, f.Properties, yield) {
				return false
			}
		}
	}
	return true
}

// ValidateSchema checks what the manifest's schema cannot say of a form:
//   - each pattern compiles as RE2, and all of them together stay within a budget, or a small
//     manifest could make the panel compile gigabytes;
//   - an array names its items, and the lower of two bounds is not above the upper;
//   - required names fields there are, and enum and default fit their field;
//   - x-mikan-egress and x-mikan-links stand only on a string of format url or host and on an
//     array of such strings;
//   - matching the defaults with the patterns stays within a budget too.
//
// The error is an *Error with a pointer into the manifest. Parse has checked the form of a
// manifest it gave.
func (s *Settings) ValidateSchema() error {
	if e := s.checkForm(); e != nil {
		return e
	}
	return nil
}

func (s *Settings) checkForm() *Error {
	if s == nil {
		return nil
	}
	if e := checkRequired(pointerSettings, s.Properties, s.Required); e != nil {
		return e
	}
	patterns := newPatternBudget()
	for at, f := range s.All() {
		if e := f.checkPattern(at, &patterns); e != nil {
			return e
		}
		if e := f.checkShape(at); e != nil {
			return e
		}
		if e := f.checkMarks(at); e != nil {
			return e
		}
	}
	// Only now: the default of an object is checked by the fields in it, which must have been
	// found sound and within the budget before.
	defaults := newFormCheck(defaultsMatchBudget)
	defaults.defaults = true
	for at, f := range s.All() {
		if e := f.checkValues(at, defaults); e != nil {
			return e
		}
	}
	return nil
}

func checkRequired(at string, fields map[string]*Field, required []string) *Error {
	for i, name := range required {
		if fields[name] == nil {
			return invalid(joinIndex(at+"/required", i), "there is no field "+name)
		}
	}
	return nil
}

// checkPattern wants the field's pattern to compile within what the form has left.
func (f *Field) checkPattern(at string, budget *patternBudget) *Error {
	if f.Pattern == "" {
		return nil
	}
	if _, err := budget.take(f.Pattern); err != nil {
		return invalid(at+"/pattern", err.Error())
	}
	return nil
}

func (f *Field) checkShape(at string) *Error {
	if f.Type == typeArray && f.Items == nil {
		return invalid(at+"/items", "an array names its items")
	}
	for _, b := range []struct {
		upper    string
		inverted bool
	}{
		{"maximum", inverted(f.Minimum, f.Maximum)},
		{"maxLength", inverted(f.MinLength, f.MaxLength)},
		{"maxItems", inverted(f.MinItems, f.MaxItems)},
	} {
		if b.inverted {
			return invalid(at+"/"+b.upper, "the upper bound is below the lower one")
		}
	}
	return checkRequired(at, f.Properties, f.Required)
}

func inverted[T cmp.Ordered](lower, upper *T) bool {
	return lower != nil && upper != nil && *lower > *upper
}

// checkMarks wants a host where the field says there is one.
func (f *Field) checkMarks(at string) *Error {
	if !f.Egress && !f.Links {
		return nil
	}
	of := f
	if f.Type == typeArray {
		of = f.Items
	}
	if of.Type == typeString && (of.Format == FormatURL || of.Format == FormatHost) {
		return nil
	}
	mark := "x-mikan-egress"
	if !f.Egress {
		mark = "x-mikan-links"
	}
	return invalid(join(at, mark), "only a string of format url or host, or an array of such strings, has a host to open")
}

// checkValues wants the values the manifest writes itself to be values of the field. defaults
// checks those of the whole form, so what bounds a form bounds them together.
func (f *Field) checkValues(at string, defaults *formCheck) *Error {
	for i, v := range f.Enum {
		if f.Type != "" && !fitsType(v, f.Type) {
			return invalid(joinIndex(at+"/enum", i), "the value is not of type "+f.Type)
		}
	}
	if f.Default == nil {
		return nil
	}
	defaults.value("", f, f.Default, marks{})
	if len(defaults.problems) > 0 {
		p := defaults.problems[0]
		if p.Code == ProblemTooMuch {
			return invalid(at+"/default", "the defaults of the form are too long for the patterns they are matched with")
		}
		return invalid(at+"/default"+p.Pointer, "the default does not fit the field: "+p.Code)
	}
	return nil
}
