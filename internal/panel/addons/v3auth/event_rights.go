package v3auth

import (
	"maps"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// EventRight is how a grant gives the events of one group (§7.1): the types its installation
// subscribes to, the subscribers whose events pass and the classes of fields above the group's own.
type EventRight struct {
	Types   []string             `json:"types"`
	Objects []addonauth.Selector `json:"objects"`
	// ContactsDays is the window of the selector contacts and Segment the predicate of segment, each
	// with its selector alone.
	ContactsDays int                    `json:"contacts_days,omitempty"`
	Segment      Segment                `json:"segment,omitzero"`
	Fields       []addonauth.FieldClass `json:"fields,omitempty"`
}

// EventRights are what a grant gives of the feed, by the scope that reads each group, and by that of
// the notices when it gives the bot's holder those.
type EventRights map[string]EventRight

// EventRights are what g gives of the feed.
func (g GrantRecord) EventRights() EventRights {
	return eventRights(g.Events, g.Permissions, g.Segments, g.ContactsWindowDays)
}

func eventRights(subscribed []string, grant addonauth.Grant, segments map[string]Segment, contactsDays int) EventRights {
	rights := EventRights{}
	for scope, types := range SubscribedEvents(subscribed, grant) {
		p := grant[scope]
		right := EventRight{Types: types, Objects: p.Objects, Fields: p.Fields}
		if slices.Contains(p.Objects, addonauth.SelectorContacts) {
			right.ContactsDays = contactsDays
		}
		if slices.Contains(p.Objects, addonauth.SelectorSegment) {
			right.Segment = segments[scope]
		}
		rights[scope] = right
	}
	if GivesNotices(grant) {
		rights[scopeBotNotices] = EventRight{}
	}
	return rights
}

// GiveNotices: r gives the notices of the bot's holder beside its events.
func (r EventRights) GiveNotices() bool {
	_, given := r[scopeBotNotices]
	return given
}

// Wider: r gives an event, or a field of one, that before did not.
func (r EventRights) Wider(before EventRights) bool {
	for scope, right := range r {
		if was, held := before[scope]; !held || !was.covers(scope, right) {
			return true
		}
	}
	return false
}

// both is what r and o both give. Of two selectors neither of which covers the other it is nothing:
// that loses the events of the few subscribers in both, and never gives one that only one of them
// does.
func (r EventRights) both(o EventRights) EventRights {
	out := EventRights{}
	for scope, right := range r {
		if other, held := o[scope]; held {
			out[scope] = right.both(scope, other)
		}
	}
	return out
}

// covers: r gives all that o does.
func (r EventRight) covers(scope string, o EventRight) bool {
	return within(o.Types, r.Types) && within(o.Fields, r.Fields) &&
		!slices.ContainsFunc(o.Objects, func(s addonauth.Selector) bool { return !r.opens(scope, o, s) })
}

func (r EventRight) both(scope string, o EventRight) EventRight {
	out := EventRight{Types: common(r.Types, o.Types), Fields: common(r.Fields, o.Fields)}
	for _, pair := range [][2]EventRight{{r, o}, {o, r}} {
		narrow, wide := pair[0], pair[1]
		for _, s := range narrow.Objects {
			if slices.Contains(out.Objects, s) || !wide.opens(scope, narrow, s) {
				continue
			}
			out.Objects = append(out.Objects, s)
			switch s {
			case addonauth.SelectorContacts:
				out.ContactsDays = narrow.ContactsDays
			case addonauth.SelectorSegment:
				out.Segment = narrow.Segment
			}
		}
	}
	return out
}

// opens: r opens every subscriber that o opens by its selector s. Which selector covers which, and
// one predicate another, is spec.Narrow's to say, as for every change of a grant. An empty predicate
// opens nothing here (§4.1), where the order of addons/spec takes it for the widest.
func (r EventRight) opens(scope string, o EventRight, s addonauth.Selector) bool {
	return slices.ContainsFunc(r.Objects, func(own addonauth.Selector) bool {
		switch {
		case own == addonauth.SelectorSegment && r.Segment.Empty():
			return false
		case own == addonauth.SelectorContacts && s == own && o.ContactsDays > r.ContactsDays:
			return false
		}
		return spec.Narrow(r.by(scope, own), o.by(scope, s)) == nil
	})
}

// by is r by its selector s alone, as addons/spec reads a permission: who, and nothing of the rest.
func (r EventRight) by(scope string, s addonauth.Selector) spec.Permission {
	p := spec.Permission{Scope: scope, Objects: spec.Selector(s)}
	if s == addonauth.SelectorSegment {
		p.Segment = spec.Segment(r.Segment)
	}
	return p
}

// within: b has every value of a.
func within[T comparable](a, b []T) bool {
	return !slices.ContainsFunc(a, func(v T) bool { return !slices.Contains(b, v) })
}

// common are the values of a that b has too.
func common[T comparable](a, b []T) []T {
	return slices.DeleteFunc(slices.Clone(a), func(v T) bool { return !slices.Contains(b, v) })
}

// BoundBy is p for events that earlier bounds beside its grant (EventBatch.Earlier): of the feed it
// has what its grant and each of earlier gives, and it has no other permission. A principal has one
// window of contacts, so groups of different ones go by the shortest. Without earlier it is p.
func (p Principal) BoundBy(earlier []EventRights) Principal {
	if len(earlier) == 0 {
		return p
	}
	rights := eventRights(p.Events, p.Grant, p.Segments, int(p.ContactsWindow/(24*time.Hour)))
	for _, e := range earlier {
		rights = rights.both(e)
	}
	p.Events, p.Grant, p.Segments, p.ContactsWindow = nil, addonauth.Grant{}, map[string]Segment{}, 0
	var windows []int
	for _, scope := range slices.Sorted(maps.Keys(rights)) {
		r := rights[scope]
		p.Events = append(p.Events, r.Types...)
		p.Grant[scope], p.Segments[scope] = addonauth.Permission{Objects: r.Objects, Fields: r.Fields}, r.Segment
		if slices.Contains(r.Objects, addonauth.SelectorContacts) {
			windows = append(windows, r.ContactsDays)
		}
	}
	if len(windows) > 0 {
		p.ContactsWindow = time.Duration(slices.Min(windows)) * 24 * time.Hour
	}
	return p
}
