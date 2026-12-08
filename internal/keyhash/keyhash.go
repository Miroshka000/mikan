// Package keyhash makes keys that say whether a value changed since it was sent: hashes
// written value by value, for the panel's keys of a node's state and the policies the panel
// and the node both key. Writing them as JSON first cost megabytes of allocation and tens
// of milliseconds for a node's thousands of slots and policies at every turn.
//
// A key is compared within one process only, never stored or sent: the seed is the
// process's own.
package keyhash

import (
	"encoding"
	"encoding/binary"
	"encoding/json"
	"hash/maphash"
	"math"
	"reflect"
	"sync"
)

var seed = maphash.MakeSeed()

// Hash writes values one after the other, each delimited (a string by its length, a list by
// its count, nil apart from empty), so different values do not run together.
type Hash struct{ h maphash.Hash }

func New() *Hash {
	k := &Hash{}
	k.h.SetSeed(seed)
	return k
}

// Of is the key of values, each written whole, down to its leaves (Value), with its type.
func Of(values ...any) uint64 {
	k := New()
	for i := range values {
		k.Value(reflect.ValueOf(&values[i]).Elem())
	}
	return k.Sum()
}

func (k *Hash) Sum() uint64 { return k.h.Sum64() }

func (k *Hash) Int(n int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	_, _ = k.h.Write(b[:])
}

func (k *Hash) Bool(v bool) {
	if v {
		_ = k.h.WriteByte(1)
		return
	}
	_ = k.h.WriteByte(0)
}

func (k *Hash) String(s string) {
	k.Int(int64(len(s)))
	_, _ = k.h.WriteString(s)
}

func (k *Hash) Bytes(b []byte) {
	k.Int(int64(len(b)))
	_, _ = k.h.Write(b)
}

// Strings writes a list of strings; nil and empty alike.
func (k *Hash) Strings(ss []string) {
	k.Int(int64(len(ss)))
	for _, s := range ss {
		k.String(s)
	}
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// Value writes v whole, by reflection, so a field added to a type is in the key without
// being named anywhere: what JSON would send of it, and a nil apart from an empty list, map
// or pointer.
func (k *Hash) Value(v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid:
		k.Bool(true) // a nil interface, as a nil pointer
	case reflect.String:
		k.String(v.String())
	case reflect.Bool:
		k.Bool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		k.Int(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		k.Int(int64(v.Uint()))
	case reflect.Float32, reflect.Float64:
		k.Int(int64(math.Float64bits(v.Float())))
	case reflect.Pointer:
		k.Bool(v.IsNil())
		if !v.IsNil() {
			k.Value(v.Elem())
		}
	case reflect.Interface:
		k.Bool(v.IsNil())
		if !v.IsNil() {
			// What it holds may be of any type: the type goes first, so that "" and 0, or two
			// structs of other fields, are not written alike.
			k.String(v.Elem().Type().String())
			k.Value(v.Elem())
		}
	case reflect.Slice:
		k.Bool(v.IsNil())
		if v.Type().Elem().Kind() == reflect.Uint8 {
			k.Bytes(v.Bytes())
			return
		}
		k.elements(v)
	case reflect.Array:
		k.elements(v)
	case reflect.Map:
		k.Bool(v.IsNil())
		k.entries(v)
	case reflect.Struct:
		k.fields(v)
	default:
		k.String(v.Kind().String()) // channels and functions: JSON sends none of them
	}
}

func (k *Hash) elements(v reflect.Value) {
	k.Int(int64(v.Len()))
	for i := range v.Len() {
		k.Value(v.Index(i))
	}
}

// entries writes a map in no order: its entries' own hashes added up.
func (k *Hash) entries(v reflect.Value) {
	k.Int(int64(v.Len()))
	var sum uint64
	for it := v.MapRange(); it.Next(); {
		e := New()
		e.Value(it.Key())
		e.Value(it.Value())
		sum += e.Sum()
	}
	k.Int(int64(sum))
}

func (k *Hash) fields(v reflect.Value) {
	p := planOf(v.Type())
	if p.marshal && v.CanInterface() {
		raw, err := json.Marshal(v.Interface())
		if err != nil {
			k.String(err.Error())
			return
		}
		k.Bytes(raw)
		return
	}
	for _, i := range p.fields {
		k.Value(v.Field(i))
	}
}

// plan is how a struct type is written: as it marshals itself when it does (time.Time keeps
// its value in fields of its own), else by the fields JSON sends of it, the embedded
// structs' among them.
type plan struct {
	marshal bool
	fields  []int
}

var plans sync.Map // reflect.Type → *plan

func planOf(t reflect.Type) *plan {
	if p, ok := plans.Load(t); ok {
		return p.(*plan)
	}
	p := &plan{marshal: t.Implements(jsonMarshaler) || t.Implements(textMarshaler)}
	for i := range t.NumField() {
		f := t.Field(i)
		if f.Tag.Get("json") == "-" || !f.IsExported() && !f.Anonymous {
			continue
		}
		p.fields = append(p.fields, i)
	}
	plans.Store(t, p)
	return p
}
