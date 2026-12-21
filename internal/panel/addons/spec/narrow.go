package spec

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// coveredBy are the selectors that cover a selector besides itself (§4.1). all covers every
// one; the rest cover none of each other. Contacts do not cover the subject: a notice of the
// subscriber's own act and the admin's open slot put an account in the subject without making
// it a contact (§4.7, §7.5), so a payer who wrote to the addon beyond the contacts window is
// the subject for ten minutes after paying. A contact need not be own, an own subscription
// need not talk to the addon, a subject need not be in a segment, and the object of an event
// is anyone's.
var coveredBy = map[Selector][]Selector{
	SelectorSubject:  {SelectorAll},
	SelectorContacts: {SelectorAll},
	SelectorOwn:      {SelectorAll},
	SelectorSegment:  {SelectorAll},
	SelectorEvent:    {SelectorAll},
}

// Narrow says whether chosen is asked or narrower, nil when so, and what widens otherwise
// (§4.8, §4.9): the same scope, a selector asked covers with a segment never empty (Р7), and no
// field class, ref, limit, list value or price range beyond asked's.
//
// asked carries a number for every limit chosen sets: the manifest's through WithDefaults at
// consent, the grant's on a change. Lists and ranges are bounded by asked's too. The manifest
// asks none, so at consent their ceiling is what the window offers: the panel's tariffs, any
// bounds in a currency it sells in.
func Narrow(asked, chosen Permission) error {
	if chosen.Scope != asked.Scope {
		return fmt.Errorf("scope %s is not %s", chosen.Scope, asked.Scope)
	}
	scope, ok := Scopes[asked.Scope]
	if !ok {
		return fmt.Errorf("unknown scope %q", asked.Scope)
	}
	for _, err := range []error{
		narrowObjects(scope, asked, chosen),
		narrowValues("field class", asked.Fields, chosen.Fields),
		narrowRefs(asked.Refs, chosen.Refs),
		narrowLimits(asked.Limits, chosen.Limits),
		narrowLists(asked.Lists, chosen.Lists),
		narrowRanges(asked.Ranges, chosen.Ranges),
	} {
		if err != nil {
			return fmt.Errorf("%s: %w", asked.Scope, err)
		}
	}
	return nil
}

// NarrowGrant says whether chosen is asked or narrower: every permission narrows the one of
// its scope asked, none is new or twice, the contacts window is no larger, and nothing else of
// the grant widens: no host, secret, contribution, runtime or publisher the manifest does not
// have. A scope left out narrows; whether the admin may leave it out is the window's to say,
// as consent lets the admin deny only an optional one (§4.8, §4.9).
//
// asked carries the final numbers, as Narrow's does: at consent the manifest's permissions
// through WithDefaults, on a change the grant as it is. Unlike Diff, which compares what two
// manifests ask, NarrowGrant fills in no default: a limit a grant leaves out allows nothing,
// and a default would open it again without a password (Р10).
func NarrowGrant(asked, chosen Grant) error {
	if w := chosen.ContactsWindowDays; w < min(1, asked.ContactsWindowDays) {
		return fmt.Errorf("contacts window of %d days is below 1", w)
	}
	var d GrantDiff
	d.grantAxes(asked, chosen)
	if d.Widens() {
		return fmt.Errorf("%s is not asked", append(d.Added, d.Widened...)[0])
	}
	seen := map[string]bool{}
	for _, p := range chosen.Permissions {
		if seen[p.Scope] {
			return fmt.Errorf("%s: the scope repeats", p.Scope)
		}
		seen[p.Scope] = true
		i := slices.IndexFunc(asked.Permissions, func(a Permission) bool { return a.Scope == p.Scope })
		if i < 0 {
			return fmt.Errorf("%s is not asked", p.Scope)
		}
		if err := Narrow(asked.Permissions[i], p); err != nil {
			return err
		}
	}
	return nil
}

// narrowObjects compares the selectors, each its scope's default when the permission names
// none, and a segment by its predicate.
func narrowObjects(scope Scope, asked, chosen Permission) error {
	have, ceiling := objectsOf(scope, chosen), objectsOf(scope, asked)
	switch {
	case have != "" && !slices.Contains(scope.Objects, have):
		return fmt.Errorf("selector %q is not allowed", have)
	case have != SelectorSegment && !chosen.Segment.Empty():
		return fmt.Errorf("a segment predicate with objects %s", have)
	case have == SelectorSegment && chosen.Segment.Empty():
		return errors.New("the segment predicate is empty")
	case have != ceiling && !slices.Contains(coveredBy[have], ceiling):
		return fmt.Errorf("objects %s reach beyond %s", have, ceiling)
	case have == SelectorSegment && ceiling == SelectorSegment && !chosen.Segment.within(asked.Segment):
		return errors.New("the segment reaches beyond the one asked")
	}
	return nil
}

// narrowValues refuses a value of chosen that asked does not have.
func narrowValues[T comparable](what string, asked, chosen []T) error {
	if v, out := missing(chosen, asked); out {
		return fmt.Errorf("%s %v is not asked", what, v)
	}
	return nil
}

// narrowRefs keeps at least one ref of events.x:read: without one it reads nothing, and the
// admin removes the scope instead.
func narrowRefs(asked, chosen []string) error {
	if len(asked) > 0 && len(chosen) == 0 {
		return errors.New("no refs left")
	}
	return narrowValues("ref", asked, chosen)
}

// narrowLimits holds every number of chosen within 0..asked's; a limit chosen leaves out
// closes what it bounds, which narrows.
func narrowLimits(asked, chosen map[string]int64) error {
	for _, name := range slices.Sorted(maps.Keys(chosen)) {
		n := chosen[name]
		ceiling, ok := asked[name]
		switch {
		case n < 0:
			return fmt.Errorf("%s = %d is negative", name, n)
		case !ok:
			return fmt.Errorf("%s has no number asked", name)
		case n > ceiling:
			return fmt.Errorf("%s = %d is above %d", name, n, ceiling)
		}
	}
	return nil
}

func narrowLists(asked, chosen map[string][]int64) error {
	for _, name := range slices.Sorted(maps.Keys(chosen)) {
		if err := narrowValues(name+":", asked[name], chosen[name]); err != nil {
			return err
		}
	}
	return nil
}

func narrowRanges(asked, chosen map[string][]PriceRange) error {
	for _, name := range slices.Sorted(maps.Keys(chosen)) {
		if err := narrowRange(asked[name], chosen[name]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

// narrowRange holds each currency's range of chosen inside asked's range of that currency;
// a currency chosen leaves out has no price the addon may set, which narrows.
func narrowRange(asked, chosen []PriceRange) error {
	for i, r := range chosen {
		if slices.ContainsFunc(chosen[:i], func(o PriceRange) bool { return o.Currency == r.Currency }) {
			return fmt.Errorf("%s twice", r.Currency)
		}
		if r.Min < 0 || r.Min > r.Max {
			return fmt.Errorf("%s %d–%d is not a range", r.Currency, r.Min, r.Max)
		}
		j := slices.IndexFunc(asked, func(a PriceRange) bool { return a.Currency == r.Currency })
		if j < 0 {
			return fmt.Errorf("%s is not asked", r.Currency)
		}
		if r.Min < asked[j].Min || r.Max > asked[j].Max {
			return fmt.Errorf("%s %d–%d is outside %d–%d", r.Currency, r.Min, r.Max, asked[j].Min, asked[j].Max)
		}
	}
	return nil
}
