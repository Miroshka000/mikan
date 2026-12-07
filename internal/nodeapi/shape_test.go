package nodeapi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"mikan/internal/keyhash"
)

// leaf is a value with one of its leaves set, the way to it and the same value with the
// leaf left zero: what tells the leaf's own part.
type leaf struct {
	path    string
	v, zero reflect.Value
}

// leavesOf are values of t, each with one leaf set (a string, a number, a bool) and the way
// to it made: a pointer, a list of one, a map of one entry; a pointer to nothing, an empty
// list and a list of one zero element too.
func leavesOf(t reflect.Type, depth int) []leaf {
	if depth > 12 {
		return nil
	}
	zero := reflect.New(t).Elem()
	one := func(set func(reflect.Value)) []leaf {
		v := reflect.New(t).Elem()
		set(v)
		return []leaf{{"", v, zero}}
	}
	switch t {
	case reflect.TypeFor[json.RawMessage]():
		return one(func(v reflect.Value) { v.SetBytes([]byte("1")) })
	case reflect.TypeFor[time.Time]():
		return one(func(v reflect.Value) { v.Set(reflect.ValueOf(time.Unix(7, 0))) })
	}
	switch t.Kind() {
	case reflect.String:
		return one(func(v reflect.Value) { v.SetString("x") })
	case reflect.Bool:
		return one(func(v reflect.Value) { v.SetBool(true) })
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return one(func(v reflect.Value) { v.SetInt(7) })
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return one(func(v reflect.Value) { v.SetUint(7) })
	case reflect.Float32, reflect.Float64:
		return one(func(v reflect.Value) { v.SetFloat(1.5) })
	case reflect.Pointer:
		out := []leaf{{"&", reflect.New(t.Elem()), zero}}
		for _, l := range leavesOf(t.Elem(), depth+1) {
			p, pz := reflect.New(t.Elem()), reflect.New(t.Elem())
			p.Elem().Set(l.v)
			pz.Elem().Set(l.zero)
			out = append(out, leaf{"*" + l.path, p, pz})
		}
		return out
	case reflect.Slice:
		out := []leaf{{"[]", reflect.MakeSlice(t, 0, 0), zero}, {"[zero]", reflect.MakeSlice(t, 1, 1), zero}}
		for _, l := range leavesOf(t.Elem(), depth+1) {
			s, sz := reflect.MakeSlice(t, 1, 1), reflect.MakeSlice(t, 1, 1)
			s.Index(0).Set(l.v)
			sz.Index(0).Set(l.zero)
			out = append(out, leaf{"[0]" + l.path, s, sz})
		}
		return out
	case reflect.Map:
		var out []leaf
		for _, l := range leavesOf(t.Elem(), depth+1) {
			m, mz := reflect.MakeMap(t), reflect.MakeMap(t)
			m.SetMapIndex(reflect.New(t.Key()).Elem(), l.v)
			mz.SetMapIndex(reflect.New(t.Key()).Elem(), l.zero)
			out = append(out, leaf{"[k]" + l.path, m, mz})
		}
		return out
	case reflect.Struct:
		var out []leaf
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			for _, l := range leavesOf(f.Type, depth+1) {
				v, vz := reflect.New(t).Elem(), reflect.New(t).Elem()
				v.Field(i).Set(l.v)
				vz.Field(i).Set(l.zero)
				out = append(out, leaf{"." + f.Name + l.path, v, vz})
			}
		}
		return out
	}
	return nil
}

// The key of a state (keyhash, what the panel keys a node's state by) changes with
// anything in it the node is sent, down to the leaves of the nested types: wherever its JSON
// changes.
func TestKeyHoldsEveryLeafOfTheState(t *testing.T) {
	sent := func(st DesiredState) []byte {
		t.Helper()
		raw, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	leaves := leavesOf(reflect.TypeFor[DesiredState](), 0)
	if len(leaves) < 200 {
		t.Fatalf("%d leaves: the walk stops short", len(leaves))
	}
	for _, l := range leaves {
		st, without := l.v.Interface().(DesiredState), l.zero.Interface().(DesiredState)
		if keyhash.Of(st) == keyhash.Of(without) && !bytes.Equal(sent(st), sent(without)) {
			t.Errorf("%s does not change the key", l.path)
		}
	}
}

// A policy's shape changes with anything in it, but for the quota left beyond whether there
// is one, and its base: the node counts those itself.
func TestPolicyShapeHoldsEveryField(t *testing.T) {
	sent := func(p Policy) []byte {
		t.Helper()
		limited := func(n int64) int64 {
			if n < 0 {
				return -1
			}
			return 0
		}
		p.QuotaRemaining, p.BaseSeq = limited(p.QuotaRemaining), 0
		p.Pools = slices.Clone(p.Pools)
		for i := range p.Pools {
			p.Pools[i].Remaining = limited(p.Pools[i].Remaining)
		}
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	leaves := leavesOf(reflect.TypeFor[Policy](), 0)
	if len(leaves) < 20 {
		t.Fatalf("%d leaves: the walk stops short", len(leaves))
	}
	for _, l := range leaves {
		p, without := l.v.Interface().(Policy), l.zero.Interface().(Policy)
		if PolicyShape([]Policy{p}) == PolicyShape([]Policy{without}) && !bytes.Equal(sent(p), sent(without)) {
			t.Errorf("%s does not change the shape", l.path)
		}
	}
}

// What changes with every byte is not in the shape; a quota that ends is, and where one
// policy ends and the next begins.
func TestPolicyShapeLeavesOutTheBytes(t *testing.T) {
	shape := func(ps ...Policy) uint64 { return PolicyShape(ps) }
	if shape(Policy{QuotaRemaining: 5, BaseSeq: 9}) != shape(Policy{QuotaRemaining: 7}) {
		t.Error("the quota's bytes or its base change the shape")
	}
	if shape(Policy{QuotaRemaining: -1}) == shape(Policy{}) {
		t.Error("a quota that ends does not change the shape")
	}
	if shape(Policy{Pools: []PoolQuota{{Pool: "1", Remaining: -1}}}) == shape(Policy{Pools: []PoolQuota{{Pool: "1", Remaining: 5}}}) {
		t.Error("a group's quota that ends does not change the shape")
	}
	if shape(Policy{Slot: "ab"}, Policy{}) == shape(Policy{Slot: "a"}, Policy{Slot: "b"}) {
		t.Error("the policies run together")
	}
}
