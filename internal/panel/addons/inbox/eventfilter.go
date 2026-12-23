package inbox

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

// ListFilters is how a permission opens the subjects of a list (v3auth.ObjectResolver): the feed
// is one more list, of the subjects of its events.
type ListFilters interface {
	ListFilter(ctx context.Context, p v3auth.Principal, scope string) (v3auth.ListFilter, error)
}

// GivesEvents: the grant of p gives it events of the feed or the notices of the bot's holder, so its
// installation has the events lane (inbox.lanes of the handshake).
func GivesEvents(p v3auth.Principal) bool {
	return len(v3auth.SubscribedEvents(p.Events, p.Grant)) > 0 || v3auth.GivesNotices(p.Grant)
}

// eventFilter is which events of the feed p gets (§7.3): the types it subscribes to whose group
// its grant reads, each by the objects of its own group's permission. The rules of the objects
// are those of every list (ListFilter), so an empty predicate or a window of no days opens
// nothing here either.
func eventFilter(ctx context.Context, filters ListFilters, p v3auth.Principal) (v3auth.EventFilter, error) {
	var f v3auth.EventFilter
	subscribed := v3auth.SubscribedEvents(p.Events, p.Grant)
	for _, scope := range slices.Sorted(maps.Keys(subscribed)) {
		opens, err := filters.ListFilter(ctx, p, scope)
		if err != nil {
			return v3auth.EventFilter{}, fmt.Errorf("the objects of %s: %w", scope, err)
		}
		types := subscribed[scope]
		if opens.All {
			f.All = append(f.All, types...)
			continue
		}
		if opens.OwnIID != "" {
			f.Own = append(f.Own, types...)
		}
		if opens.ContactsIID != "" {
			f.Contacts, f.ContactsSince = append(f.Contacts, types...), opens.ContactsSince
		}
		if opens.Segment != nil {
			f.Segments = append(f.Segments, v3auth.EventSegment{Types: types, Segment: *opens.Segment})
		}
	}
	return f, nil
}

// actsOnEvents: the grant has a permission over the object of an event the installation got (the
// selector event, §4.1), so what it gets is kept.
func actsOnEvents(grant addonauth.Grant) bool {
	for _, p := range grant {
		if slices.Contains(p.Objects, addonauth.SelectorEvent) {
			return true
		}
	}
	return false
}
