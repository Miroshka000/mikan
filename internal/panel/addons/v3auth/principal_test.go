package v3auth_test

import (
	"testing"

	"mikan/internal/panel/addons/v3auth"
)

// A predicate is empty when nothing in it narrows: no list with an id, a tag or a state in it
// and no annotation. {} and {"tariffs": []} alike would open every subscription (§4.1).
func TestSegmentEmpty(t *testing.T) {
	for _, c := range []struct {
		name  string
		seg   v3auth.Segment
		empty bool
	}{
		{"nothing", v3auth.Segment{}, true},
		{"empty lists", v3auth.Segment{Tariffs: []int64{}, Groups: []int64{}, Folders: []int64{}, Tags: []string{}, States: []string{}}, true},
		{"empty annotations", v3auth.Segment{Annotations: map[string]string{}}, true},
		{"a tariff", v3auth.Segment{Tariffs: []int64{3}}, false},
		{"a group", v3auth.Segment{Groups: []int64{1}}, false},
		{"a folder", v3auth.Segment{Folders: []int64{2}}, false},
		{"a tag", v3auth.Segment{Tags: []string{"vip"}}, false},
		{"a state", v3auth.Segment{States: []string{"active"}}, false},
		{"an annotation", v3auth.Segment{Annotations: map[string]string{"x.acme.vip": "1"}}, false},
		{"one list of several", v3auth.Segment{Tariffs: []int64{}, Tags: []string{"vip"}}, false},
	} {
		if got := c.seg.Empty(); got != c.empty {
			t.Errorf("%s: Empty() = %t, want %t", c.name, got, c.empty)
		}
	}
}
