package v3auth

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/store/db"
)

const (
	objIID       = "inst-a"
	objOtherIID  = "inst-b"
	objInID      = "7" // the object of every resource that belongs to the selector under test
	objOutID     = "8" // one that exists and does not
	objMissingID = "9" // one that does not exist
	objInTgID    = 100
	objOutTgID   = 200
	objWindow    = 30 * 24 * time.Hour
)

var objNow = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// objWorld is the stores of a test: what exists and what belongs to whom.
type objWorld struct {
	access   map[string]map[ObjectKey][]AccessSource // by iid
	contacts map[string]map[int64]time.Time          // by iid: tg_id → last_at
	owners   map[int64]int64                         // subscription → tg_id
	segment  map[ObjectKey]bool
	events   map[string]map[string]DeliveredEvent // by iid
	chats    map[string]map[int64]bool            // by iid
	handles  map[string]map[string]int64          // by iid: acc_… → tg_id
	failWith error
	calls    int
	seenSeg  []Segment
}

func (w *objWorld) stores() ObjectStores {
	return ObjectStores{Access: w, Subscriptions: w, Events: w, Chats: w, Handles: w}
}

func (w *objWorld) call() error {
	w.calls++
	return w.failWith
}

func (w *objWorld) Sources(_ context.Context, iid, kind, objectID string, _ time.Time) ([]AccessSource, error) {
	if err := w.call(); err != nil {
		return nil, err
	}
	return w.access[iid][ObjectKey{Kind: kind, ID: objectID}], nil
}

func (w *objWorld) Account(_ context.Context, iid, handle string) (int64, error) {
	if err := w.call(); err != nil {
		return 0, err
	}
	if tgID, ok := w.handles[iid][handle]; ok {
		return tgID, nil
	}
	return 0, ErrNotFound
}

func (w *objWorld) RecordOwn(context.Context, *db.Queries, string, []ObjectKey) error {
	return errors.New("not used")
}

func (w *objWorld) IsContact(_ context.Context, iid string, tgID int64, since time.Time) (bool, error) {
	if err := w.call(); err != nil {
		return false, err
	}
	last, ok := w.contacts[iid][tgID]
	return ok && !last.Before(since), nil
}

func (w *objWorld) OwnerOf(_ context.Context, userID int64) (int64, error) {
	if err := w.call(); err != nil {
		return 0, err
	}
	tg, ok := w.owners[userID]
	if !ok {
		return 0, ErrNotFound
	}
	return tg, nil
}

func (w *objWorld) InSegment(_ context.Context, iid, kind string, id int64, seg Segment) (bool, error) {
	if err := w.call(); err != nil {
		return false, err
	}
	if iid != objIID {
		return false, nil
	}
	w.seenSeg = append(w.seenSeg, seg)
	return w.segment[ObjectKey{Kind: kind, ID: strconv.FormatInt(id, 10)}], nil
}

// ReportUser: report 7 is of subscription 7, 8 of 8; there is no other.
func (w *objWorld) ReportUser(_ context.Context, reportID int64) (int64, error) {
	if err := w.call(); err != nil {
		return 0, err
	}
	if reportID != 7 && reportID != 8 {
		return 0, ErrNotFound
	}
	return reportID, nil
}

func (w *objWorld) DeliveredEvent(_ context.Context, iid, eventID string, _ time.Time) (DeliveredEvent, error) {
	if err := w.call(); err != nil {
		return DeliveredEvent{}, err
	}
	ev, ok := w.events[iid][eventID]
	if !ok {
		return DeliveredEvent{}, ErrNotFound
	}
	return ev, nil
}

func (w *objWorld) ChatGranted(_ context.Context, iid string, chatID int64) (bool, error) {
	if err := w.call(); err != nil {
		return false, err
	}
	return w.chats[iid][chatID], nil
}

var objSegment = Segment{Tariffs: []int64{3}, Tags: []string{"vip"}}

// newObjWorld puts object 7 of every resource under every selector of objIID, object 8 under
// none of them (but under another installation's), and object 9 nowhere.
func newObjWorld() *objWorld {
	in := func(kind string) ObjectKey { return ObjectKey{Kind: kind, ID: objInID} }
	out := func(kind string) ObjectKey { return ObjectKey{Kind: kind, ID: objOutID} }
	inAccount := ObjectKey{Kind: ResourceAccount, ID: strconv.Itoa(objInTgID)}
	w := &objWorld{
		access:   map[string]map[ObjectKey][]AccessSource{objIID: {}, objOtherIID: {}},
		contacts: map[string]map[int64]time.Time{objIID: {objInTgID: objNow.Add(-time.Hour)}, objOtherIID: {objOutTgID: objNow}},
		owners:   map[int64]int64{7: objInTgID, 8: objOutTgID},
		segment:  map[ObjectKey]bool{in(ResourceUser): true, inAccount: true},
		chats:    map[string]map[int64]bool{objIID: {7: true}, objOtherIID: {8: true}},
		events: map[string]map[string]DeliveredEvent{
			objIID:      {"ev-1": {Scope: "events.users:read", Objects: []ObjectKey{in(ResourceUser), inAccount}}},
			objOtherIID: {"ev-2": {Scope: "events.users:read", Objects: []ObjectKey{out(ResourceUser)}}},
		},
	}
	for _, kind := range []string{ResourceUser, ResourceNode, ResourceTariff, ResourcePackage, ResourcePromocode, ResourceCampaign} {
		w.access[objIID][in(kind)] = []AccessSource{AccessOwn}
		w.access[objOtherIID][out(kind)] = []AccessSource{AccessOwn}
	}
	w.access[objOtherIID][ObjectKey{Kind: ResourceAccount, ID: strconv.Itoa(objOutTgID)}] = []AccessSource{AccessInteraction}
	return w
}

// principal holds scope with the one selector, the segment, the objWindow and the events scope
// the event selector needs.
func objPrincipal(scope string, sel addonauth.Selector) Principal {
	return Principal{
		IID:            objIID,
		Grant:          addonauth.Grant{scope: {Objects: []addonauth.Selector{sel}}, "events.users:read": {Objects: []addonauth.Selector{addonauth.SelectorAll}}},
		Segments:       map[string]Segment{scope: objSegment},
		ContactsWindow: objWindow,
		Interaction:    &Interaction{IID: objIID, TgID: objInTgID},
	}
}

func objQuery(scope, resource, id string) ObjectQuery {
	return ObjectQuery{Scope: scope, Ref: addonauth.ObjectRef{From: "path", Name: "id", Resource: resource}, ID: id, EventKey: "evt:ev-1:0"}
}

func objMatch(t *testing.T, w *objWorld, p Principal, q ObjectQuery) []addonauth.Selector {
	t.Helper()
	m, err := NewObjectResolver(w.stores(), func() time.Time { return objNow }).Match(context.Background(), p, q)
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	return m.Selectors
}

func TestMatchSelectorsByResource(t *testing.T) {
	cases := []struct {
		selector addonauth.Selector
		resource string
		opens    bool // object 7 belongs to the selector
	}{
		{addonauth.SelectorSubject, ResourceUser, true},
		{addonauth.SelectorSubject, ResourceAccount, true},
		{addonauth.SelectorSubject, ResourceTariff, false},
		{addonauth.SelectorSubject, ResourceNode, false},
		{addonauth.SelectorSubject, ResourceAppReport, true},
		{addonauth.SelectorOwn, ResourceUser, true},
		{addonauth.SelectorOwn, ResourceTariff, true},
		{addonauth.SelectorOwn, ResourcePackage, true},
		{addonauth.SelectorOwn, ResourcePromocode, true},
		{addonauth.SelectorOwn, ResourceCampaign, true},
		{addonauth.SelectorOwn, ResourceAccount, false},
		{addonauth.SelectorContacts, ResourceUser, true},
		{addonauth.SelectorContacts, ResourceAccount, true},
		{addonauth.SelectorContacts, ResourcePromocode, false},
		{addonauth.SelectorContacts, ResourceAppReport, true},
		{addonauth.SelectorSegment, ResourceUser, true},
		{addonauth.SelectorSegment, ResourceAccount, true},
		{addonauth.SelectorSegment, ResourceNode, false},
		{addonauth.SelectorSegment, ResourceAppReport, true},
		{addonauth.SelectorEvent, ResourceUser, true},
		{addonauth.SelectorEvent, ResourceAccount, true},
		{addonauth.SelectorEvent, ResourceTariff, false},
		{addonauth.SelectorGranted, ResourceChat, true},
		{addonauth.SelectorGranted, ResourceUser, false},
	}
	for _, c := range cases {
		t.Run(string(c.selector)+"/"+c.resource, func(t *testing.T) {
			p := objPrincipal("users:read", c.selector)
			ids := map[string]string{objInID: objInID, objOutID: objOutID, objMissingID: objMissingID}
			if c.resource == ResourceAccount {
				ids = map[string]string{objInID: strconv.Itoa(objInTgID), objOutID: strconv.Itoa(objOutTgID), objMissingID: "300"}
			}
			got := objMatch(t, newObjWorld(), p, objQuery("users:read", c.resource, ids[objInID]))
			if c.opens != (len(got) == 1 && got[0] == c.selector) {
				t.Fatalf("object in the selector: got %v, want opened=%v", got, c.opens)
			}
			for _, id := range []string{ids[objOutID], ids[objMissingID]} {
				if got := objMatch(t, newObjWorld(), p, objQuery("users:read", c.resource, id)); len(got) != 0 {
					t.Fatalf("object %s out of the selector or missing matched %v", id, got)
				}
			}
		})
	}
}

func TestMatchSubject(t *testing.T) {
	q := objQuery("users:read", ResourceUser, objInID)
	t.Run("an interaction row on the account opens its subscription", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSubject)
		p.Interaction = nil
		w.access[objIID][ObjectKey{Kind: ResourceAccount, ID: strconv.Itoa(objInTgID)}] = []AccessSource{AccessInteraction}
		if got := objMatch(t, w, p, q); len(got) != 1 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("the admin's slot opens the object on the card", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSubject)
		p.Interaction = nil
		w.access[objIID][ObjectKey{Kind: ResourceUser, ID: objInID}] = []AccessSource{AccessSlot}
		if got := objMatch(t, w, p, q); len(got) != 1 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("own is not subject", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSubject)
		p.Interaction = nil
		if got := objMatch(t, w, p, q); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("another installation's interaction opens nothing", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSubject)
		p.Interaction = nil
		if got := objMatch(t, w, p, objQuery("users:read", ResourceUser, objOutID)); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("a subscription without an owner is no one's subject", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSubject)
		delete(w.owners, 7)
		if got := objMatch(t, w, p, q); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
}

func TestMatchOwnIsPerInstallationAndKind(t *testing.T) {
	w, p := newObjWorld(), objPrincipal("promo:write", addonauth.SelectorOwn)
	if got := objMatch(t, w, p, objQuery("promo:write", ResourcePromocode, objOutID)); len(got) != 0 {
		t.Fatalf("another installation's own promocode matched %v", got)
	}
	w.access[objIID] = map[ObjectKey][]AccessSource{{Kind: ResourceTariff, ID: objOutID}: {AccessOwn}}
	if got := objMatch(t, w, p, objQuery("promo:write", ResourcePromocode, objOutID)); len(got) != 0 {
		t.Fatalf("an own tariff opened the promocode of the same id: %v", got)
	}
}

func TestMatchContactsWindow(t *testing.T) {
	q := objQuery("users:read", ResourceUser, objInID)
	t.Run("contact older than the objWindow", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorContacts)
		w.contacts[objIID][objInTgID] = objNow.Add(-objWindow - time.Second)
		if got := objMatch(t, w, p, q); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("no objWindow opens no contact", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorContacts)
		p.ContactsWindow = 0
		if got := objMatch(t, w, p, q); len(got) != 0 || w.calls != 0 {
			t.Fatalf("got %v after %d calls", got, w.calls)
		}
	})
}

func TestMatchSegment(t *testing.T) {
	q := objQuery("users:read", ResourceUser, objInID)
	t.Run("the scope's own predicate goes to SQL", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSegment)
		p.Segments["users:write"] = Segment{States: []string{"active"}}
		if got := objMatch(t, w, p, q); len(got) != 1 || len(w.seenSeg) != 1 || w.seenSeg[0].Tags[0] != "vip" {
			t.Fatalf("got %v with predicates %v", got, w.seenSeg)
		}
	})
	t.Run("no predicate for the scope", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSegment)
		p.Segments = map[string]Segment{"users:write": objSegment}
		if got := objMatch(t, w, p, q); len(got) != 0 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("annotations alone go to SQL", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSegment)
		p.Segments["users:read"] = Segment{Annotations: map[string]string{"x.acme.vip": "1"}}
		if got := objMatch(t, w, p, q); len(got) != 1 || len(w.seenSeg) != 1 || w.seenSeg[0].Annotations["x.acme.vip"] != "1" {
			t.Fatalf("got %v with predicates %v", got, w.seenSeg)
		}
	})
	// A list left empty narrows nothing, so an empty predicate would hold for every
	// subscription in SQL: it never gets there.
	for name, seg := range emptySegments {
		t.Run(name, func(t *testing.T) {
			w, p := newObjWorld(), objPrincipal("users:read", addonauth.SelectorSegment)
			p.Segments["users:read"] = seg
			if got := objMatch(t, w, p, q); len(got) != 0 || len(w.seenSeg) != 0 {
				t.Fatalf("got %v with predicates %v", got, w.seenSeg)
			}
		})
	}
}

// emptySegments are the predicates without a list that holds something (§4.1).
var emptySegments = map[string]Segment{
	"{}":                {},
	`{"tariffs": []}`:   {Tariffs: []int64{}},
	"every list empty":  {Tariffs: []int64{}, Groups: []int64{}, Folders: []int64{}, Tags: []string{}, States: []string{}},
	"empty annotations": {Annotations: map[string]string{}},
}

func TestMatchEvent(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		setup func(w *objWorld, p *Principal)
	}{
		{"no key", "", nil},
		{"a key that is not an event's", "itx:abc:0", nil},
		{"the event's second action", "evt:ev-1:1", nil},
		{"a key without n", "evt:ev-1", nil},
		{"a key without the event", "evt::0", nil},
		{"another installation's event", "evt:ev-2:0", nil},
		{"an event that left the feed", "evt:ev-gone:0", nil},
		{"the event's scope is no longer granted", "evt:ev-1:0", func(_ *objWorld, p *Principal) { delete(p.Grant, "events.users:read") }},
		{"the event names another object", "evt:ev-1:0", func(w *objWorld, _ *Principal) {
			w.events[objIID]["ev-1"] = DeliveredEvent{Scope: "events.users:read", Objects: []ObjectKey{{Kind: ResourceUser, ID: objOutID}}}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w, p := newObjWorld(), objPrincipal("users:grant", addonauth.SelectorEvent)
			if c.setup != nil {
				c.setup(w, &p)
			}
			q := objQuery("users:grant", ResourceUser, objInID)
			q.EventKey = c.key
			if got := objMatch(t, w, p, q); len(got) != 0 {
				t.Fatalf("got %v", got)
			}
		})
	}
	t.Run("an event id with colons", func(t *testing.T) {
		w, p := newObjWorld(), objPrincipal("users:grant", addonauth.SelectorEvent)
		w.events[objIID]["a:b"] = w.events[objIID]["ev-1"]
		q := objQuery("users:grant", ResourceUser, objInID)
		q.EventKey = "evt:a:b:0"
		if got := objMatch(t, w, p, q); len(got) != 1 {
			t.Fatalf("got %v", got)
		}
	})
}

func TestMatchGrantedChats(t *testing.T) {
	p := objPrincipal("bot:chats", addonauth.SelectorGranted)
	for _, id := range []string{"8", "-1001", "0"} {
		if got := objMatch(t, newObjWorld(), p, objQuery("bot:chats", ResourceChat, id)); len(got) != 0 {
			t.Fatalf("chat %s matched %v", id, got)
		}
	}
	w := newObjWorld()
	w.chats[objIID][-1001] = true
	if got := objMatch(t, w, p, objQuery("bot:chats", ResourceChat, "-1001")); len(got) != 1 {
		t.Fatalf("a granted channel: got %v", got)
	}
}

func TestMatchAllNeedsNoLookup(t *testing.T) {
	w := newObjWorld()
	got := objMatch(t, w, objPrincipal("users:read", addonauth.SelectorAll), objQuery("users:read", ResourceUser, objMissingID))
	if len(got) != 1 || got[0] != addonauth.SelectorAll || w.calls != 0 {
		t.Fatalf("got %v after %d calls", got, w.calls)
	}
}

func TestMatchRefusesWhatIsNotAnObject(t *testing.T) {
	cases := []struct{ name, scope, resource, id string }{
		{"no grant of the scope", "users:write", ResourceUser, objInID},
		{"an unknown resource", "users:read", "server", objInID},
		{"no resource", "users:read", "", objInID},
		{"an empty id", "users:read", ResourceUser, ""},
		{"a word for an id", "users:read", ResourceUser, "abc"},
		{"zero", "users:read", ResourceUser, "0"},
		{"a negative id", "users:read", ResourceUser, "-7"},
		{"tg: form of an account", "users:read", ResourceAccount, "tg:100"},
		{"a handle for an account", "users:read", ResourceAccount, "acc_abcdefghijklmnopqrst"},
		{"an id past int64", "users:read", ResourceUser, "99999999999999999999"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newObjWorld()
			p := objPrincipal("users:read", addonauth.SelectorOwn)
			p.Grant["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorSegment}}
			if got := objMatch(t, w, p, objQuery(c.scope, c.resource, c.id)); len(got) != 0 || w.calls != 0 {
				t.Fatalf("got %v after %d calls", got, w.calls)
			}
		})
	}
}

// An operation that takes a handle finds the account by the one this installation was given, and
// checks its selectors on that account; nothing else names it there, its tg_id included (§4.7).
func TestMatchAccountByHandle(t *testing.T) {
	w := newObjWorld()
	w.handles = map[string]map[string]int64{objIID: {"acc_in": objInTgID, "acc_out": objOutTgID}, objOtherIID: {"acc_theirs": objInTgID}}
	for _, sel := range []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorContacts, addonauth.SelectorSegment, addonauth.SelectorEvent} {
		for id, want := range map[string]int{"acc_in": 1, "acc_out": 0, "acc_theirs": 0, "acc_unknown": 0, "tg:100": 0, strconv.Itoa(objInTgID): 0} {
			q := objQuery("balance:credit", ResourceAccount, id)
			q.Ref.Name = AccountHandleParam
			if got := objMatch(t, w, objPrincipal("balance:credit", sel), q); len(got) != want {
				t.Errorf("%s by %s: got %v, want %d selectors", id, sel, got, want)
			}
		}
	}
}

func TestMatchCanonicalID(t *testing.T) {
	if got := objMatch(t, newObjWorld(), objPrincipal("catalog:write", addonauth.SelectorOwn), objQuery("catalog:write", ResourceTariff, "007")); len(got) != 1 {
		t.Fatalf("007 is tariff 7: got %v", got)
	}
}

func TestMatchStopsAtTheFirstSelector(t *testing.T) {
	w := newObjWorld()
	p := objPrincipal("users:read", addonauth.SelectorSubject)
	p.Grant["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSegment, addonauth.SelectorContacts, addonauth.SelectorSubject}}
	got := objMatch(t, w, p, objQuery("users:read", ResourceUser, objInID))
	if len(got) != 1 || got[0] != addonauth.SelectorSubject || w.calls != 1 {
		t.Fatalf("got %v after %d calls, want subject after the owner alone", got, w.calls)
	}
}

func TestMatchReadsEachAnswerOnce(t *testing.T) {
	w := newObjWorld()
	p := objPrincipal("users:read", addonauth.SelectorSubject)
	p.Interaction = nil
	p.Grant["users:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorOwn, addonauth.SelectorContacts}}
	w.access[objIID] = map[ObjectKey][]AccessSource{}
	w.contacts[objIID] = map[int64]time.Time{}
	if got := objMatch(t, w, p, objQuery("users:read", ResourceUser, objInID)); len(got) != 0 {
		t.Fatalf("got %v", got)
	}
	// owner, sources of the user, sources of its account, the contact: own reuses the first.
	if w.calls != 4 {
		t.Fatalf("%d store calls, want 4", w.calls)
	}
}

func TestMatchStoreErrorIsReturned(t *testing.T) {
	boom := errors.New("connection reset")
	for _, sel := range []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorSegment, addonauth.SelectorEvent, addonauth.SelectorGranted} {
		t.Run(string(sel), func(t *testing.T) {
			w := newObjWorld()
			w.failWith = boom
			resource := ResourceUser
			if sel == addonauth.SelectorGranted {
				resource = ResourceChat
			}
			_, err := NewObjectResolver(w.stores(), func() time.Time { return objNow }).
				Match(context.Background(), objPrincipal("users:read", sel), objQuery("users:read", resource, objInID))
			if !errors.Is(err, boom) {
				t.Fatalf("err = %v, want %v wrapped", err, boom)
			}
		})
	}
}

// TestMatchIsNoOracle: Decide answers a missing object and one out of reach alike.
func TestMatchIsNoOracle(t *testing.T) {
	for _, sel := range []addonauth.Selector{addonauth.SelectorSubject, addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorSegment} {
		t.Run(string(sel), func(t *testing.T) {
			p := objPrincipal("users:read", sel)
			var decisions []addonauth.Decision
			for _, id := range []string{objOutID, objMissingID, "abc"} {
				m := addonauth.ObjectMatch{Selectors: objMatch(t, newObjWorld(), p, objQuery("users:read", ResourceUser, id))}
				decisions = append(decisions, addonauth.Decide(addonauth.Request{Operation: "get-user", Tier: addonauth.TierCommunity, Grant: p.Grant, Object: &m}))
			}
			for _, d := range decisions {
				if d != decisions[0] || d.Code != addonauth.CodeObjectDenied || d.Status != http.StatusNotFound {
					t.Fatalf("decisions differ or are not 404 object_denied: %+v", decisions)
				}
			}
		})
	}
}

func TestListFilter(t *testing.T) {
	r := NewObjectResolver(newObjWorld().stores(), func() time.Time { return objNow })
	grant := func(sel ...addonauth.Selector) Principal {
		p := objPrincipal("users:read", addonauth.SelectorAll)
		p.Grant["users:read"] = addonauth.Permission{Objects: sel}
		return p
	}
	cases := []struct {
		name string
		p    Principal
		want ListFilter
	}{
		{"all", grant(addonauth.SelectorOwn, addonauth.SelectorAll), ListFilter{All: true}},
		{"own, contacts and segment", grant(addonauth.SelectorOwn, addonauth.SelectorContacts, addonauth.SelectorSegment),
			ListFilter{OwnIID: objIID, ContactsIID: objIID, ContactsSince: objNow.Add(-objWindow), Segment: &objSegment, SegmentIID: objIID}},
		{"subject and event show nothing", grant(addonauth.SelectorSubject, addonauth.SelectorEvent), ListFilter{}},
		{"no grant of the scope", Principal{IID: objIID}, ListFilter{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := r.ListFilter(context.Background(), c.p, "users:read")
			if err != nil || !sameFilter(got, c.want) {
				t.Fatalf("got %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
	t.Run("a selector the scope allows no longer", func(t *testing.T) {
		const scope = "traffic.detail:read"
		p := Principal{IID: objIID, ContactsWindow: objWindow, Segments: map[string]Segment{scope: objSegment},
			Grant: addonauth.Grant{scope: {Objects: []addonauth.Selector{addonauth.SelectorContacts, addonauth.SelectorSegment}}}}
		got, err := r.ListFilter(context.Background(), p, scope)
		if err != nil || got.ContactsIID != "" || got.Segment == nil {
			t.Fatalf("got %+v, %v; want the segment alone", got, err)
		}
	})
	t.Run("no objWindow, annotations alone", func(t *testing.T) {
		p := grant(addonauth.SelectorContacts, addonauth.SelectorSegment)
		p.ContactsWindow = 0
		p.Segments["users:read"] = Segment{Annotations: map[string]string{"x.acme.vip": "1"}}
		got, err := r.ListFilter(context.Background(), p, "users:read")
		if err != nil || got.ContactsIID != "" || got.Segment == nil || got.Segment.Annotations["x.acme.vip"] != "1" {
			t.Fatalf("got %+v, %v; want the segment alone", got, err)
		}
	})
	for name, seg := range emptySegments {
		t.Run(name, func(t *testing.T) {
			p := grant(addonauth.SelectorSegment)
			p.Segments["users:read"] = seg
			got, err := r.ListFilter(context.Background(), p, "users:read")
			if err != nil || got.Segment != nil || !sameFilter(got, ListFilter{}) {
				t.Fatalf("got %+v, %v; want nothing", got, err)
			}
		})
	}
}

func sameFilter(a, b ListFilter) bool {
	if (a.Segment == nil) != (b.Segment == nil) {
		return false
	}
	if a.Segment != nil && (len(a.Segment.Tags) != len(b.Segment.Tags) || len(a.Segment.Tariffs) != len(b.Segment.Tariffs)) {
		return false
	}
	return a.All == b.All && a.OwnIID == b.OwnIID && a.ContactsIID == b.ContactsIID && a.SegmentIID == b.SegmentIID && a.ContactsSince.Equal(b.ContactsSince)
}
