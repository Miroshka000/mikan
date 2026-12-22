package inbox

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

var filterNow = time.Unix(1_800_000_000, 0)

// rulesOfLists are the panel's own rules of the objects of a list.
func rulesOfLists() ListFilters {
	return v3auth.NewObjectResolver(v3auth.ObjectStores{}, func() time.Time { return filterNow })
}

func objects(selectors ...addonauth.Selector) addonauth.Permission {
	return addonauth.Permission{Objects: selectors}
}

// The types an installation subscribes to pass by the objects of their own group's permission;
// a permission that opens no list opens no event either.
func TestEventFilter(t *testing.T) {
	const payments, users, nodes = "events.payments:read", "events.users:read", "events.nodes:read"
	vip := v3auth.Segment{Tags: []string{"vip"}}
	since := filterNow.Add(-30 * 24 * time.Hour)
	for _, c := range []struct {
		name      string
		principal v3auth.Principal
		want      v3auth.EventFilter
	}{
		{"all", v3auth.Principal{Events: []string{"payment.paid", "node.down"}, Grant: addonauth.Grant{payments: objects(addonauth.SelectorAll), nodes: objects(addonauth.SelectorAll)}},
			v3auth.EventFilter{All: []string{"node.down", "payment.paid"}}},
		{"contacts", v3auth.Principal{Events: []string{"payment.paid"}, ContactsWindow: 30 * 24 * time.Hour, Grant: addonauth.Grant{payments: objects(addonauth.SelectorContacts)}},
			v3auth.EventFilter{Contacts: []string{"payment.paid"}, ContactsSince: since}},
		{"contacts of a window of no days", v3auth.Principal{Events: []string{"payment.paid"}, Grant: addonauth.Grant{payments: objects(addonauth.SelectorContacts)}}, v3auth.EventFilter{}},
		{"own", v3auth.Principal{Events: []string{"payment.paid", "user.created"}, Grant: addonauth.Grant{payments: objects(addonauth.SelectorOwn), users: objects(addonauth.SelectorOwn)}},
			v3auth.EventFilter{Own: []string{"payment.paid", "user.created"}}},
		{"a segment", v3auth.Principal{Events: []string{"user.created"}, Grant: addonauth.Grant{users: objects(addonauth.SelectorSegment)}, Segments: map[string]v3auth.Segment{users: vip}},
			v3auth.EventFilter{Segments: []v3auth.EventSegment{{Types: []string{"user.created"}, Segment: vip}}}},
		{"the segment of another permission", v3auth.Principal{Events: []string{"user.created"}, Grant: addonauth.Grant{users: objects(addonauth.SelectorSegment)},
			Segments: map[string]v3auth.Segment{payments: vip}}, v3auth.EventFilter{}},
		{"an empty segment", v3auth.Principal{Events: []string{"user.created"}, Grant: addonauth.Grant{users: objects(addonauth.SelectorSegment)},
			Segments: map[string]v3auth.Segment{users: {Tariffs: []int64{}}}}, v3auth.EventFilter{}},
		{"two selectors of one permission", v3auth.Principal{Events: []string{"user.created"}, ContactsWindow: 30 * 24 * time.Hour,
			Grant: addonauth.Grant{users: objects(addonauth.SelectorContacts, addonauth.SelectorOwn)}},
			v3auth.EventFilter{Own: []string{"user.created"}, Contacts: []string{"user.created"}, ContactsSince: since}},
		{"each group by its own permission", v3auth.Principal{Events: []string{"user.created", "payment.paid"}, Segments: map[string]v3auth.Segment{users: vip},
			Grant: addonauth.Grant{users: objects(addonauth.SelectorSegment), payments: objects(addonauth.SelectorOwn)}},
			v3auth.EventFilter{Own: []string{"payment.paid"}, Segments: []v3auth.EventSegment{{Types: []string{"user.created"}, Segment: vip}}}},
		{"selectors of a single object", v3auth.Principal{Events: []string{"payment.paid"},
			Grant: addonauth.Grant{payments: objects(addonauth.SelectorSubject, addonauth.SelectorEvent, addonauth.SelectorGranted)}}, v3auth.EventFilter{}},
		{"a permission of no objects", v3auth.Principal{Events: []string{"payment.paid"}, Grant: addonauth.Grant{payments: {}}}, v3auth.EventFilter{}},
		{"a group the grant does not hold", v3auth.Principal{Events: []string{"payment.paid"}, Grant: addonauth.Grant{users: objects(addonauth.SelectorAll)}}, v3auth.EventFilter{}},
		{"a group with nothing subscribed", v3auth.Principal{Grant: addonauth.Grant{payments: objects(addonauth.SelectorAll)}}, v3auth.EventFilter{}},
	} {
		c.principal.IID = testIID
		got, err := eventFilter(context.Background(), rulesOfLists(), c.principal)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
}

// brokenLists fails, as the rules of the lists would when they came to read a store.
type brokenLists struct{ err error }

func (b brokenLists) ListFilter(context.Context, v3auth.Principal, string) (v3auth.ListFilter, error) {
	return v3auth.ListFilter{All: true}, b.err
}

func TestEventFilterFailsClosed(t *testing.T) {
	boom := errors.New("boom")
	p := v3auth.Principal{Events: []string{"payment.paid"}, Grant: addonauth.Grant{"events.payments:read": objects(addonauth.SelectorAll)}}
	if got, err := eventFilter(context.Background(), brokenLists{boom}, p); !errors.Is(err, boom) || !got.Empty() {
		t.Errorf("a failed rule of lists: %+v, %v", got, err)
	}
}

// The events lane is of an installation that subscribes to a type and reads its group.
func TestGivesEvents(t *testing.T) {
	grant := addonauth.Grant{"events.payments:read": objects(addonauth.SelectorContacts), "users:read": objects(addonauth.SelectorAll)}
	for _, c := range []struct {
		name   string
		events []string
		grant  addonauth.Grant
		want   bool
	}{
		{"a type and its group", []string{"user.created", "payment.paid"}, grant, true},
		{"a type of another group", []string{"user.created"}, grant, false},
		{"no type", nil, grant, false},
		{"no grant", []string{"payment.paid"}, nil, false},
	} {
		if got := GivesEvents(v3auth.Principal{Events: c.events, Grant: c.grant}); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
