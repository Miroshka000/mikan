package v3auth

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// ObjectQuery is the one object a call names, by its operation's mark.
type ObjectQuery struct {
	Scope string
	Ref   addonauth.ObjectRef
	ID    string // the parameter's value: a numeric id, acc_… of an account, a chat id
	// EventKey is the Idempotency-Key when it is evt:<event id>:<n>: the event whose object
	// selector event opens, once (§4.1). "" otherwise.
	EventKey string
}

// ObjectResolver says how an object relates to a grant's selectors (§4.7): subject (the
// interaction's subscriber and its subscriptions), contacts (addon_contacts within the
// window), own (addon_object_access, source own), segment (the predicate, in SQL), event (the
// object of an event the installation got by its scope), granted (chats the admin gave the
// installation, bot:chats). all needs no lookup; Decide lets it through.
type ObjectResolver interface {
	// Match is the selectors of p's permission for q.Scope that the object belongs to; an
	// object that does not exist matches none, so it answers 404 like one out of reach.
	Match(ctx context.Context, p Principal, q ObjectQuery) (addonauth.ObjectMatch, error)
	// ListFilter is what a list of scope may show p, for the handler's SQL: the filter is
	// in the query, never applied after the rows are read (§4.7).
	ListFilter(ctx context.Context, p Principal, scope string) (ListFilter, error)
}

// ListFilter is the union of the selectors of a permission that open lists. Its zero value
// shows nothing.
type ListFilter struct {
	All bool
	// OwnIID shows objects of addon_object_access with source own of this installation.
	OwnIID string
	// ContactsIID and ContactsSince show the accounts in addon_contacts of ContactsIID
	// since then.
	ContactsIID   string
	ContactsSince time.Time
	// Segment shows the subscriptions the predicate holds for, by the annotations SegmentIID put.
	Segment    *Segment
	SegmentIID string
}

// offeredFilter is the filter a list must be cut by, and whether its handler took it.
type offeredFilter struct {
	filter ListFilter
	taken  atomic.Bool
}

// WithListFilter is ctx of a call of a list that shows what f opens. The handler takes it by
// ListFilterOf and puts it into its SQL.
func WithListFilter(ctx context.Context, f ListFilter) context.Context {
	return context.WithValue(ctx, keyListFilter, &offeredFilter{filter: f})
}

// ListFilterOf is what the list a request asks for may show, and marks it taken; false: not a list
// an addon asks for, so the caller sees it whole.
func ListFilterOf(ctx context.Context) (ListFilter, bool) {
	o, ok := ctx.Value(keyListFilter).(*offeredFilter)
	if !ok {
		return ListFilter{}, false
	}
	o.taken.Store(true)
	return o.filter, true
}

// ListFilterMissed: ctx has a filter that closes some objects and no handler took it, so what the
// handler answered may hold objects the grant does not open.
func ListFilterMissed(ctx context.Context) bool {
	o, ok := ctx.Value(keyListFilter).(*offeredFilter)
	return ok && !o.filter.All && !o.taken.Load()
}
