package v3store

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3authtest"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

// laneWorld is the events lane over the database as the panel wires it: the polls of the world's
// installation go through the dispatcher by its session token, and the hub tells of the events
// the test emits. The installation reads the payments of its contacts, the account 555 of the
// subscription 7, and may act on the subject of an event; 777 of 8 is no contact.
type laneWorld struct {
	*grantWorld
	ctx        context.Context
	hub        *events.Hub
	inbox      *inbox.Dispatcher
	objects    *v3auth.StoreObjectResolver
	credential inbox.Credential
}

func newLaneWorld(t *testing.T) *laneWorld {
	t.Helper()
	w := &laneWorld{grantWorld: newGrantWorld(t), hub: events.NewHub()}
	exec(t, w.st, `INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (7, 'Phone', 't7', 1, 1, 1), (8, 'Other', 't8', 1, 1, 1)`)
	exec(t, w.st, `INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (7, 555, 1), (8, 777, 1)`)
	exec(t, w.st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, 555, 1, $2)`, worldIID, worldStart.Unix())
	g := eventGrant(worldBuild, addManifest(t, w.st, worldRef, "1.4.0"))
	g.Permissions["events.payments:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts}}
	g.Permissions["users:grant"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorEvent}}
	w.approveGrant(v3auth.SlotCurrent, g)
	w.credential = inbox.Credential{Token: w.session(1).Token, Peer: bridgeAddr}

	store := NewFeed(w.st)
	w.objects = v3auth.NewObjectResolver(v3auth.ObjectStores{Access: NewObjectAccess(w.st.Q), Subscriptions: NewSubscriptions(w.st.Q, w.clock),
		Events: store, Chats: NewChats(w.st.Q)}, w.clock)
	w.inbox = inbox.New(inbox.SystemClock{}, w, map[string]inbox.LaneSource{
		"events": inbox.NewEventLane(store, w.objects, inbox.SystemClock{}, slog.New(slog.DiscardHandler))})
	ctx, cancel := context.WithCancel(t.Context())
	w.ctx = ctx
	followed := make(chan struct{})
	go func() { inbox.FollowEvents(ctx, w.inbox, w.hub); close(followed) }()
	t.Cleanup(func() { cancel(); w.inbox.Close(); <-followed })
	return w
}

// Grantee reads the credential of a poll by the token service, as the API does.
func (w *laneWorld) Grantee(ctx context.Context, c inbox.Credential) (inbox.Grantee, error) {
	p, err := w.tokens.Authenticate(ctx, c.Token, c.Peer)
	if err != nil {
		return inbox.Grantee{}, err
	}
	g := inbox.Grantee{Principal: p}
	if inbox.GivesEvents(p) {
		g.Lanes = []string{"events"}
	}
	return g, nil
}

// polled is what a poll ended in.
type polled struct {
	items []inbox.Item
	err   error
}

func (w *laneWorld) poll(wait time.Duration) polled {
	now := time.Now()
	g, err := w.Grantee(w.ctx, w.credential)
	if err != nil {
		return polled{err: err}
	}
	items, err := w.inbox.Poll(w.ctx, inbox.PollRequest{Grantee: g, ReadAt: now, Credential: w.credential, Lanes: []string{"events", "control"}, Max: 100, Wait: wait})
	return polled{items, err}
}

// waiting is a poll that waits in a goroutine of its own.
func (w *laneWorld) waiting() <-chan polled {
	out := make(chan polled, 1)
	go func() { out <- w.poll(20 * time.Second) }()
	return out
}

// end is what the waiting poll p ended in, long before its wait is over.
func (w *laneWorld) end(p <-chan polled) polled {
	w.t.Helper()
	select {
	case got := <-p:
		return got
	case <-time.After(10 * time.Second):
		w.t.Fatal("the poll still waits")
		return polled{}
	}
}

// pay writes the payment of userID by tgID and tells the hub.
func (w *laneWorld) pay(userID, tgID int64) {
	w.t.Helper()
	if err := w.st.Tx(w.ctx, func(q *db.Queries) error {
		return feed.Emit(w.ctx, q, w.clock(), events.PaymentPaid, userID, tgID, events.Payment{PaymentID: userID, Kind: "new", Provider: "stars", Amount: 100, Currency: "XTR"}, "")
	}); err != nil {
		w.t.Fatal(err)
	}
	w.hub.Kick()
}

// An event on its whole way: the panel writes it, the hub wakes the poll that waits, the addon
// gets the envelope its grant gives and acks it, and the one action the selector event allows
// opens the subject of that event alone.
func TestAnEventReachesItsAddon(t *testing.T) {
	w := newLaneWorld(t)
	if got := w.poll(0); got.err != nil || len(got.items) != 0 {
		t.Fatalf("the lane begins with %+v", got)
	}
	p := w.waiting()
	w.pay(8, 777) // of no contact
	w.pay(7, 555)
	got := w.end(p)
	if got.err != nil || len(got.items) != 1 || got.items[0].Kind != "event" {
		t.Fatalf("the poll got %+v", got)
	}
	var body struct {
		ID      int64          `json:"id"`
		Subject map[string]any `json:"subject"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(got.items[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	account, _ := body.Subject["account"].(string)
	if tg, err := NewHandles(w.st.Q).Account(w.ctx, worldIID, account); err != nil || tg != 555 || body.Subject["user"] != 7.0 || len(body.Subject) != 2 || body.Data["payment"] != 7.0 {
		t.Fatalf("the envelope is %s; its account is %d, %v", got.items[0].Body, tg, err)
	}

	principal, err := w.authenticate(w.credential.Token)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, key, user string
		want            bool
	}{
		{"the subject of the event", "evt:" + itoa(body.ID) + ":0", "7", true},
		{"another subscription", "evt:" + itoa(body.ID) + ":0", "8", false},
		{"a second action", "evt:" + itoa(body.ID) + ":1", "7", false},
		{"an event that was not delivered", "evt:" + itoa(body.ID-1) + ":0", "8", false},
		{"another key of the event", "evt:0" + itoa(body.ID) + ":0", "7", false},
	} {
		match, err := w.objects.Match(w.ctx, principal, v3auth.ObjectQuery{Scope: "users:grant", Ref: addonauth.ObjectRef{Resource: "user"}, ID: c.user, EventKey: c.key})
		if err != nil || slices.Contains(match.Selectors, addonauth.SelectorEvent) != c.want {
			t.Errorf("%s: %+v, %v; want it opened: %v", c.name, match, err, c.want)
		}
	}

	if at, err := w.inbox.Ack(w.ctx, inbox.Grantee{Principal: principal}, "events", body.ID); err != nil || at != body.ID {
		t.Fatalf("the ack: %d, %v", at, err)
	}
	if got := w.poll(0); got.err != nil || len(got.items) != 0 {
		t.Fatalf("after the ack the lane gives %+v", got)
	}
}

// Ten thousand events of others before an addon's own cost it one empty poll at most, and one
// that waits none at all.
func TestOthersEventsDoNotHoldAnAddonsOwn(t *testing.T) {
	w := newLaneWorld(t)
	crowd := func() {
		t.Helper()
		exec(t, w.st, `INSERT INTO addon_events (type, user_id, tg_id, data, created_at) SELECT 'payment.paid', 8, 777, '{}', $1 FROM generate_series(1, $2::INT)`,
			w.clock().Unix(), tenThousand)
		w.pay(7, 555)
	}
	crowd()
	first, second := w.poll(0), w.poll(0)
	if first.err != nil || len(first.items) != 0 || second.err != nil || len(second.items) != 1 {
		t.Fatalf("the first poll got %+v, the second %+v", first, second)
	}
	g, err := w.Grantee(w.ctx, w.credential)
	if err != nil {
		t.Fatal(err)
	}
	crowd()
	p := w.waiting()
	own, err := strconv.ParseInt(second.items[0].ID.String(), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.inbox.Ack(w.ctx, g, "events", own); err != nil {
		t.Fatal(err)
	}
	if got := w.end(p); got.err != nil || len(got.items) != 1 {
		t.Fatalf("the poll that waits got %+v", got)
	}
}

// A suspended installation gets no event, not by a poll that waited since before either, and the
// event stays for the day the admin resumes it.
func TestASuspendedInstallationGetsNoEvents(t *testing.T) {
	w := newLaneWorld(t)
	p := w.waiting()
	for !w.inbox.Live(worldIID, "events") {
		time.Sleep(time.Millisecond)
	}
	w.suspend(v3auth.SuspendAdmin)
	w.inbox.Revoke(worldIID)
	w.pay(7, 555)
	got := w.end(p)
	if got.err == nil && len(got.items) != 0 {
		t.Fatalf("the poll of a suspended installation got %+v", got)
	}
	_, err := w.Grantee(w.ctx, w.credential)
	v3authtest.WantRefusal(t, err, http.StatusUnauthorized, addonauth.CodeUnauthorized)
	if n := countRows(t, w.st, `SELECT count(*) FROM addon_event_cursors WHERE lease IS NOT NULL`); n != 0 {
		t.Error("a batch went out to a suspended installation")
	}
	w.resume()
	w.credential.Token = w.session(1).Token
	if got := w.poll(0); got.err != nil || len(got.items) != 1 {
		t.Fatalf("after the suspension the lane gives %+v", got)
	}
}
