package addontrust

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// decoder fills a Go value from a document checkDocument has passed: its syntax is sound and
// planFor has passed the value's type, so what is left to refuse is a value the type does not
// take.
type decoder struct {
	scanner
	// structs are the plans of the struct types in the target, by type.
	structs map[reflect.Type]structPlan
}

// value reads the value at the scanner into v.
func (d *decoder) value(v reflect.Value) error {
	if v.Type() == rawMessageType {
		return d.raw(v)
	}
	if d.peek() == 'n' {
		return d.null(v)
	}
	if v.Type() == numberType {
		return d.numberValue(v)
	}
	switch v.Kind() {
	case reflect.Pointer:
		return d.pointerValue(v)
	case reflect.Interface:
		return d.anyValue(v)
	case reflect.Struct:
		return d.structValue(v)
	case reflect.Map:
		return d.mapValue(v)
	case reflect.Slice:
		return d.sliceValue(v)
	case reflect.String:
		return d.stringValue(v)
	case reflect.Bool:
		return d.boolValue(v)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return d.intValue(v)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return d.uintValue(v)
	case reflect.Float32, reflect.Float64:
		return d.floatValue(v)
	}
	// planFor refuses every other kind before a document is read.
	return fmt.Errorf("addontrust: DecodeStrict cannot fill %s", v.Type())
}

// raw keeps the value's bytes: a later DecodeStrict of them reads them by the same rules.
func (d *decoder) raw(v reflect.Value) error {
	start := d.pos
	if err := d.checkValue(); err != nil {
		return err
	}
	v.SetBytes(bytes.Clone(d.data[start:d.pos]))
	return nil
}

// null takes null where Go has a nil for it, as serde's Option does in the host.
func (d *decoder) null(v reflect.Value) error {
	if k := v.Kind(); k != reflect.Pointer && k != reflect.Interface {
		return d.fail("null where a value is required")
	}
	d.pos += len("null")
	v.SetZero()
	return nil
}

func (d *decoder) pointerValue(v reflect.Value) error {
	elem := reflect.New(v.Type().Elem())
	if err := d.value(elem.Elem()); err != nil {
		return err
	}
	v.Set(elem)
	return nil
}

func (d *decoder) anyValue(v reflect.Value) error {
	x, err := d.anything()
	if err != nil {
		return err
	}
	v.Set(reflect.ValueOf(x))
	return nil
}

// anything reads a value of no given type. A number keeps its text: it is no integer or float
// until someone asks for one.
func (d *decoder) anything() (any, error) {
	switch c := d.peek(); {
	case c == '{':
		m := map[string]any{}
		err := d.object(func(key string) error {
			x, err := d.anything()
			m[key] = x
			return err
		})
		return m, err
	case c == '[':
		list := []any{}
		err := d.array(func(int) error {
			x, err := d.anything()
			list = append(list, x)
			return err
		})
		return list, err
	case c == '"':
		return d.str()
	case c == '-' || isDigit(c):
		n, err := d.number()
		return json.Number(n), err
	}
	word, err := d.literal()
	if word == "null" {
		return nil, err
	}
	return word == "true", err
}

func (d *decoder) structValue(v reflect.Value) error {
	if d.peek() != '{' {
		return d.fail("want an object")
	}
	plan := d.structs[v.Type()]
	filled := make([]bool, v.NumField())
	err := d.object(func(key string) error {
		i, ok := plan.index[key]
		if !ok {
			return d.fail("unknown field")
		}
		filled[i] = true
		return d.value(v.Field(i))
	})
	if err != nil {
		return err
	}
	for _, name := range plan.required {
		if !filled[plan.index[name]] {
			return d.fail("the field " + name + " is required")
		}
	}
	return nil
}

func (d *decoder) mapValue(v reflect.Value) error {
	if d.peek() != '{' {
		return d.fail("want an object")
	}
	t := v.Type()
	m := reflect.MakeMap(t)
	err := d.object(func(key string) error {
		elem := reflect.New(t.Elem()).Elem()
		if err := d.value(elem); err != nil {
			return err
		}
		m.SetMapIndex(reflect.ValueOf(key).Convert(t.Key()), elem)
		return nil
	})
	if err != nil {
		return err
	}
	v.Set(m)
	return nil
}

func (d *decoder) sliceValue(v reflect.Value) error {
	if d.peek() != '[' {
		return d.fail("want an array")
	}
	t := v.Type()
	list := reflect.MakeSlice(t, 0, 0)
	err := d.array(func(int) error {
		elem := reflect.New(t.Elem()).Elem()
		if err := d.value(elem); err != nil {
			return err
		}
		list = reflect.Append(list, elem)
		return nil
	})
	if err != nil {
		return err
	}
	v.Set(list)
	return nil
}

func (d *decoder) stringValue(v reflect.Value) error {
	if d.peek() != '"' {
		return d.fail("want a string")
	}
	s, err := d.str()
	if err != nil {
		return err
	}
	v.SetString(s)
	return nil
}

func (d *decoder) boolValue(v reflect.Value) error {
	if c := d.peek(); c != 't' && c != 'f' {
		return d.fail("want true or false")
	}
	word, err := d.literal()
	if err != nil {
		return err
	}
	v.SetBool(word == "true")
	return nil
}

// numberValue gives json.Number a number's text as it is, as an empty interface gets it. A
// string is refused: encoding/json takes "1" too, a second form of the same number.
func (d *decoder) numberValue(v reflect.Value) error {
	text, err := d.numberText("want a number")
	if err != nil {
		return err
	}
	v.SetString(text)
	return nil
}

func (d *decoder) intValue(v reflect.Value) error {
	text, err := d.integer()
	if err != nil {
		return err
	}
	n, err := strconv.ParseInt(text, 10, v.Type().Bits())
	if err != nil {
		return d.fail("the integer is out of the range of " + v.Type().String())
	}
	v.SetInt(n)
	return nil
}

func (d *decoder) uintValue(v reflect.Value) error {
	text, err := d.integer()
	if err != nil {
		return err
	}
	if strings.HasPrefix(text, "-") {
		return d.fail("a negative number for " + v.Type().String())
	}
	n, err := strconv.ParseUint(text, 10, v.Type().Bits())
	if err != nil {
		return d.fail("the integer is out of the range of " + v.Type().String())
	}
	v.SetUint(n)
	return nil
}

// integer reads a number that must be an integer. -0 is refused with the fraction and the
// exponent: the host's serde reads it as a float, which no integer field takes.
func (d *decoder) integer() (string, error) {
	text, err := d.numberText("want an integer")
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(text, ".eE") || text == "-0" {
		return "", d.fail("an integer is written without a fraction, an exponent or a minus zero")
	}
	return text, nil
}

func (d *decoder) floatValue(v reflect.Value) error {
	text, err := d.numberText("want a number")
	if err != nil {
		return err
	}
	f, err := nearestFloat(text, v.Type().Bits())
	if err != nil {
		return d.fail("the number is out of the range of " + v.Type().String())
	}
	v.SetFloat(f)
	return nil
}

// farExponent is past any run of zeros a document holds: a number with an exponent of its size
// is 0 or out of range.
const farExponent = 1 << 40

// nearestFloat reads the text of a number as the float of bits nearest to it. strconv.ParseFloat
// keeps five digits of an exponent, as a number that far out is 0 or out of range whatever the
// rest is, and a run of zeros breaks that: 0.000...1e100000 with 9999 zeros comes out as 1, where
// the host finds it out of range. So the zeros go into the exponent first.
func nearestFloat(text string, bits int) (float64, error) {
	text, negative := strings.CutPrefix(text, "-")
	mantissa, exponent, _ := strings.Cut(strings.ToLower(text), "e")
	whole, fraction, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	// The number is 0.<digits> times ten to this power.
	power := int64(len(digits) - len(fraction))
	if exponent != "" {
		// The scanner has read it as an integer, so the one error is that of its range, and an
		// exponent out of it comes as the last value within.
		n, _ := strconv.ParseInt(exponent, 10, 64)
		power += min(max(n, -farExponent), farExponent)
	}
	f, err := strconv.ParseFloat("0."+digits+"e"+strconv.FormatInt(power, 10), bits)
	if negative {
		f = -f
	}
	return f, err
}

// numberText reads the number at the scanner and returns its text; what is not a number is
// refused with want.
func (d *decoder) numberText(want string) (string, error) {
	if c := d.peek(); c != '-' && !isDigit(c) {
		return "", d.fail(want)
	}
	return d.number()
}
