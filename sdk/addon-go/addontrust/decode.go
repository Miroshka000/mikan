package addontrust

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// rawMessageType gets a value's bytes as they are.
var rawMessageType = reflect.TypeFor[json.RawMessage]()

// fieldTables keeps the JSON names of a struct type's fields: types do not change while a
// program runs, and a document is read field by field.
var fieldTables sync.Map // reflect.Type -> fieldTable

// fieldTable maps a struct's JSON names to field indexes, or says why the struct cannot be read.
type fieldTable struct {
	index map[string]int
	err   error
}

// decoder fills a Go value from a document checkDocument has passed: its syntax is sound, so
// what is left to refuse is a type the value does not fit.
type decoder struct {
	scanner
}

// value reads the value at the scanner into v.
func (d *decoder) value(v reflect.Value) error {
	if v.Type() == rawMessageType {
		return d.raw(v)
	}
	if d.peek() == 'n' {
		return d.null(v)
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
	return d.unsupported(v.Type())
}

// unsupported is no *DecodeError: the document is not at fault when the Go type is.
func (d *decoder) unsupported(t reflect.Type) error {
	return fmt.Errorf("addontrust: DecodeStrict cannot read into %s, at %q", t, d.pointer())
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
	switch k := v.Kind(); {
	case k == reflect.Interface && v.NumMethod() != 0:
		return d.unsupported(v.Type())
	case k != reflect.Pointer && k != reflect.Interface:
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
	if v.NumMethod() != 0 {
		return d.unsupported(v.Type())
	}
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
	fields, err := fieldsOf(v.Type())
	if err != nil {
		return fmt.Errorf("addontrust: at %q: %w", d.pointer(), err)
	}
	return d.object(func(key string) error {
		i, ok := fields[key]
		if !ok {
			return d.fail("unknown field")
		}
		return d.value(v.Field(i))
	})
}

func (d *decoder) mapValue(v reflect.Value) error {
	t := v.Type()
	if t.Key().Kind() != reflect.String {
		return d.unsupported(t)
	}
	if d.peek() != '{' {
		return d.fail("want an object")
	}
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

// sliceValue reads an array. []byte is refused: encoding/json reads it from base64, and
// reading it here from an array of numbers instead would surprise.
func (d *decoder) sliceValue(v reflect.Value) error {
	t := v.Type()
	if t.Elem().Kind() == reflect.Uint8 {
		return d.unsupported(t)
	}
	if d.peek() != '[' {
		return d.fail("want an array")
	}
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
	if c := d.peek(); c != '-' && !isDigit(c) {
		return "", d.fail("want an integer")
	}
	text, err := d.number()
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(text, ".eE") || text == "-0" {
		return "", d.fail("an integer is written without a fraction, an exponent or a minus zero")
	}
	return text, nil
}

func (d *decoder) floatValue(v reflect.Value) error {
	if c := d.peek(); c != '-' && !isDigit(c) {
		return d.fail("want a number")
	}
	text, err := d.number()
	if err != nil {
		return err
	}
	f, err := strconv.ParseFloat(text, v.Type().Bits())
	if err != nil {
		return d.fail("the number is out of the range of " + v.Type().String())
	}
	v.SetFloat(f)
	return nil
}

// fieldsOf maps the JSON names of t's fields to their indexes.
func fieldsOf(t reflect.Type) (map[string]int, error) {
	if cached, ok := fieldTables.Load(t); ok {
		table := cached.(fieldTable)
		return table.index, table.err
	}
	index, err := readFields(t)
	fieldTables.Store(t, fieldTable{index: index, err: err})
	return index, err
}

func readFields(t reflect.Type) (map[string]int, error) {
	index := map[string]int{}
	for i := range t.NumField() {
		name, err := fieldName(t.Field(i))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		if name == "" {
			continue
		}
		if _, twice := index[name]; twice {
			return nil, fmt.Errorf("%s has two fields named %q", t, name)
		}
		index[name] = i
	}
	return index, nil
}

// fieldName is a field's JSON name as encoding/json gives it, or "" for a field that takes
// no part. An embedded field would bring encoding/json's rules of promotion along, and the
// ,string option a second form of a number: neither is supported.
func fieldName(f reflect.StructField) (string, error) {
	if f.Anonymous {
		return "", fmt.Errorf("embedded field %s is not supported", f.Name)
	}
	tag := f.Tag.Get("json")
	if !f.IsExported() || tag == "-" {
		return "", nil
	}
	name, options, _ := strings.Cut(tag, ",")
	if slices.Contains(strings.Split(options, ","), "string") {
		return "", fmt.Errorf("field %s: the string option is not supported", f.Name)
	}
	if name == "" {
		return f.Name, nil
	}
	return name, nil
}
