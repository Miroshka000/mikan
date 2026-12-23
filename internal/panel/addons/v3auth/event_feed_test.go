package v3auth

import (
	"maps"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// The types a build subscribes to reach it only by the scope of their group, by themselves
// and one group apart from another.
func TestSubscribedEvents(t *testing.T) {
	all := addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorAll}}
	for _, c := range []struct {
		name       string
		subscribed []string
		grant      addonauth.Grant
		want       map[string][]string
	}{
		{"two groups, one held", []string{"payment.paid", "user.created", "payment.refunded"}, addonauth.Grant{"events.payments:read": all},
			map[string][]string{"events.payments:read": {"payment.paid", "payment.refunded"}}},
		{"both held", []string{"payment.paid", "node.down"}, addonauth.Grant{"events.payments:read": all, "events.nodes:read": all},
			map[string][]string{"events.payments:read": {"payment.paid"}, "events.nodes:read": {"node.down"}}},
		{"another scope of the same objects", []string{"payment.paid"}, addonauth.Grant{"billing.payments:read": all}, nil},
		{"the group held, nothing subscribed", nil, addonauth.Grant{"events.payments:read": all}, nil},
		{"a type of the panel no one knows", []string{"payment.*", "payment.stolen", "gap", ""}, addonauth.Grant{"events.payments:read": all}, nil},
		{"another addon's", []string{"x.acme.referrals.rewarded"}, addonauth.Grant{"events.x:read": all}, nil},
	} {
		got := SubscribedEvents(c.subscribed, c.grant)
		if !maps.EqualFunc(got, c.want, slices.Equal) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
		if record := (GrantRecord{Events: c.subscribed, Permissions: c.grant}); record.ReadsEvents() != (len(c.want) > 0) {
			t.Errorf("%s: reads events: %v", c.name, record.ReadsEvents())
		}
	}
}

// The notices are the holder's of the bot alone, and they need a cursor of the feed with no event
// subscribed to.
func TestGivesNotices(t *testing.T) {
	for _, c := range []struct {
		scopes []string
		want   bool
	}{{[]string{"bot:holder", "bot:notices"}, true}, {[]string{"bot:holder"}, false}, {[]string{"bot:notices"}, false}, {nil, false}} {
		grant := addonauth.Grant{}
		for _, scope := range c.scopes {
			grant[scope] = addonauth.Permission{}
		}
		if got := GivesNotices(grant); got != c.want || (GrantRecord{Permissions: grant}).ReadsEvents() != c.want {
			t.Errorf("%v gives notices: %v", c.scopes, got)
		}
	}
}
