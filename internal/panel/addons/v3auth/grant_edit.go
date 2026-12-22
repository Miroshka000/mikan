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

// GrantEdit is what the admin changes of a grant in force (§4.8, §4.9). What it leaves out stays.
type GrantEdit struct {
	// Take are the scopes he takes away: any of those the grant holds, whatever the addon says it
	// works without.
	Take []string
	// Scopes are the scopes he changes, or gives when the grant does not hold them.
	Scopes map[string]ScopeEdit
	// ContactsWindowDays is contacts.window_days, 0 to keep it.
	ContactsWindowDays int
}

// ScopeEdit is what he changes of one scope. What it leaves out stays as it is or, of a scope the
// grant does not hold, comes as the manifest asks it; a list or a range of such a scope is empty then.
type ScopeEdit struct {
	// Objects is the selector, "" to keep it. Another one drops the conditions of the segment before.
	Objects spec.Selector
	// Segment are the conditions of a segment, nil to keep them.
	Segment *spec.Segment
	// Fields are the classes of fields above the scope's own, nil to keep them.
	Fields []spec.FieldClass
	// Limits, Lists and Ranges are the budgets he changes, each whole.
	Limits map[string]int64
	Lists  map[string][]int64
	Ranges map[string]PriceRanges
}

// EditedGrant is an edit of a grant as decided by the rules of addons/spec.
type EditedGrant struct {
	Change Change
	// Widens: the edit gives what the grant does not hold, so it goes by Raise; otherwise by Narrow.
	Widens bool
	// Danger is the level he confirms, crit with his password (Р10): that of what the edit gives, as it
	// becomes. 0 when it gives nothing.
	Danger spec.Danger
}

// Nothing: the edit leaves the grant as it is, so there is nothing to write.
func (e EditedGrant) Nothing() bool { return len(e.Change.Told) == 0 }

// The codes of an EditError: 422 at its Field.
const (
	// EditNotOffered is more than the manifest asks or the panel has, or what the scope has none of.
	EditNotOffered = "choice_not_offered"
	// EditInvalid is what nothing can meet or two parts of the edit say otherwise.
	EditInvalid = "choice_invalid"
	// EditSegmentRequired is a segment without a condition: it would open every subscription (Р7).
	EditSegmentRequired = "segment_required"
)

// EditError is an edit the grant does not take.
type EditError struct {
	// Field is the place in the edit, such as scopes.users:read.segment.
	Field string
	Code  string
	// Reason is for the log.
	Reason string
}

func (e *EditError) Error() string {
	return fmt.Sprintf("v3auth: %q: %s: %s", e.Field, e.Code, e.Reason) // a field may be of the request's own words
}

func refuseEdit(field, code, format string, args ...any) error {
	return &EditError{Field: field, Code: code, Reason: fmt.Sprintf(format, args...)}
}

// The kinds of the budgets the admin alone sets, a list and bounds by currency (budgets.yaml).
const (
	budgetList  = "allowlist"
	budgetRange = "range"
)

// The places in an edit.
const (
	editTake     = "take"
	editScopes   = "scopes."
	editSegment  = ".segment"
	editContacts = "contacts_window_days"
)

// Edit decides e. That something is no more than the grant holds, or than the manifest asks, is
// spec.Narrow's to say, which has the order of selectors, segments and budgets for the window of
// consent as well. tariffs are those the panel has: he may add any of them to a list. What he may not
// choose is an *EditError; ErrExclusive, ErrDevModeOff and an *spec.InstallError are what no choice
// changes.
func (t *GrantTerms) Edit(e GrantEdit, tariffs []int64) (EditedGrant, error) {
	after, err := t.lay(e)
	if err != nil {
		return EditedGrant{}, err
	}
	given, err := t.given(after, tariffs)
	if err != nil {
		return EditedGrant{}, err
	}
	out := EditedGrant{Change: t.change(after, e)}
	if len(given) == 0 && after.ContactsWindowDays <= t.held.ContactsWindowDays {
		return out, nil
	}
	out.Widens = true
	inMode, err := t.inMode(given)
	if err != nil {
		return EditedGrant{}, err
	}
	if inMode {
		out.Change.DevUntil = t.offers.devUntil
	}
	out.Danger, err = t.raiseDanger(after, given, inMode)
	return out, err
}

// lay puts the edit over what the grant holds.
func (t *GrantTerms) lay(e GrantEdit) (spec.Grant, error) {
	permissions := slices.Clone(t.held.Permissions)
	for _, scope := range e.Take {
		i := slices.IndexFunc(permissions, func(p spec.Permission) bool { return p.Scope == scope })
		if i < 0 {
			return spec.Grant{}, refuseEdit(editTake, EditNotOffered, "the grant does not hold %q", scope)
		}
		permissions = slices.Delete(permissions, i, i+1)
	}
	for _, scope := range slices.Sorted(maps.Keys(e.Scopes)) {
		field := editScopes + scope
		if slices.Contains(e.Take, scope) {
			return spec.Grant{}, refuseEdit(field, EditInvalid, "the scope is taken away as well")
		}
		p, err := t.start(field, scope)
		if err != nil {
			return spec.Grant{}, err
		}
		if err := p.lay(field, e.Scopes[scope], t.offers.tier); err != nil {
			return spec.Grant{}, err
		}
		i := slices.IndexFunc(permissions, func(p spec.Permission) bool { return p.Scope == scope })
		if i < 0 {
			permissions = append(permissions, p.Permission)
		} else {
			permissions[i] = p.Permission
		}
	}
	days, err := t.contacts(e.ContactsWindowDays)
	if err != nil {
		return spec.Grant{}, err
	}
	return t.offers.grantOf(permissions, days), nil
}

// contacts is the window of contacts of days, or the grant's for 0: as long as the manifest asks at
// most, or as the grant holds it already.
func (t *GrantTerms) contacts(days int) (int, error) {
	held := t.held.ContactsWindowDays
	switch {
	case days == 0:
		return held, nil
	case days > held && t.refused != nil:
		return 0, t.refused
	case days < 1 || days > max(held, t.ContactsMax()):
		return 0, refuseEdit(editContacts, EditNotOffered, "%d days, the manifest asks %d", days, t.ContactsMax())
	}
	return days, nil
}

// editedScope is a scope at the hands of an edit.
type editedScope struct{ spec.Permission }

// start is the scope as the edit finds it: what the grant holds of it, or what the manifest asks.
func (t *GrantTerms) start(field, scope string) (editedScope, error) {
	p := permissionOf(t.held, scope)
	if p == nil {
		p = t.offers.asked(scope)
	}
	switch {
	case p == nil && t.refused != nil:
		return editedScope{}, t.refused
	case p == nil:
		return editedScope{}, refuseEdit(field, EditNotOffered, "the manifest does not ask it, or a later phase of the panel opens it")
	}
	s := editedScope{*p}
	s.Limits, s.Lists, s.Ranges = maps.Clone(p.Limits), maps.Clone(p.Lists), maps.Clone(p.Ranges)
	return s, nil
}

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
		if !s.hasBudget(name, budgetList) {
			return refuseEdit(field, EditNotOffered, "the scope has no list %q", name)
		}
		s.Lists = setScope(s.Lists, name, sortedOnce(ids))
	}
	for name, bounds := range e.Ranges {
		if !s.hasBudget(name, budgetRange) {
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

// given are the scopes after holds more of than the grant, each checked to be the admin's to give.
func (t *GrantTerms) given(after spec.Grant, tariffs []int64) ([]string, error) {
	var given []string
	for _, p := range after.Permissions {
		held := permissionOf(t.held, p.Scope)
		if held != nil && spec.Narrow(*held, p) == nil {
			continue
		}
		if err := t.mayGive(p, held, tariffs); err != nil {
			return nil, err
		}
		given = append(given, p.Scope)
	}
	return given, nil
}

// mayGive refuses more of a scope than the manifest asks, and what no change of a grant gives.
func (t *GrantTerms) mayGive(p spec.Permission, held *spec.Permission, tariffs []int64) error {
	asked := t.offers.asked(p.Scope)
	switch {
	case t.refused != nil:
		return t.refused
	case asked == nil:
		return refuseEdit(editScopes+p.Scope, EditNotOffered, "the manifest does not ask it")
	case held == nil && spec.Scopes[p.Scope].Exclusive:
		return ErrExclusive
	}
	if err := spec.Narrow(withLists(*asked, held, tariffs), p); err != nil {
		return refuseEdit(editScopes+p.Scope, EditNotOffered, "%v", err)
	}
	if err := spec.Eligible(p, t.offers.tier, true, t.offers.runtime); err != nil {
		return &spec.InstallError{Code: spec.CodeTierDenied, Value: p.Scope, Reason: err.Error()}
	}
	return nil
}

// priceMax bounds a price: the largest whole number every reader of JSON has exactly.
const priceMax = 1<<53 - 1

// priceCurrencies are those the tariffs and the packages of the panel have prices in: rubles, in
// kopecks, and Telegram Stars.
var priceCurrencies = []string{"RUB", "XTR"}

// withLists is asked with the lists and the ranges he may give, which no manifest asks (§4.8): the
// tariffs of the panel and any price in its currencies, and what the grant holds already, a tariff
// the panel no longer has included.
func withLists(asked spec.Permission, held *spec.Permission, tariffs []int64) spec.Permission {
	var was spec.Permission
	if held != nil {
		was = *held
	}
	asked.Lists, asked.Ranges = map[string][]int64{}, map[string][]spec.PriceRange{}
	for _, l := range spec.Scopes[asked.Scope].Limits {
		switch spec.Budgets[l.Name].Kind {
		case budgetList:
			asked.Lists[l.Name] = slices.Concat(tariffs, was.Lists[l.Name])
		case budgetRange:
			var ranges []spec.PriceRange
			for _, currency := range priceCurrencies {
				ranges = append(ranges, spec.PriceRange{Currency: currency, Max: priceMax})
			}
			for _, r := range was.Ranges[l.Name] {
				if !slices.Contains(priceCurrencies, r.Currency) {
					ranges = append(ranges, r)
				}
			}
			asked.Ranges[l.Name] = ranges
		}
	}
	return asked
}

// inMode says whether the grant is of the developer mode once it holds given (§2.8): one that is
// already takes the mode of the admin who adds to it, as he becomes its owner, and so does a scope
// local has in the mode alone. ErrDevModeOff while his mode is off.
func (t *GrantTerms) inMode(given []string) (bool, error) {
	o := t.offers
	inMode := !o.grant.DevUntil.IsZero() || slices.ContainsFunc(given, func(scope string) bool {
		return spec.Eligible(spec.Permission{Scope: scope}, o.tier, false, o.runtime) != nil
	})
	if inMode && o.devUntil.IsZero() {
		return false, ErrDevModeOff
	}
	return inMode, nil
}

// raiseDanger is the level of what after gives beyond the grant: the scopes of given, those that
// count as wider beside them (K2), and those that go by a longer window of contacts. What the edit
// takes away is taken first, so less of a scope is no reason to confirm its level.
func (t *GrantTerms) raiseDanger(after spec.Grant, given []string, inMode bool) (spec.Danger, error) {
	o := t.offers
	var kept []spec.Permission
	for _, p := range after.Permissions {
		if held := permissionOf(t.held, p.Scope); slices.Contains(given, p.Scope) {
			if held == nil {
				continue
			}
			p = *held
		}
		kept = append(kept, p)
	}
	was, err := spec.Assess(o.grantOf(kept, min(t.held.ContactsWindowDays, after.ContactsWindowDays)), o.tier, !o.grant.DevUntil.IsZero())
	var now spec.Assessment
	if err == nil {
		now, err = spec.Assess(after, o.tier, inMode)
	}
	if err != nil {
		return 0, &spec.InstallError{Code: spec.CodeTierDenied, Reason: err.Error()}
	}
	danger := max(spec.RaiseDanger(was, now), spec.DangerLow)
	if after.ContactsWindowDays > t.held.ContactsWindowDays {
		for _, p := range now.Permissions {
			if p.Objects == spec.SelectorContacts {
				danger = max(danger, p.Danger)
			}
		}
	}
	return danger, nil
}

// change is the change of the grant in force that makes it after. The scopes the edit does not name
// stay as the grant keeps them, to the letter: an approved update narrows along by that form
// (Narrowed).
func (t *GrantTerms) change(after spec.Grant, e GrantEdit) Change {
	g := t.offers.grant.withOwnScopes()
	for _, scope := range e.Take {
		g.dropScope(scope)
	}
	for scope := range e.Scopes {
		g.setPermission(*permissionOf(after, scope))
	}
	c := Change{BaseRev: g.Rev, Permissions: g.Permissions, Allowlists: g.Allowlists, Ranges: g.Ranges, Segments: g.Segments,
		Events: t.events(after), Told: t.told(after)}
	if after.ContactsWindowDays != t.held.ContactsWindowDays {
		c.ContactsWindowDays = after.ContactsWindowDays
	}
	return c
}

// setPermission makes p the scope of g, with its budgets and segment.
func (g *GrantRecord) setPermission(p spec.Permission) {
	g.dropScope(p.Scope)
	g.Permissions = setScope(g.Permissions, p.Scope, permissionRecord(p))
	if len(p.Lists) > 0 {
		g.Allowlists = setScope(g.Allowlists, p.Scope, p.Lists)
	}
	if len(p.Ranges) > 0 {
		ranges := make(map[string]PriceRanges, len(p.Ranges))
		for budget, bounds := range p.Ranges {
			ranges[budget] = PriceRanges{}
			for _, r := range bounds {
				ranges[budget][r.Currency] = PriceBounds{Min: r.Min, Max: r.Max}
			}
		}
		g.Ranges = setScope(g.Ranges, p.Scope, ranges)
	}
	if p.Objects == spec.SelectorSegment {
		g.Segments = setScope(g.Segments, p.Scope, Segment(p.Segment))
	}
}

// events are the types of events the installation gets under after (§7.1): of those it gets now the
// ones a scope still reads, and those of the subscription that a scope given now reads.
func (t *GrantTerms) events(after spec.Grant) []string {
	events := []string{} // never nil, which would keep them all
	for _, event := range sortedOnce(slices.Concat(t.offers.grant.Events, t.offers.checked.Events)) {
		scope := spec.EventScope(event)
		has := slices.Contains(t.offers.grant.Events, event)
		if permissionOf(after, scope) != nil && (has || permissionOf(t.held, scope) == nil) || has && scope == "" {
			events = append(events, event)
		}
	}
	return events
}

// told are the changes from the grant to after. What the manifest contributes with a scope comes and
// goes with it, and is not told apart.
func (t *GrantTerms) told(after spec.Grant) []string {
	after.Contributes = t.held.Contributes
	d := spec.Diff(t.held, after, t.offers.tier)
	var told []string
	for _, entry := range slices.Concat(d.Added, d.Widened, d.Removed, d.Narrowed) {
		told = append(told, entry.String())
	}
	return told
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
