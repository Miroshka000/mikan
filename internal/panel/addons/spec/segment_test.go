package spec

import (
	"slices"
	"testing"
)

// Р7: a predicate with no list that has a value in it opens every subscription, {} and
// {"tariffs": []} alike.
func TestSegmentEmpty(t *testing.T) {
	cases := []struct {
		name  string
		s     Segment
		empty bool
	}{
		{"no list", Segment{}, true},
		{"empty lists", Segment{Tariffs: []int64{}, Tags: []string{}}, true},
		{"empty annotations", Segment{Annotations: map[string]string{}}, true},
		{"a tariff", Segment{Tariffs: []int64{3}}, false},
		{"a group", Segment{Groups: []int64{1}}, false},
		{"a folder", Segment{Folders: []int64{1}}, false},
		{"a tag", Segment{Tags: []string{"vip"}}, false},
		{"a state", Segment{States: []string{"active"}}, false},
		{"an annotation", Segment{Annotations: map[string]string{"x.acme.vip": "1"}}, false},
	}
	for _, tc := range cases {
		if got := tc.s.Empty(); got != tc.empty {
			t.Errorf("%s: Empty() = %t", tc.name, got)
		}
	}
}

// The fields are named as the combos of scopes.yaml name what an addon writes itself (K2).
func TestSegmentFields(t *testing.T) {
	s := Segment{Tariffs: []int64{3}, Groups: []int64{2}, Folders: []int64{1}, Tags: []string{"vip"},
		States: []string{"active"}, Annotations: map[string]string{"x.acme.b": "1", "x.acme.a": "2"}}
	want := []string{"tariff", "group", "folder", "tags", "state", "x.acme.a", "x.acme.b"}
	if got := s.Fields(); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := (Segment{Tags: []string{}}).Fields(); len(got) != 0 {
		t.Errorf("an empty list filters on %v", got)
	}
}
