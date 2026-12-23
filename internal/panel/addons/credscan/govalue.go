package credscan

import (
	"encoding"
	"reflect"
	"strconv"
)

// goValue walks a Go value of a type JSON does not decode to, by its kind: a map, slice, array or
// pointer item by item, a string or bytes as text, a bool or a number as nothing. Bytes are read
// as text and not as the base64 encoding/json writes of them: an addon decodes that as easily,
// and a credential in it would pass unread. A struct, and what has no JSON form, is refused as
// past a limit: which of a struct's fields reach an addon, and how, is its owner's to say.
func (w *walk) goValue(v reflect.Value) *Finding {
	switch {
	case v.Kind() == reflect.Bool, v.CanInt(), v.CanUint(), v.CanFloat():
		return nil
	case v.Kind() == reflect.String:
		return w.text(v.String())
	case v.Kind() == reflect.Pointer:
		if v.IsNil() {
			return nil
		}
		// One more node: a pointer to itself would otherwise be followed for ever.
		return w.value(v.Elem().Interface())
	case v.Kind() == reflect.Slice, v.Kind() == reflect.Array:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return w.text(byteText(v))
		}
		return w.goItems(v)
	case v.Kind() == reflect.Map:
		return w.goObject(v)
	}
	return w.found(KindTooLarge)
}

// byteText is the bytes of a slice or an array of bytes as text.
func byteText(v reflect.Value) string {
	if v.Kind() == reflect.Slice {
		return string(v.Bytes())
	}
	b := make([]byte, v.Len())
	for i := range b {
		b[i] = byte(v.Index(i).Uint())
	}
	return string(b)
}

// goItems walks the items of a slice or an array as those of an array.
func (w *walk) goItems(a reflect.Value) *Finding {
	for i := range a.Len() {
		if f := w.under(step{index: i}, a.Index(i).Interface()); f != nil {
			return f
		}
	}
	return nil
}

// goObject walks a map as an object, under the keys encoding/json writes of it.
func (w *walk) goObject(m reflect.Value) *Finding {
	items := make(map[string]any, m.Len())
	for it := m.MapRange(); it.Next(); {
		key, ok := keyText(it.Key())
		if !ok {
			return w.found(KindTooLarge)
		}
		items[key] = it.Value().Interface()
	}
	return w.object(items)
}

// keyText is a map's key as encoding/json writes it: a string as it is, else what the key writes
// itself as text, else a number; ok is false for a key of another kind, which JSON has not.
func keyText(k reflect.Value) (text string, ok bool) {
	if k.Kind() == reflect.String {
		return k.String(), true
	}
	if m, isText := k.Interface().(encoding.TextMarshaler); isText {
		b, err := m.MarshalText()
		return string(b), err == nil
	}
	switch {
	case k.CanInt():
		return strconv.FormatInt(k.Int(), 10), true
	case k.CanUint():
		return strconv.FormatUint(k.Uint(), 10), true
	}
	return "", false
}
