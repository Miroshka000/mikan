package spec

import (
	"maps"
	"slices"
)

// Segment is the admin's predicate of a permission with objects segment (§4.1): a subscription
// is in it when it has one of the values of every list given and carries every annotation.
// The JSON is that of addon_grants_v3.segments.
type Segment struct {
	Tariffs []int64  `json:"tariffs,omitempty"`
	Groups  []int64  `json:"groups,omitempty"`
	Folders []int64  `json:"folders,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	States  []string `json:"states,omitempty"`
	// Annotations are x.<ns>.<key> values the subscription must carry.
	Annotations map[string]string `json:"annotations,omitempty"`
}

// Empty: the predicate has no list with a value in it and no annotation, {} and
// {"tariffs": []} alike. A list left empty does not narrow, so an empty predicate would open
// every subscription: it is never granted (Р7).
func (s Segment) Empty() bool {
	return len(s.Tariffs) == 0 && len(s.Groups) == 0 && len(s.Folders) == 0 && len(s.Tags) == 0 &&
		len(s.States) == 0 && len(s.Annotations) == 0
}

// Fields are the subscription fields the predicate filters on, named as the combos of
// scopes.yaml name what an addon writes itself (K2): tariff, group, folder, tags, state and
// each x.<ns>.<key>.
func (s Segment) Fields() []string {
	var out []string
	for _, f := range []struct {
		name string
		set  bool
	}{
		{"tariff", len(s.Tariffs) > 0}, {"group", len(s.Groups) > 0}, {"folder", len(s.Folders) > 0},
		{"tags", len(s.Tags) > 0}, {"state", len(s.States) > 0},
	} {
		if f.set {
			out = append(out, f.name)
		}
	}
	return append(out, slices.Sorted(maps.Keys(s.Annotations))...)
}

// within says whether s selects no subscription outside of wider: every list of wider is in s
// and holds no value wider does not, and every annotation of wider is in s with its value. A
// list or an annotation s adds narrows it further.
func (s Segment) within(wider Segment) bool {
	return listWithin(s.Tariffs, wider.Tariffs) && listWithin(s.Groups, wider.Groups) &&
		listWithin(s.Folders, wider.Folders) && listWithin(s.Tags, wider.Tags) &&
		listWithin(s.States, wider.States) && annotationsWithin(s.Annotations, wider.Annotations)
}

// listWithin is one list of a predicate: one that wider leaves empty does not narrow it, so
// any list is within it; one wider gives must be given, with no value wider does not have.
func listWithin[T comparable](list, wider []T) bool {
	if len(wider) == 0 {
		return true
	}
	_, outside := missing(list, wider)
	return len(list) > 0 && !outside
}

func annotationsWithin(have, wider map[string]string) bool {
	for key, value := range wider {
		if v, ok := have[key]; !ok || v != value {
			return false
		}
	}
	return true
}

// missing is the first value of have that of does not hold, false when of holds them all.
func missing[T comparable](have, of []T) (T, bool) {
	i := slices.IndexFunc(have, func(v T) bool { return !slices.Contains(of, v) })
	if i < 0 {
		var none T
		return none, false
	}
	return have[i], true
}
