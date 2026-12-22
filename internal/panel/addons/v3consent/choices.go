package v3consent

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/model"
)

// ConsentChoices is what the admin chose in a window. What he leaves out stays as the window
// offers it, so a request without choices approves the window as it came.
type ConsentChoices struct {
	// Denied are all of the optional scopes he does not give; nil leaves them as offered.
	Denied             []string               `json:"denied,omitempty" doc:"Все необязательные права, которые админ не даёт; нет поля — как предлагает окно"`
	Scopes             map[string]ScopeChoice `json:"scopes,omitempty" doc:"Выбор по областям; чего нет, остаётся как в окне"`
	ContactsWindowDays int                    `json:"contacts_window_days,omitempty" minimum:"0" maximum:"365" doc:"0 — как предлагает окно"`
}

// ScopeChoice is what the admin chose of one scope. A choice only narrows what the addon asks.
type ScopeChoice struct {
	Objects string                        `json:"objects,omitempty" doc:"Селектор из selectors"`
	Segment *spec.Segment                 `json:"segment,omitempty" doc:"Условия сегмента, хотя бы одно; только с objects segment"`
	Fields  []string                      `json:"fields,omitempty" doc:"Классы полей, которые админ даёт; пустой список — ни одного"`
	Limits  map[string]int64              `json:"limits,omitempty"`
	Lists   map[string][]int64            `json:"lists,omitempty"`
	Ranges  map[string]v3auth.PriceRanges `json:"ranges,omitempty" doc:"Границы цен по валютам в минимальных единицах"`
}

// The codes a choice is refused with: the admin's request answers 422 at the field.
const (
	// CodeSegmentRequired is a segment without a condition: it would open every subscription (Р7).
	CodeSegmentRequired = "segment_required"
	// CodeScopeRequired is a scope left out that the addon does not work without.
	CodeScopeRequired = "scope_required"
	// CodeNotOffered is what the window does not offer: a scope it does not have, or more than the
	// addon asks.
	CodeNotOffered = "choice_not_offered"
	// CodeInvalid is a condition of a segment nothing can meet.
	CodeInvalid = "choice_invalid"
)

// ChoiceError is a choice the window does not take.
type ChoiceError struct {
	// Field is the place in ConsentChoices as JSON has it, such as scopes.users:read.segment.
	Field string
	Code  string
	// Reason is for the log.
	Reason string
}

func (e *ChoiceError) Error() string {
	return fmt.Sprintf("v3consent: %q: %s: %s", e.Field, e.Code, e.Reason) // a field may be of the request's own words
}

func refuseChoice(field, code, format string, args ...any) error {
	return &ChoiceError{Field: field, Code: code, Reason: fmt.Sprintf(format, args...)}
}

// The places of a choice in ConsentChoices.
const (
	fieldDenied   = "denied"
	fieldScopes   = "scopes."
	fieldContacts = "contacts_window_days"
	fieldSegment  = ".segment"
)

// choose puts the admin's choices into the window. It only lays them over what the window offers:
// that each narrows what is asked is for spec.Narrow to say, which has the order of selectors,
// segments and budgets for the changes of a grant as well.
func (o *offer) choose(c ConsentChoices) error {
	if err := o.deny(c.Denied); err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(c.Scopes)) {
		field := fieldScopes + name
		s := o.scope(name)
		if s == nil {
			return refuseChoice(field, CodeNotOffered, "the window has no such scope")
		}
		if err := s.choose(field, c.Scopes[name]); err != nil {
			return err
		}
	}
	if days := c.ContactsWindowDays; days != 0 {
		if most := o.checked.Grant.ContactsWindowDays; days < 1 || days > most {
			return refuseChoice(fieldContacts, CodeNotOffered, "%d days, the addon asks %d", days, most)
		}
		o.contacts = days
	}
	return nil
}

// deny takes the whole list of the optional scopes the admin does not give, nil for the one
// offered.
func (o *offer) deny(denied []string) error {
	if denied == nil {
		return nil
	}
	for _, name := range denied {
		switch s := o.scope(name); {
		case s == nil:
			return refuseChoice(fieldDenied, CodeNotOffered, "the window has no scope %q", name)
		case !s.optional:
			return refuseChoice(fieldDenied, CodeScopeRequired, "the addon does not work without %s", name)
		}
	}
	for i := range o.scopes {
		s := &o.scopes[i]
		s.denied = slices.Contains(denied, s.asked.Scope)
	}
	return nil
}

// choose puts the admin's choice of one scope, at the field of the choices, over what is offered.
func (s *scopeOffer) choose(field string, c ScopeChoice) error {
	if err := s.chooseObjects(field, c); err != nil {
		return err
	}
	if c.Fields != nil {
		classes := make([]spec.FieldClass, len(c.Fields))
		for i, f := range c.Fields {
			classes[i] = spec.FieldClass(f)
		}
		s.given.Fields = fieldsOf(classes)
	}
	strange := slices.Concat(strangers(c.Limits, s.asked.Limits), strangers(c.Lists, s.asked.Lists), strangers(c.Ranges, s.asked.Ranges))
	if len(strange) > 0 {
		return refuseChoice(field, CodeNotOffered, "the scope has no such budget: %q", strange[0])
	}
	for name, n := range c.Limits {
		s.given.Limits = put(s.given.Limits, name, n)
	}
	for name, ids := range c.Lists {
		s.given.Lists = put(s.given.Lists, name, listOf(ids))
	}
	for name, bounds := range c.Ranges {
		s.given.Ranges = put(s.given.Ranges, name, rangesOf(bounds))
	}
	if err := s.narrows(); err != nil {
		return refuseChoice(field, CodeNotOffered, "%v", err)
	}
	return nil
}

// strangers are the budgets a choice names that the scope has none of in that form, sorted.
func strangers[C, A any](chosen map[string]C, asked map[string]A) []string {
	var out []string
	for name := range chosen {
		if _, ok := asked[name]; !ok {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// narrows is nil when what is given is no more than what is asked. A segment without conditions,
// which the window shows for the admin to set, stands here for one that has some.
func (s *scopeOffer) narrows() error {
	given := s.given
	if s.unset() {
		given.Segment = spec.Segment{Tariffs: []int64{1}}
	}
	return spec.Narrow(s.asked, given)
}

// chooseObjects takes the selector and the conditions of its segment. Another selector drops the
// conditions of the one before.
func (s *scopeOffer) chooseObjects(field string, c ScopeChoice) error {
	if objects := spec.Selector(c.Objects); objects != "" && objects != s.given.Objects {
		s.given.Objects, s.given.Segment = objects, spec.Segment{}
	}
	if c.Segment == nil {
		return nil
	}
	field += fieldSegment
	if s.given.Objects != spec.SelectorSegment {
		return refuseChoice(field, CodeInvalid, "conditions of a segment with objects %q", s.given.Objects)
	}
	segment, err := segmentOf(*c.Segment)
	if err != nil {
		return refuseChoice(field, CodeInvalid, "%v", err)
	}
	if segment.Empty() {
		return refuseChoice(field, CodeSegmentRequired, "a segment without conditions opens every subscription")
	}
	s.given.Segment = segment
	return nil
}

// segmentMax bounds each list of a segment: every call of the addon sends them to the database.
const segmentMax = 1000

// segmentStates are the states a condition of a segment names (model.State).
var segmentStates = []string{model.StateActive, model.StateExpiring, model.StateLimited, model.StateExpired, model.StateDisabled}

// segmentOf is a segment in its one form: each list sorted, every value once, and one left empty
// not there, which is how it reads (§4.1). It refuses a condition nothing can meet and annotations:
// the panel keeps none yet, and the resolver opens nothing by a segment it cannot check.
func segmentOf(s spec.Segment) (spec.Segment, error) {
	out := spec.Segment{Tariffs: sortedSet(s.Tariffs, nil), Groups: sortedSet(s.Groups, nil), Folders: sortedSet(s.Folders, nil),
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
	return sortedSet(out, nil)
}
