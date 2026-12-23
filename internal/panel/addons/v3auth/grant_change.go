package v3auth

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
)

// Narrowed are the grants of both slots once the admin narrowed the grant of the build that
// runs (current) to c (§4.9). An approved update in next narrows with it, as it is to take over
// (§11.5): a scope taken away leaves both slots, a narrowed scope narrows in next too when the
// update holds it as current did, and a shorter window of contacts bounds next's. With a scope
// taken away go those of either slot that do nothing without it, bot:notices with bot:holder. A
// scope the update holds otherwise is refused (ErrSlotsDiffer), and so is a change that adds a
// scope or an event type, lengthens the window or developer mode (ErrWidens): no narrowing ever
// widens either slot. The arguments stay as they were.
func Narrowed(current GrantRecord, next *GrantRecord, c Change) (GrantRecord, *GrantRecord, error) {
	if err := checkSegments(c.Segments); err != nil {
		return GrantRecord{}, nil, err
	}
	if widens(current, c) {
		return GrantRecord{}, nil, ErrWidens
	}
	narrowed := current.changed(c).withoutUnmet()
	if next == nil {
		return narrowed, nil, nil
	}
	carried, err := carryNarrowing(current, narrowed, *next)
	if err != nil {
		return GrantRecord{}, nil, err
	}
	return narrowed, &carried, nil
}

// widens: c gives what current does not hold, a scope or an event type, a longer window of
// contacts, or developer mode longer or where it was approved outside of it. Whether a scope it
// holds narrows, the caller decides by the rules of addons/spec.
func widens(current GrantRecord, c Change) bool {
	for scope := range c.Permissions {
		if _, held := current.Permissions[scope]; !held {
			return true
		}
	}
	for _, event := range c.Events {
		if !slices.Contains(current.Events, event) {
			return true
		}
	}
	devLonger := !c.DevUntil.IsZero() && (current.DevUntil.IsZero() || c.DevUntil.After(current.DevUntil))
	return c.ContactsWindowDays > current.ContactsWindowDays || devLonger
}

// Raised is the grant of current once the admin raised it to c within what its manifest asks
// (§4.8). An approved update keeps the consent it was approved with: the admin raises it
// once it runs. A scope without the one it needs is refused (ErrNeedsScope): he would give nothing.
func Raised(current GrantRecord, c Change) (GrantRecord, error) {
	if err := checkSegments(c.Segments); err != nil {
		return GrantRecord{}, err
	}
	raised := current.changed(c)
	if err := raised.checkNeeds(); err != nil {
		return GrantRecord{}, err
	}
	return raised, nil
}

// changed is g with c's scopes. A scope g held that c leaves out joins the optional scopes the
// admin did not give, and a scope c gives back leaves them: the handshake tells the addon
// (§12.2).
func (g GrantRecord) changed(c Change) GrantRecord {
	out := g
	out.Permissions, out.Allowlists, out.Ranges, out.Segments = c.Permissions, c.Allowlists, c.Ranges, c.Segments
	if c.ContactsWindowDays != 0 {
		out.ContactsWindowDays = c.ContactsWindowDays
	}
	if c.Events != nil {
		out.Events = c.Events
	}
	if c.ConsentSHA256 != "" {
		out.ConsentSHA256 = c.ConsentSHA256
	}
	if !c.DevUntil.IsZero() {
		out.DevUntil = c.DevUntil
	}
	denied := slices.Clone(g.DeniedOptional)
	for scope := range g.Permissions {
		if _, kept := c.Permissions[scope]; !kept {
			denied = append(denied, scope)
		}
	}
	out.DeniedOptional = sortedSet(slices.DeleteFunc(denied, func(scope string) bool {
		_, granted := c.Permissions[scope]
		return granted
	}))
	return out
}

// carryNarrowing is next once current narrowed from was to now.
func carryNarrowing(was, now, next GrantRecord) (GrantRecord, error) {
	out := next.withOwnScopes()
	var dropped []string
	for _, scope := range slices.Sorted(maps.Keys(was.Permissions)) {
		if _, kept := now.Permissions[scope]; !kept {
			if _, held := next.Permissions[scope]; held {
				dropped = append(dropped, scope)
			}
			out.dropScope(scope)
			continue
		}
		if _, held := next.Permissions[scope]; !held || sameScope(was, now, scope) {
			continue
		}
		if !sameScope(was, next, scope) {
			return GrantRecord{}, ErrSlotsDiffer
		}
		out.takeScope(now, scope)
	}
	if now.ContactsWindowDays < was.ContactsWindowDays {
		out.ContactsWindowDays = min(next.ContactsWindowDays, now.ContactsWindowDays)
	}
	out.Events = slices.DeleteFunc(slices.Clone(next.Events), func(event string) bool {
		return slices.Contains(was.Events, event) && !slices.Contains(now.Events, event)
	})
	out.DeniedOptional = sortedSet(append(slices.Clone(next.DeniedOptional), dropped...))
	return out.withoutUnmet(), nil
}

// withoutUnmet is g less the scopes that do nothing without another one it does not hold
// (spec.MissingScope), which join the optional ones the admin did not give.
func (g GrantRecord) withoutUnmet() GrantRecord {
	out := g.withOwnScopes()
	denied := slices.Clone(g.DeniedOptional)
	for scope := range g.Permissions {
		if spec.MissingScope(scope, g.holds) != "" {
			out.dropScope(scope)
			denied = append(denied, scope)
		}
	}
	out.DeniedOptional = sortedSet(denied)
	return out
}

// withOwnScopes is g with maps of its scopes of its own, which the carry may change.
func (g GrantRecord) withOwnScopes() GrantRecord {
	g.Permissions = maps.Clone(g.Permissions)
	g.Allowlists = maps.Clone(g.Allowlists)
	g.Ranges = maps.Clone(g.Ranges)
	g.Segments = maps.Clone(g.Segments)
	return g
}

// dropScope takes scope out of g, with its budgets and segment.
func (g *GrantRecord) dropScope(scope string) {
	delete(g.Permissions, scope)
	delete(g.Allowlists, scope)
	delete(g.Ranges, scope)
	delete(g.Segments, scope)
}

// takeScope makes scope of g the one of from, with its budgets and segment.
func (g *GrantRecord) takeScope(from GrantRecord, scope string) {
	g.dropScope(scope)
	g.Permissions[scope] = from.Permissions[scope]
	if lists, ok := from.Allowlists[scope]; ok {
		g.Allowlists = setScope(g.Allowlists, scope, lists)
	}
	if ranges, ok := from.Ranges[scope]; ok {
		g.Ranges = setScope(g.Ranges, scope, ranges)
	}
	if seg, ok := from.Segments[scope]; ok {
		g.Segments = setScope(g.Segments, scope, seg)
	}
}

// setScope is m with v under scope, made when m is nil.
func setScope[V any](m map[string]V, scope string, v V) map[string]V {
	if m == nil {
		m = map[string]V{}
	}
	m[scope] = v
	return m
}

// scopeForm is all a grant says of a scope: what decides a call and its budgets and segment.
// A list left empty and one left out are the same form.
type scopeForm struct {
	Objects []addonauth.Selector   `json:"objects,omitempty"`
	Fields  []addonauth.FieldClass `json:"fields,omitempty"`
	Limits  map[string]int64       `json:"limits,omitempty"`
	Lists   map[string][]int64     `json:"lists,omitempty"`
	Ranges  map[string]PriceRanges `json:"ranges,omitempty"`
	Segment *Segment               `json:"segment,omitempty"`
}

// sameScope: a and b hold scope in the same form. Lists in another order are another form,
// which only refuses a narrowing that could have gone through.
func sameScope(a, b GrantRecord, scope string) bool {
	return bytes.Equal(formOf(a, scope), formOf(b, scope))
}

func formOf(g GrantRecord, scope string) []byte {
	p := g.Permissions[scope]
	form := scopeForm{Objects: p.Objects, Fields: p.Fields, Limits: p.Limits, Lists: g.Allowlists[scope], Ranges: g.Ranges[scope]}
	if seg, ok := g.Segments[scope]; ok {
		form.Segment = &seg
	}
	// Maps, slices and numbers: nothing of it fails to encode.
	b, _ := json.Marshal(form)
	return b
}

// sortedSet is s sorted without repeats.
func sortedSet(s []string) []string {
	slices.Sort(s)
	return slices.Compact(s)
}
