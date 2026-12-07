package nodesync

import (
	"encoding"
	"encoding/binary"
	"encoding/json"
	"hash/maphash"
	"math"
	"reflect"
	"sync"

	"mikan/internal/nodeapi"
)

// The keys say whether what a node holds changed since it was sent. They are hashes written
// value by value: JSON of the state and of every policy at every turn cost megabytes of
// allocation and tens of milliseconds a node. A key is compared within this process only,
// never stored, so a seed of the process's own does.
var keySeed = maphash.MakeSeed()

// keyHash writes values one after the other, each delimited (a string by its length, a
// list by its count, nil apart from empty), so two different values never write the same
// bytes.
type keyHash struct{ h maphash.Hash }

func newKeyHash() *keyHash {
	k := &keyHash{}
	k.h.SetSeed(keySeed)
	return k
}

func (k *keyHash) sum() uint64 { return k.h.Sum64() }

func (k *keyHash) int(n int64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], uint64(n))
	_, _ = k.h.Write(b[:])
}

func (k *keyHash) bool(v bool) {
	if v {
		_ = k.h.WriteByte(1)
		return
	}
	_ = k.h.WriteByte(0)
}

func (k *keyHash) string(s string) {
	k.int(int64(len(s)))
	_, _ = k.h.WriteString(s)
}

func (k *keyHash) bytes(b []byte) {
	k.int(int64(len(b)))
	_, _ = k.h.Write(b)
}

func (k *keyHash) strings(ss []string) {
	k.int(int64(len(ss)))
	for _, s := range ss {
		k.string(s)
	}
}

// stateKey is what the node holds of st besides the policies: the whole state, the
// revision, the counters' epoch and the policies left out. It is written by reflection, so
// a field added to the state is in the key without being named here (a list of the fields
// forgot some before).
func stateKey(st nodeapi.DesiredState) uint64 {
	st.Revision, st.Epoch, st.Policies = 0, "", nil
	k := newKeyHash()
	k.value(reflect.ValueOf(&st).Elem())
	return k.sum()
}

// policyKey is the policies whole, but for what changes with every byte, which the node
// tracks itself between pushes: the quotas left (only whether there is one) and their base.
// It is written field by field, the thousands of policies at every turn being the bulk of
// the work (TestPolicyKeyHoldsEveryField keeps the list whole).
func policyKey(ps []nodeapi.Policy) uint64 {
	k := newKeyHash()
	k.int(int64(len(ps)))
	for i := range ps {
		p := &ps[i]
		k.string(p.Slot)
		k.bool(p.Allowed)
		k.int(p.ExpiresAt)
		k.strings(p.Inbounds)
		k.int(int64(p.DeviceLimit))
		k.int(limited(p.QuotaRemaining))
		k.strings(p.OtherIPs)
		k.int(int64(len(p.Pools)))
		for _, q := range p.Pools {
			k.string(q.Pool)
			k.int(limited(q.Remaining))
			k.bool(q.Main)
		}
		k.bool(p.TorrentExempt)
		k.int(p.BannedUntil)
		k.int(int64(p.SpeedMbps))
		k.string(p.Group)
	}
	return k.sum()
}

// limited is what a key keeps of a quota left: -1 for none, 0 for one.
func limited(n int64) int64 {
	if n < 0 {
		return -1
	}
	return 0
}

var (
	jsonMarshaler = reflect.TypeFor[json.Marshaler]()
	textMarshaler = reflect.TypeFor[encoding.TextMarshaler]()
)

// value writes v whole, down to its leaves: what JSON would send of it, and a nil apart
// from an empty list, map or pointer.
func (k *keyHash) value(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		k.string(v.String())
	case reflect.Bool:
		k.bool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		k.int(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		k.int(int64(v.Uint()))
	case reflect.Float32, reflect.Float64:
		k.int(int64(math.Float64bits(v.Float())))
	case reflect.Pointer, reflect.Interface:
		k.bool(v.IsNil())
		if !v.IsNil() {
			k.value(v.Elem())
		}
	case reflect.Slice:
		k.bool(v.IsNil())
		if v.Type().Elem().Kind() == reflect.Uint8 {
			k.bytes(v.Bytes())
			return
		}
		k.elements(v)
	case reflect.Array:
		k.elements(v)
	case reflect.Map:
		k.bool(v.IsNil())
		k.entries(v)
	case reflect.Struct:
		k.fields(v)
	default:
		k.string(v.Kind().String()) // channels and functions: JSON sends none of them
	}
}

func (k *keyHash) elements(v reflect.Value) {
	k.int(int64(v.Len()))
	for i := range v.Len() {
		k.value(v.Index(i))
	}
}

// entries writes a map in no order: its entries' own hashes added up.
func (k *keyHash) entries(v reflect.Value) {
	k.int(int64(v.Len()))
	var sum uint64
	for it := v.MapRange(); it.Next(); {
		e := newKeyHash()
		e.value(it.Key())
		e.value(it.Value())
		sum += e.sum()
	}
	k.int(int64(sum))
}

func (k *keyHash) fields(v reflect.Value) {
	p := planOf(v.Type())
	if p.marshal && v.CanInterface() {
		raw, err := json.Marshal(v.Interface())
		if err != nil {
			k.string(err.Error())
			return
		}
		k.bytes(raw)
		return
	}
	for _, i := range p.fields {
		k.value(v.Field(i))
	}
}

// structPlan is how a struct type is written: as it marshals itself when it does (time.Time
// keeps its value in fields of its own), else by the fields JSON sends of it, the embedded
// structs' among them.
type structPlan struct {
	marshal bool
	fields  []int
}

var plans sync.Map // reflect.Type → *structPlan

func planOf(t reflect.Type) *structPlan {
	if p, ok := plans.Load(t); ok {
		return p.(*structPlan)
	}
	p := &structPlan{marshal: t.Implements(jsonMarshaler) || t.Implements(textMarshaler)}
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
