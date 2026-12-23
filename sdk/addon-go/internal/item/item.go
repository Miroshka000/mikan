// Package item is what an item of the inbox, or an update of the bot's holder, lends the calls
// made while it is handled: the family of their idempotency keys, the interaction and the id the
// panel knows the item by (spec §6.7).
package item

import (
	"context"
	"strconv"
	"sync"
)

// The families of idempotency keys.
const (
	familyEvent  = "evt"
	familyUpdate = "upd"
	familyItem   = "item"
	familyRun    = "run"
)

// Call is one delivery of an item. A redelivery gets a Call of its own, so its calls get the same
// keys again and the panel answers them with what it did the first time.
type Call struct {
	family, id  string
	header      string // Mikan-Item; "" for an update, which is no item of the inbox
	interaction string

	mu          sync.Mutex
	next        int
	eventAction bool // the number 0 of an event has been taken
}

// Event is an item of the events lane by its id in the feed.
func Event(id int64, interaction string) *Call {
	s := strconv.FormatInt(id, 10)
	return &Call{family: familyEvent, id: s, header: s, interaction: interaction, next: 1}
}

// Of is an item of any other lane.
func Of(id, interaction string) *Call {
	return &Call{family: familyItem, id: id, header: id, interaction: interaction}
}

// Update is an update of Telegram the bot's holder handles. Its key names the update and not the
// interaction, which goes on from update to update for half an hour: two taps would share a key.
func Update(id int64, interaction string) *Call {
	return &Call{family: familyUpdate, id: strconv.FormatInt(id, 10), interaction: interaction}
}

// Outside is a call no item asked for; run is its own id, as nothing brings it again.
func Outside(run string) *Call { return &Call{family: familyRun, id: run} }

// NamedOutside is the key of a call no item asked for, under a name the author chose: the same
// name is the same key, so he may repeat the call himself.
func NamedOutside(name string) string { return familyRun + ":" + name }

// IsEvent tells an item of the events lane.
func (c *Call) IsEvent() bool { return c.family == familyEvent }

// ID is the item's id for the header Mikan-Item.
func (c *Call) ID() string { return c.header }

// Interaction is the live interaction of the item, "" without one.
func (c *Call) Interaction() string { return c.interaction }

// Key is the key of the next call that needs one. byEvent: the operation's scope takes the
// selector event, and the panel opens the event's object to the number 0 alone. So 0 waits for
// the first such call, and the others count from 1 whatever comes first.
func (c *Call) Key(byEvent bool) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.family == familyEvent && byEvent && !c.eventAction {
		c.eventAction = true
		return c.Named("0")
	}
	n := c.next
	c.next++
	return c.Named(strconv.Itoa(n))
}

// Named is the key with a tail the author chose, which takes no number.
func (c *Call) Named(tail string) string { return c.family + ":" + c.id + ":" + tail }

type contextKey struct{}

// With is ctx of the handler of c.
func With(ctx context.Context, c *Call) context.Context {
	return context.WithValue(ctx, contextKey{}, c)
}

// From is the item being handled, nil outside of one.
func From(ctx context.Context) *Call {
	c, _ := ctx.Value(contextKey{}).(*Call)
	return c
}
