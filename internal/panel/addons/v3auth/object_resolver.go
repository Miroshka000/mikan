package v3auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

// eventKeyAction is the n of evt:<event id>:<n> under which an event opens its object. One
// n gives one action per event: a second action under the same key is the idempotency's 422
// or its replay, and another n is not the event's (§4.1).
const eventKeyAction = "0"

// StoreObjectResolver is the ObjectResolver of the panel, over its stores.
type StoreObjectResolver struct {
	stores ObjectStores
	now    func() time.Time
}

// NewObjectResolver is the resolver over stores; now is the clock of contact windows and the
// liveness of access rows.
func NewObjectResolver(stores ObjectStores, now func() time.Time) *StoreObjectResolver {
	return &StoreObjectResolver{stores: stores, now: now}
}

var _ ObjectResolver = (*StoreObjectResolver)(nil)

// selectorCheck says whether the object of a lookup belongs to one selector.
type selectorCheck struct {
	selector addonauth.Selector
	belongs  func(ctx context.Context, l *objectLookup) (bool, error)
}

// selectorChecks run in this order, cheapest first, and stop at the first selector the
// object belongs to: Decide needs one. A grant has at most a few selectors, so a call costs a
// fixed handful of queries, never one per row. all is answered before any lookup.
var selectorChecks = []selectorCheck{
	{addonauth.SelectorSubject, belongsToSubject},
	{addonauth.SelectorOwn, belongsToOwn},
	{addonauth.SelectorContacts, belongsToContacts},
	{addonauth.SelectorSegment, belongsToSegment},
	{addonauth.SelectorEvent, belongsToEvent},
	{addonauth.SelectorGranted, belongsToGranted},
}

// Match implements ObjectResolver. An object that does not exist, a malformed id and an
// object out of every granted selector give the same empty match, so Decide answers all
// three with the same 404 object_denied and probing ids tells nothing (§4.7).
func (r *StoreObjectResolver) Match(ctx context.Context, p Principal, q ObjectQuery) (addonauth.ObjectMatch, error) {
	perm, ok := p.Grant[q.Scope]
	if !ok {
		return addonauth.ObjectMatch{}, nil
	}
	if slices.Contains(perm.Objects, addonauth.SelectorAll) {
		return matchOf(addonauth.SelectorAll), nil
	}
	obj, ok, err := r.named(ctx, p, q)
	if err != nil || !ok {
		return addonauth.ObjectMatch{}, err
	}
	obj, ok, err = r.judged(ctx, obj)
	if err != nil || !ok {
		return addonauth.ObjectMatch{}, err
	}
	l := &objectLookup{stores: r.stores, p: p, q: q, obj: obj, now: r.now()}
	for _, check := range selectorChecks {
		if !slices.Contains(perm.Objects, check.selector) {
			continue
		}
		in, err := check.belongs(ctx, l)
		if err != nil {
			return addonauth.ObjectMatch{}, fmt.Errorf("v3auth: object %s under %s: %w", obj.kind, check.selector, err)
		}
		if in {
			return matchOf(check.selector), nil
		}
	}
	return addonauth.ObjectMatch{}, nil
}

// named is the object of q: an account by its handle where the operation takes one
// (AccountHandleParam), any other by its number. false: q names none.
func (r *StoreObjectResolver) named(ctx context.Context, p Principal, q ObjectQuery) (namedObject, bool, error) {
	if q.Ref.Resource != ResourceAccount || q.Ref.Name != AccountHandleParam {
		obj, ok := parseObject(q.Ref.Resource, q.ID)
		return obj, ok, nil
	}
	tgID, err := r.stores.Handles.Account(ctx, p.IID, q.ID)
	if errors.Is(err, ErrNotFound) {
		return namedObject{}, false, nil
	}
	if err != nil {
		return namedObject{}, false, fmt.Errorf("v3auth: the account of a handle: %w", err)
	}
	return namedObject{kind: ResourceAccount, id: tgID}, true, nil
}

// judged is the object the selectors are checked on: obj itself, or for an app's report the
// subscription it is of. false: the report does not exist.
func (r *StoreObjectResolver) judged(ctx context.Context, obj namedObject) (namedObject, bool, error) {
	if obj.kind != ResourceAppReport {
		return obj, true, nil
	}
	userID, err := r.stores.Subscriptions.ReportUser(ctx, obj.id)
	if errors.Is(err, ErrNotFound) {
		return namedObject{}, false, nil
	}
	if err != nil {
		return namedObject{}, false, fmt.Errorf("v3auth: the subscription of report %d: %w", obj.id, err)
	}
	return namedObject{kind: ResourceUser, id: userID}, true, nil
}

// ListFilter implements ObjectResolver. It reads no store: the filter goes into the handler's
// SQL. subject and event open single objects only and add nothing; the chats of bot:chats
// are listed by the installation itself, so granted adds nothing either.
func (r *StoreObjectResolver) ListFilter(_ context.Context, p Principal, scope string) (ListFilter, error) {
	perm, ok := p.Grant[scope]
	if !ok {
		return ListFilter{}, nil
	}
	if slices.Contains(perm.Objects, addonauth.SelectorAll) {
		return ListFilter{All: true}, nil
	}
	var f ListFilter
	if slices.Contains(perm.Objects, addonauth.SelectorOwn) {
		f.OwnIID = p.IID
	}
	if slices.Contains(perm.Objects, addonauth.SelectorContacts) && p.ContactsWindow > 0 {
		f.ContactsIID = p.IID
		f.ContactsSince = r.now().Add(-p.ContactsWindow)
	}
	if seg, ok := p.Segments[scope]; ok && slices.Contains(perm.Objects, addonauth.SelectorSegment) && segmentCheckable(seg) {
		f.Segment = &seg
	}
	return f, nil
}

func matchOf(s addonauth.Selector) addonauth.ObjectMatch {
	return addonauth.ObjectMatch{Selectors: []addonauth.Selector{s}}
}

// segmentCheckable: the predicate narrows to something the panel can check. An empty one,
// {} and {"tariffs": []} alike, would open every subscription, as a list left empty narrows
// nothing (§4.1); and the panel has no x.<ns>.* annotations yet (users:annotate brings them), so
// a predicate over them cannot be checked. Either opens nothing rather than everything.
func segmentCheckable(seg Segment) bool {
	return !seg.Empty() && len(seg.Annotations) == 0
}

// namedObject is a parsed object of a call: its resource and its id.
type namedObject struct {
	kind string
	id   int64
}

// key is the object's canonical key: "007" and "7" are one object.
func (o namedObject) key() ObjectKey {
	return ObjectKey{Kind: o.kind, ID: strconv.FormatInt(o.id, 10)}
}

func (o namedObject) ofSubscriber() bool {
	return o.kind == ResourceUser || o.kind == ResourceAccount
}

// parseObject takes the ids the panel's routes take: positive decimal numbers, and for a chat
// any non-zero one (groups and channels are negative). An account is its tg_id here, never
// tg:<id>; its handle acc_… is looked up instead (named). An unknown resource is no object.
func parseObject(resource, raw string) (namedObject, bool) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return namedObject{}, false
	}
	switch resource {
	case ResourceChat:
		return namedObject{kind: resource, id: id}, id != 0
	case ResourceUser, ResourceAccount, ResourceNode, ResourceTariff, ResourcePackage,
		ResourcePromocode, ResourceCampaign, ResourceAppReport:
		return namedObject{kind: resource, id: id}, id > 0
	}
	return namedObject{}, false
}

// objectLookup is one Match: it reads each store answer once, however many selectors use it.
type objectLookup struct {
	stores  ObjectStores
	p       Principal
	q       ObjectQuery
	obj     namedObject
	now     time.Time
	sources map[ObjectKey][]AccessSource

	ownerRead bool
	owner     int64
	hasOwner  bool
}

// sourcesOf are iid's live access rows for key.
func (l *objectLookup) sourcesOf(ctx context.Context, key ObjectKey) ([]AccessSource, error) {
	if src, ok := l.sources[key]; ok {
		return src, nil
	}
	src, err := l.stores.Access.Sources(ctx, l.p.IID, key.Kind, key.ID, l.now)
	if err != nil {
		return nil, fmt.Errorf("access sources: %w", err)
	}
	if l.sources == nil {
		l.sources = map[ObjectKey][]AccessSource{}
	}
	l.sources[key] = src
	return src, nil
}

// account is the tg_id of the subscriber the object belongs to: an account is its own, a
// subscription has the one of tg_links or none, other objects have none.
func (l *objectLookup) account(ctx context.Context) (int64, bool, error) {
	if l.obj.kind == ResourceAccount {
		return l.obj.id, true, nil
	}
	if l.obj.kind != ResourceUser || l.ownerRead {
		return l.owner, l.hasOwner, nil
	}
	owner, err := l.stores.Subscriptions.OwnerOf(ctx, l.obj.id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return 0, false, fmt.Errorf("owner: %w", err)
	}
	l.ownerRead = true
	l.owner, l.hasOwner = owner, err == nil
	return l.owner, l.hasOwner, nil
}

// opensSubject: an interaction (a bot update, the Mini App, a linked identity, a notice of
// the subscriber's own act) or the admin's open slot puts the object in the subject (§4.7).
func opensSubject(src []AccessSource) bool {
	return slices.Contains(src, AccessInteraction) || slices.Contains(src, AccessSlot)
}

// belongsToSubject: the object is the live interaction's subscriber or one of its
// subscriptions. Interaction rows are kept for the account, by tg_id; a slot row for the
// object whose card is open.
func belongsToSubject(ctx context.Context, l *objectLookup) (bool, error) {
	if !l.obj.ofSubscriber() {
		return false, nil
	}
	tgID, ok, err := l.account(ctx)
	if err != nil {
		return false, err
	}
	if ok && l.p.Interaction != nil && l.p.Interaction.TgID == tgID {
		return true, nil
	}
	src, err := l.sourcesOf(ctx, l.obj.key())
	if err != nil {
		return false, err
	}
	if opensSubject(src) {
		return true, nil
	}
	if !ok || l.obj.kind == ResourceAccount {
		return false, nil
	}
	src, err = l.sourcesOf(ctx, namedObject{kind: ResourceAccount, id: tgID}.key())
	if err != nil {
		return false, err
	}
	return opensSubject(src), nil
}

// belongsToOwn: the installation created the object (§4.7).
func belongsToOwn(ctx context.Context, l *objectLookup) (bool, error) {
	src, err := l.sourcesOf(ctx, l.obj.key())
	if err != nil {
		return false, err
	}
	return slices.Contains(src, AccessOwn), nil
}

// belongsToContacts: the object's account wrote to the addon within the grant's window.
func belongsToContacts(ctx context.Context, l *objectLookup) (bool, error) {
	if l.p.ContactsWindow <= 0 {
		return false, nil
	}
	tgID, ok, err := l.account(ctx)
	if err != nil || !ok {
		return false, err
	}
	in, err := l.stores.Access.IsContact(ctx, l.p.IID, tgID, l.now.Add(-l.p.ContactsWindow))
	if err != nil {
		return false, fmt.Errorf("contact: %w", err)
	}
	return in, nil
}

// belongsToSegment: the predicate the admin chose for this scope holds, checked in SQL.
func belongsToSegment(ctx context.Context, l *objectLookup) (bool, error) {
	seg, ok := l.p.Segments[l.q.Scope]
	if !ok || !l.obj.ofSubscriber() || !segmentCheckable(seg) {
		return false, nil
	}
	in, err := l.stores.Subscriptions.InSegment(ctx, l.obj.kind, l.obj.id, seg)
	if err != nil {
		return false, fmt.Errorf("segment: %w", err)
	}
	return in, nil
}

// belongsToEvent: the call's Idempotency-Key is evt:<event id>:0 of an event the
// installation got by a scope it still holds, and the event names this object (§4.1).
func belongsToEvent(ctx context.Context, l *objectLookup) (bool, error) {
	eventID, ok := eventOfKey(l.q.EventKey)
	if !ok {
		return false, nil
	}
	ev, err := l.stores.Events.DeliveredEvent(ctx, l.p.IID, eventID, l.now)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("event: %w", err)
	}
	if _, held := l.p.Grant[ev.Scope]; !held {
		return false, nil
	}
	return slices.Contains(ev.Objects, l.obj.key()), nil
}

// eventOfKey is the event id of evt:<event id>:0; the id may hold colons itself.
func eventOfKey(key string) (string, bool) {
	id, n, ok := cutEventKey(key)
	return id, ok && n == eventKeyAction
}

// cutEventKey is a key evt:<event id>:<n> in its two parts.
func cutEventKey(key string) (id, n string, ok bool) {
	rest, ok := strings.CutPrefix(key, EventKeyPrefix)
	if !ok {
		return "", "", false
	}
	cut := strings.LastIndexByte(rest, ':')
	if cut <= 0 {
		return "", "", false
	}
	return rest[:cut], rest[cut+1:], true
}

// EventIDOfKey is the id of the feed's event a key evt:<event id>:<n> names, n the number of the
// action by it. false for a key of another form, an id the feed cannot have among them.
func EventIDOfKey(key string) (int64, bool) {
	eventID, n, ok := cutEventKey(key)
	if !ok {
		return 0, false
	}
	if _, err := strconv.ParseUint(n, 10, 31); err != nil {
		return 0, false
	}
	id, err := strconv.ParseInt(eventID, 10, 64)
	return id, err == nil && id > 0 && strconv.FormatInt(id, 10) == eventID
}

// belongsToGranted: the admin gave this chat to the installation (bot:chats, §8.9).
func belongsToGranted(ctx context.Context, l *objectLookup) (bool, error) {
	if l.obj.kind != ResourceChat {
		return false, nil
	}
	in, err := l.stores.Chats.ChatGranted(ctx, l.p.IID, l.obj.id)
	if err != nil {
		return false, fmt.Errorf("chat grant: %w", err)
	}
	return in, nil
}
