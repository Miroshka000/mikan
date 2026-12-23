package settings

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/layer"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The types of a field in the manifest.
const (
	typeInteger = "integer"
	typeNumber  = "number"
	typeString  = "string"
	typeBoolean = "boolean"
	typeArray   = "array"
)

// exactMax is the largest whole number a float64 holds with all those below it.
const exactMax = 1 << 53

// Values are the settings in force: what the admin saved last. A getter gives the zero value for a
// field without one. It panics on a name the manifest's form does not have, or has with another
// type: a misspelled name must not read as an empty field.
type Values struct {
	form *manifest.Settings
	now  func() *layer.SavedSettings
}

// New is the values of form; the SDK makes those an addon uses.
func New(form *manifest.Settings, now func() *layer.SavedSettings) Values {
	return Values{form: form, now: now}
}

// Has tells whether the admin gave the field a value.
func (v Values) Has(name string) bool { return v.value(name) != nil }

// Int is a field of the type integer, an id with x-mikan-ref among them.
func (v Values) Int(name string) int64 {
	var n json.Number
	if raw := v.value(name, typeInteger); raw == nil || json.Unmarshal(raw, &n) != nil {
		return 0
	}
	if i, err := n.Int64(); err == nil {
		return i
	}
	// 7.0 and 1e3 are whole numbers too.
	if f, err := n.Float64(); err == nil && f == math.Trunc(f) && math.Abs(f) <= exactMax {
		return int64(f)
	}
	return 0
}

// Float is a field of the type number or integer.
func (v Values) Float(name string) float64 { return get[float64](v, name, typeNumber, typeInteger) }

// Bool is a field of the type boolean.
func (v Values) Bool(name string) bool { return get[bool](v, name, typeBoolean) }

// String is a field of the type string, or one of an enum of strings.
func (v Values) String(name string) string { return get[string](v, name, typeString) }

// Strings is a field that is a list of strings.
func (v Values) Strings(name string) []string { return get[[]string](v, name, typeArray) }

// Decode reads all the values into out, a pointer to a struct with the fields' names in its tags
// json. A field without a value leaves out as it was, so defaults may be set before.
func (v Values) Decode(out any) error {
	values := map[string]json.RawMessage{}
	if saved := v.saved(); saved != nil && saved.Values != nil {
		values = saved.Values
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// SecretSet tells whether the admin has entered a secret of the manifest.
func (v Values) SecretSet(name string) bool {
	saved := v.saved()
	return saved != nil && saved.Secrets[name].Set
}

func (v Values) saved() *layer.SavedSettings {
	if v.now == nil {
		return nil
	}
	return v.now()
}

// value is the field as the panel gives it, nil without one. types are those the caller reads; an
// enum has none in the manifest and is read by any of them.
func (v Values) value(name string, types ...string) json.RawMessage {
	var field *manifest.Field
	if v.form != nil {
		field = v.form.Properties[name]
	}
	if field == nil {
		panic(fmt.Sprintf("the settings of the manifest have no field %q", name))
	}
	if len(types) > 0 && field.Type != "" && !slices.Contains(types, field.Type) {
		panic(fmt.Sprintf("the field %q of the settings is of type %s, not %s", name, field.Type, types[0]))
	}
	if saved := v.saved(); saved != nil {
		return saved.Values[name]
	}
	return nil
}

// get is a field as a T, zero when its value is none.
func get[T any](v Values, name string, types ...string) T {
	var out, none T
	if raw := v.value(name, types...); raw == nil || json.Unmarshal(raw, &out) != nil {
		return none
	}
	return out
}
