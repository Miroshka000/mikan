package keyhash

import (
	"testing"
	"time"
)

type inner struct{ X int }

type sample struct {
	S      string
	F      bool
	N      int64
	L      []string
	B      []byte
	M      map[string]int
	P      *inner
	T      time.Time
	Skip   string `json:"-"`
	hidden string
	inner
}

// The key follows what JSON would send of a value: lists and strings do not run together,
// nil is apart from empty, a map's order does not count, a time counts though its value is
// in fields of its own, embedded fields count, and what JSON leaves out does not.
func TestOfFollowsWhatIsSent(t *testing.T) {
	base := Of(sample{})
	differ := map[string]sample{
		"string":         {S: "x"},
		"bool":           {F: true},
		"number":         {N: 1},
		"empty list":     {L: []string{}},
		"list":           {L: []string{""}},
		"bytes":          {B: []byte{0}},
		"empty map":      {M: map[string]int{}},
		"pointer":        {P: &inner{}},
		"time":           {T: time.Unix(7, 0)},
		"embedded field": {inner: inner{X: 1}},
	}
	for name, v := range differ {
		if Of(v) == base {
			t.Errorf("%s does not change the key", name)
		}
	}
	for name, v := range map[string]sample{"json:\"-\"": {Skip: "x"}, "unexported": {hidden: "x"}} {
		if Of(v) != base {
			t.Errorf("%s changes the key", name)
		}
	}
	if Of(sample{L: []string{"ab", ""}}) == Of(sample{L: []string{"a", "b"}}) {
		t.Error("the strings of a list run together")
	}
	if Of("a", "b") == Of("ab", "") {
		t.Error("the values run together")
	}
	m := map[string]int{}
	for i := range 50 {
		m[string(rune('a'+i%26))+string(rune('a'+i/26))] = i
	}
	if Of(m) != Of(m) {
		t.Error("a map's order counts")
	}
	if Of(sample{M: map[string]int{"a": 1}}) == Of(sample{M: map[string]int{"a": 2}}) {
		t.Error("a map's value does not count")
	}
}
