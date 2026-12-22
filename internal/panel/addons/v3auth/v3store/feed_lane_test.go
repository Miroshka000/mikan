package v3store

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
)

// tokenGrantees reads the credential of a poll by the token service, as the API does.
type tokenGrantees struct{ tokens *v3auth.Tokens }

func (g tokenGrantees) Grantee(ctx context.Context, c inbox.Credential) (inbox.Grantee, error) {
	p, err := g.tokens.Authenticate(ctx, c.Token, c.Peer)
	if err != nil {
		return inbox.Grantee{}, err
	}
	grantee := inbox.Grantee{Principal: p}
	if inbox.GivesEvents(p) {
		grantee.Lanes = []string{"events"}
	}
	return grantee, nil
}

// An event on its whole way: the panel writes it, the hub wakes the poll that waits, the addon
// gets the envelope its grant gives and acks it, and the one action the selector event allows
// opens the subject of that event alone.
func TestAnEventReachesItsAddon(t *testing.T) {
	w := newGrantWorld(t)
	exec(t, w.st, `INSERT INTO users (id, name, sub_token, period_start, created_at, updated_at) VALUES (7, 'Phone', 't7', 1, 1, 1), (8, 'Other', 't8', 1, 1, 1)`)
	exec(t, w.st, `INSERT INTO tg_links (user_id, tg_id, created_at) VALUES (7, 555, 1), (8, 777, 1)`)
	exec(t, w.st, `INSERT INTO addon_contacts (iid, tg_id, first_at, last_at) VALUES ($1, 555, 1, $2)`, worldIID, worldStart.Unix())
	g := eventGrant(worldBuild, addManifest(t, w.st, worldRef, "1.4.0"))
	g.Permissions["events.payments:read"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorContacts}}
	g.Permissions["users:grant"] = addonauth.Permission{Objects: []addonauth.Selector{addonauth.SelectorEvent}}
	w.approveGrant(v3auth.SlotCurrent, g)
	token := w.session(1).Token

	store := NewFeed(w.st)
	objects := v3auth.NewObjectResolver(v3auth.ObjectStores{Access: NewObjectAccess(w.st.Q), Subscriptions: NewSubscriptions(w.st.Q, w.clock), Events: store, Chats: ClosedChats{}}, w.clock)
	grantees, hub := tokenGrantees{w.tokens}, events.NewHub()
	d := inbox.New(inbox.SystemClock{}, grantees, map[string]inbox.LaneSource{
		"events": inbox.NewEventLane(store, objects, inbox.SystemClock{}, slog.New(slog.DiscardHandler))})
	ctx, cancel := context.WithCancel(t.Context())
	followed := make(chan struct{})
	go func() { inbox.FollowEvents(ctx, d, hub); close(followed) }()
	t.Cleanup(func() { cancel(); d.Close(); <-followed })

	credential := inbox.Credential{Token: token, Peer: bridgeAddr}
	poll := func(wait time.Duration) []inbox.Item {
		t.Helper()
		now := time.Now()
		grantee, err := grantees.Grantee(ctx, credential)
		if err != nil {
			t.Fatal(err)
		}
		items, err := d.Poll(ctx, inbox.PollRequest{Grantee: grantee, ReadAt: now, Credential: credential, Lanes: []string{"events", "control"}, Max: 100, Wait: wait})
		if err != nil {
			t.Fatal(err)
		}
		return items
	}
	emit := func(userID, tgID int64) {
		t.Helper()
		if err := w.tx(func(q *db.Queries) error {
			return feed.Emit(ctx, q, w.clock(), events.PaymentPaid, userID, tgID, events.Payment{PaymentID: userID, Kind: "new", Provider: "stars", Amount: 100, Currency: "XTR"}, "")
		}); err != nil {
			t.Fatal(err)
		}
		hub.Kick()
	}
	if items := poll(0); len(items) != 0 {
		t.Fatalf("the lane begins with %+v", items)
	}

	got := make(chan []inbox.Item, 1)
	go func() { got <- poll(20 * time.Second) }()
	emit(8, 777) // no contact of the addon
	emit(7, 555)
	var items []inbox.Item
	select {
	case items = <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("the event did not wake the poll")
	}
	if len(items) != 1 || items[0].Kind != "event" {
		t.Fatalf("the poll got %+v", items)
	}
	var body struct {
		ID      int64          `json:"id"`
		Subject map[string]any `json:"subject"`
		Data    map[string]any `json:"data"`
	}
	if err := json.Unmarshal(items[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	account, _ := body.Subject["account"].(string)
	if tg, err := NewHandles(w.st.Q).Account(ctx, worldIID, account); err != nil || tg != 555 || body.Subject["user"] != 7.0 || len(body.Subject) != 2 || body.Data["payment"] != 7.0 {
		t.Fatalf("the envelope is %s; its account is %d, %v", items[0].Body, tg, err)
	}

	principal, err := w.authenticate(token)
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
		{"the event of another, which was not delivered", "evt:" + itoa(body.ID-1) + ":0", "8", false},
		{"another key of the event", "evt:0" + itoa(body.ID) + ":0", "7", false},
	} {
		match, err := objects.Match(ctx, principal, v3auth.ObjectQuery{Scope: "users:grant", Ref: addonauth.ObjectRef{Resource: "user"}, ID: c.user, EventKey: c.key})
		if err != nil || slices.Contains(match.Selectors, addonauth.SelectorEvent) != c.want {
			t.Errorf("%s: %+v, %v; want it opened: %v", c.name, match, err, c.want)
		}
	}

	if at, err := d.Ack(ctx, inbox.Grantee{Principal: principal}, "events", body.ID); err != nil || at != body.ID {
		t.Fatalf("the ack: %d, %v", at, err)
	}
	if items := poll(0); len(items) != 0 {
		t.Fatalf("after the ack the lane gives %+v", items)
	}
}
