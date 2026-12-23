package v3auth

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

const (
	paymentsScope = "events.payments:read"
	usersScope    = "events.users:read"
)

// eventsOf is a grant that gives the payments of the feed by p.
func eventsOf(p addonauth.Permission, types ...string) GrantRecord {
	if types == nil {
		types = []string{"payment.paid"}
	}
	return GrantRecord{Events: types, Permissions: addonauth.Grant{paymentsScope: p}, ContactsWindowDays: 30}
}

func by(selectors ...addonauth.Selector) addonauth.Permission {
	return addonauth.Permission{Objects: selectors}
}

// inSegment is a grant that gives the payments of the subscribers in seg.
func inSegment(seg Segment) GrantRecord {
	g := eventsOf(by(addonauth.SelectorSegment))
	g.Segments = map[string]Segment{paymentsScope: seg}
	return g
}

// contactsFor is a grant that gives the payments of the contacts of days.
func contactsFor(days int) GrantRecord {
	g := eventsOf(by(addonauth.SelectorContacts))
	g.ContactsWindowDays = days
	return g
}

// A grant is wider than the one before when it gives an event, or a field of one, that the other did
// not, and what both give is never more than either.
func TestEventRightsOfAChange(t *testing.T) {
	all, contacts, own := by(addonauth.SelectorAll), by(addonauth.SelectorContacts), by(addonauth.SelectorOwn)
	withPii := func(p addonauth.Permission) addonauth.Permission {
		p.Fields = []addonauth.FieldClass{addonauth.ClassPII}
		return p
	}
	withUsers := eventsOf(all, "payment.paid", "user.created")
	withUsers.Permissions[usersScope] = own
	month, twoTariffs := inSegment(Segment{Tariffs: []int64{3}}), inSegment(Segment{Tariffs: []int64{3, 4}})
	limited := eventsOf(own)
	limited.Permissions[paymentsScope] = addonauth.Permission{Objects: own.Objects, Limits: map[string]int64{"rps": 9}}
	for _, c := range []struct {
		name        string
		before, now GrantRecord
		wider       bool
		// both is what an event of before the change goes by.
		both EventRights
	}{
		{"nothing", eventsOf(contacts), eventsOf(contacts), false, eventsOf(contacts).EventRights()},
		{"numbers alone", eventsOf(own), limited, false, eventsOf(own).EventRights()},
		{"all for contacts", eventsOf(contacts), eventsOf(all), true, eventsOf(contacts).EventRights()},
		{"contacts for all", eventsOf(all), eventsOf(contacts), false, eventsOf(contacts).EventRights()},
		{"own for contacts, neither in the other", eventsOf(contacts), eventsOf(own), true, EventRights{paymentsScope: {Types: []string{"payment.paid"}}}},
		{"own beside contacts", eventsOf(contacts), eventsOf(by(addonauth.SelectorContacts, addonauth.SelectorOwn)), true, eventsOf(contacts).EventRights()},
		{"own of the two", eventsOf(by(addonauth.SelectorContacts, addonauth.SelectorOwn)), eventsOf(own), false, eventsOf(own).EventRights()},
		{"the first selector", eventsOf(by()), eventsOf(own), true, EventRights{paymentsScope: {Types: []string{"payment.paid"}}}},
		{"a longer window", contactsFor(7), contactsFor(30), true, contactsFor(7).EventRights()},
		{"a shorter window", contactsFor(30), contactsFor(7), false, contactsFor(7).EventRights()},
		{"a longer window beside all", contactsFor(7), func() GrantRecord {
			g := eventsOf(all)
			g.ContactsWindowDays = 90
			return g
		}(), true, contactsFor(7).EventRights()},
		{"one tariff more", month, twoTariffs, true, month.EventRights()},
		{"one tariff less", twoTariffs, month, false, month.EventRights()},
		{"another tariff", month, inSegment(Segment{Tariffs: []int64{4}}), true, EventRights{paymentsScope: {Types: []string{"payment.paid"}}}},
		{"one more condition", month, inSegment(Segment{Tariffs: []int64{3}, States: []string{"active"}}), false,
			inSegment(Segment{Tariffs: []int64{3}, States: []string{"active"}}).EventRights()},
		{"all for a segment", month, eventsOf(all), true, month.EventRights()},
		{"a predicate for an empty one, which opens nothing", inSegment(Segment{Tariffs: []int64{}}), month, true,
			EventRights{paymentsScope: {Types: []string{"payment.paid"}}}},
		{"a predicate for none", eventsOf(by(addonauth.SelectorSegment)), month, true, EventRights{paymentsScope: {Types: []string{"payment.paid"}}}},
		{"the class pii", eventsOf(contacts), eventsOf(withPii(contacts)), true, eventsOf(contacts).EventRights()},
		{"pii taken away", eventsOf(withPii(contacts)), eventsOf(contacts), false, eventsOf(contacts).EventRights()},
		{"all without pii for contacts with it", eventsOf(withPii(contacts)), eventsOf(all), true, eventsOf(contacts).EventRights()},
		{"a type more", eventsOf(all), eventsOf(all, "payment.paid", "payment.refunded"), true, eventsOf(all).EventRights()},
		{"a type less", eventsOf(all, "payment.paid", "payment.refunded"), eventsOf(all), false, eventsOf(all).EventRights()},
		{"a group more", eventsOf(all), withUsers, true, eventsOf(all).EventRights()},
		{"a group less", withUsers, eventsOf(all), false, eventsOf(all).EventRights()},
		{"a scope without its types", eventsOf(all), func() GrantRecord {
			g := eventsOf(all)
			g.Permissions[usersScope] = all
			return g
		}(), false, eventsOf(all).EventRights()},
		{"a type without its scope", eventsOf(all), eventsOf(all, "payment.paid", "user.created"), false, eventsOf(all).EventRights()},
		{"the first group", GrantRecord{Events: []string{"payment.paid"}}, eventsOf(own), true, EventRights{}},
	} {
		before, now := c.before.EventRights(), c.now.EventRights()
		if got := now.Wider(before); got != c.wider {
			t.Errorf("%s: wider: %v", c.name, got)
		}
		for order, both := range map[string]EventRights{"now with before": now.both(before), "before with now": before.both(now)} {
			if !sameRights(both, c.both) {
				t.Errorf("%s: %s give %+v, want %+v", c.name, order, both, c.both)
			}
			if both.Wider(before) || both.Wider(now) {
				t.Errorf("%s: what %s give is more than one of them: %+v", c.name, order, both)
			}
		}
	}
}

// sameRights compares rights with no difference between an empty list and none.
func sameRights(a, b EventRights) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var p, q EventRights
	_ = json.Unmarshal(x, &p)
	_ = json.Unmarshal(y, &q)
	for _, rights := range []EventRights{p, q} {
		for scope, r := range rights {
			if len(r.Objects) == 0 {
				r.Objects = nil
			}
			rights[scope] = r
		}
	}
	return reflect.DeepEqual(p, q)
}

// The rights a cursor keeps are read back as they were written (addon_event_cursors.earlier).
func TestEventRightsAsTheCursorKeepsThem(t *testing.T) {
	g := eventsOf(addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts, addonauth.SelectorSegment}, Fields: []addonauth.FieldClass{addonauth.ClassPII}},
		"payment.paid", "user.created", "node.down")
	g.Segments = map[string]Segment{paymentsScope: {Tags: []string{"vip"}}}
	g.Permissions["events.nodes:read"] = by(addonauth.SelectorAll)
	raw, err := json.Marshal(g.EventRights())
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"events.nodes:read":{"types":["node.down"],"objects":["all"]},` +
		`"events.payments:read":{"types":["payment.paid"],"objects":["contacts","segment"],"contacts_days":30,"segment":{"tags":["vip"]},"fields":["pii"]}}`
	if string(raw) != want {
		t.Errorf("kept as %s", raw)
	}
	var read EventRights
	if err := json.Unmarshal([]byte(want), &read); err != nil || !reflect.DeepEqual(read, g.EventRights()) {
		t.Errorf("read as %+v, %v", read, err)
	}
}

// Rights of before bound the principal of now in what it gets of the feed, each of them, and leave it
// the installation it is; without any it stays as it is.
func TestPrincipalBoundBy(t *testing.T) {
	const days = 24 * time.Hour
	now := Principal{IID: "subs", Events: []string{"payment.paid", "user.created", "payment.refunded"}, ContactsWindow: 90 * days,
		Grant: addonauth.Grant{
			paymentsScope: {Objects: []addonauth.Selector{addonauth.SelectorAll}, Fields: []addonauth.FieldClass{addonauth.ClassPII}},
			usersScope:    by(addonauth.SelectorContacts), "users:read": by(addonauth.SelectorAll)}}
	if got := now.BoundBy(nil); !reflect.DeepEqual(got, now) {
		t.Errorf("with nothing to bound it the principal is %+v", got)
	}
	vip := Segment{Tags: []string{"vip"}}
	segment := inSegment(vip)
	segment.Events = append(segment.Events, "user.created")
	segment.Permissions[usersScope], segment.ContactsWindowDays = by(addonauth.SelectorContacts), 45
	got := now.BoundBy([]EventRights{segment.EventRights()})
	want := Principal{IID: "subs", Events: []string{"payment.paid", "user.created"}, ContactsWindow: 45 * days,
		Grant:    addonauth.Grant{paymentsScope: by(addonauth.SelectorSegment), usersScope: by(addonauth.SelectorContacts)},
		Segments: map[string]Segment{paymentsScope: vip, usersScope: {}}}
	if !reflect.DeepEqual(rightsAndRest(got), rightsAndRest(want)) {
		t.Errorf("bound by the segment: %+v, want %+v", got, want)
	}
	narrower := inSegment(Segment{Tags: []string{"vip"}, States: []string{"active"}})
	got = now.BoundBy([]EventRights{segment.EventRights(), narrower.EventRights()})
	want = Principal{IID: "subs", Events: []string{"payment.paid"},
		Grant:    addonauth.Grant{paymentsScope: by(addonauth.SelectorSegment)},
		Segments: map[string]Segment{paymentsScope: narrower.Segments[paymentsScope]}}
	if !reflect.DeepEqual(rightsAndRest(got), rightsAndRest(want)) {
		t.Errorf("bound by both: %+v, want %+v", got, want)
	}
	// Two groups by contacts of windows of their own share the shorter one, and a window no group goes
	// by shortens nothing.
	longer := contactsFor(120)
	longer.Events, longer.Permissions[usersScope] = append(longer.Events, "user.created"), by(addonauth.SelectorAll)
	for window, users := range map[time.Duration]addonauth.Selector{90 * days: addonauth.SelectorContacts, 120 * days: addonauth.SelectorAll} {
		p := now
		p.Grant = addonauth.Grant{paymentsScope: by(addonauth.SelectorAll), usersScope: by(users)}
		if got := p.BoundBy([]EventRights{longer.EventRights()}); got.ContactsWindow != window || got.Grant[paymentsScope].Objects[0] != addonauth.SelectorContacts {
			t.Errorf("payments of all for contacts of 120 days, users by %s: %+v; want a window of %v", users, got, window)
		}
	}
	if len(now.Grant) != 3 || len(now.Events) != 3 {
		t.Errorf("the principal bound is another one now: %+v", now)
	}
}

// rightsAndRest is p with its rights to the feed as EventRights.
func rightsAndRest(p Principal) []any {
	rights, _ := json.Marshal(eventRights(p.Events, p.Grant, p.Segments, int(p.ContactsWindow/(24*time.Hour))))
	return []any{p.IID, p.Events, p.ContactsWindow, len(p.Grant), string(rights)}
}
