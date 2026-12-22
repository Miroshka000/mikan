package v3auth

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/model"
)

// editedScope is a scope at the hands of an edit.
type editedScope struct{ spec.Permission }

// lay puts e over the scope. A budget must be the scope's own and of the form e gives it in; how much
// of it he may give is not looked at here.
func (s *editedScope) lay(field string, e ScopeEdit, tier spec.Tier) error {
	if err := s.layObjects(field, e); err != nil {
		return err
	}
	if e.Fields != nil {
		s.Fields = sortedOnce(e.Fields)
	}
	numbers := spec.WithDefaults(spec.Permission{Scope: s.Scope}, tier).Limits
	for name, n := range e.Limits {
		if _, ok := numbers[name]; !ok {
			return refuseEdit(field, EditNotOffered, "the scope has no number %q", name)
		}
		s.Limits = setScope(s.Limits, name, n)
	}
	for name, ids := range e.Lists {
		if !s.hasBudget(name, BudgetList) {
			return refuseEdit(field, EditNotOffered, "the scope has no list %q", name)
		}
		s.Lists = setScope(s.Lists, name, sortedOnce(ids))
	}
	for name, bounds := range e.Ranges {
		if !s.hasBudget(name, BudgetRange) {
			return refuseEdit(field, EditNotOffered, "the scope has no range %q", name)
		}
		s.Ranges = setScope(s.Ranges, name, rangesOf(bounds))
	}
	return nil
}

func (s *editedScope) hasBudget(name, kind string) bool {
	return spec.Budgets[name].Kind == kind &&
		slices.ContainsFunc(spec.Scopes[s.Scope].Limits, func(l spec.ScopeLimit) bool { return l.Name == name })
}

// layObjects takes the selector and the conditions of its segment.
func (s *editedScope) layObjects(field string, e ScopeEdit) error {
	field += editSegment
	if e.Objects != "" && e.Objects != s.Objects {
		s.Objects, s.Segment = e.Objects, spec.Segment{}
	}
	if e.Segment != nil {
		if s.Objects != spec.SelectorSegment {
			return refuseEdit(field, EditInvalid, "conditions of a segment with objects %q", s.Objects)
		}
		segment, err := segmentOf(*e.Segment)
		if err != nil {
			return refuseEdit(field, EditInvalid, "%v", err)
		}
		s.Segment = segment
	}
	if s.Objects == spec.SelectorSegment && s.Segment.Empty() {
		return refuseEdit(field, EditSegmentRequired, "a segment without conditions opens every subscription")
	}
	return nil
}

// segmentMax bounds each list of a segment: every call of the addon sends them to the database.
const segmentMax = 1000

// segmentStates are the states a condition of a segment names (model.State).
var segmentStates = []string{model.StateActive, model.StateExpiring, model.StateLimited, model.StateExpired, model.StateDisabled}

// segmentOf is a segment in one form: each list sorted, every value once, and one left empty not
// there, which is how it reads (§4.1). It refuses a condition nothing can meet and annotations: the
// panel keeps none yet, and the resolver opens nothing by a segment it cannot check.
func segmentOf(s spec.Segment) (spec.Segment, error) {
	out := spec.Segment{Tariffs: sortedOnce(s.Tariffs), Groups: sortedOnce(s.Groups), Folders: sortedOnce(s.Folders),
		Tags: wordsOf(s.Tags), States: wordsOf(s.States)}
	for _, ids := range [][]int64{out.Tariffs, out.Groups, out.Folders} {
		if len(ids) > segmentMax || len(ids) > 0 && ids[0] < 1 {
			return spec.Segment{}, fmt.Errorf("want at most %d ids in a list, each above 0", segmentMax)
		}
	}
	if len(out.Tags) > segmentMax {
		return spec.Segment{}, fmt.Errorf("want at most %d tags", segmentMax)
	}
	for _, state := range out.States {
		if !slices.Contains(segmentStates, state) {
			return spec.Segment{}, fmt.Errorf("there is no state %q", state)
		}
	}
	if len(s.Annotations) > 0 {
		return spec.Segment{}, errors.New("the panel keeps no annotations yet")
	}
	return out, nil
}

// wordsOf are the words of a list, trimmed as the panel keeps tags (domain.EncodeTags), the empty
// ones dropped.
func wordsOf(list []string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return sortedOnce(out)
}

// rangesOf are bounds as addons/spec has them, by currency.
func rangesOf(bounds PriceRanges) []spec.PriceRange {
	out := make([]spec.PriceRange, 0, len(bounds))
	for _, currency := range slices.Sorted(maps.Keys(bounds)) {
		out = append(out, spec.PriceRange{Currency: currency, Min: bounds[currency].Min, Max: bounds[currency].Max})
	}
	return out
}

// sortedOnce is list sorted with each member once, nil for an empty one.
func sortedOnce[T cmp.Ordered](list []T) []T {
	return slices.Compact(slices.Sorted(slices.Values(list)))
}
