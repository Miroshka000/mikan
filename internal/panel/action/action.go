// Package action says who acts in a call of the panel's API or in a task of the panel's own,
// and lets the domain tell of the action what only it knows: how much of an addon's budget it
// spent (a month in days, the traffic a reset gives back), what it made, that it was undone
// (spec §4.6, §4.7, §6.7). The domain tells it to the context and knows nothing of addons for
// it: whoever reckons the call put a Ledger there. Without one, in the admin's calls and the
// panel's own tasks, telling does nothing.
package action

import "context"

// Actor is who acts, as the events name it (by, spec/addons/events.yaml).
type Actor string

const (
	// Panel is a context nobody marked: a task of the panel's own, the command line.
	Panel Actor = "panel"
	// Admin is the admin's session, an API key of theirs, a support operator they let in.
	Admin      Actor = "admin"
	Addon      Actor = "addon"
	Subscriber Actor = "subscriber"
)

// Call is one call and who makes it.
type Call struct {
	Actor Actor
	// AddonIID and AddonRef name the installation when the actor is an addon.
	AddonIID string
	AddonRef string
	// Ledger takes what the action tells of itself; nil: nobody reckons the call.
	Ledger *Ledger
}

type callKey struct{}

// With is ctx of the call c.
func With(ctx context.Context, c Call) context.Context {
	return context.WithValue(ctx, callKey{}, c)
}

// As is ctx of the same call in which by acts: what a subscriber asks an addon for is his own
// action, reckoned to the addon's call and kept by the installation it came through.
func As(ctx context.Context, by Actor) context.Context {
	c := callOf(ctx)
	c.Actor, c.AddonRef = by, ""
	return With(ctx, c)
}

func callOf(ctx context.Context) Call {
	c, _ := ctx.Value(callKey{}).(Call)
	return c
}

// By is who acts in ctx: Panel when nobody marked it.
func By(ctx context.Context) Actor {
	if by := callOf(ctx).Actor; by != "" {
		return by
	}
	return Panel
}

// ByOr is By with who acts in a context nobody marked, for an action whose caller is known.
func ByOr(ctx context.Context, unmarked Actor) Actor {
	if by := By(ctx); by != Panel {
		return by
	}
	return unmarked
}

// AddonIID is the installation that acts in ctx, or that a subscriber acts through (As), for the
// journal; "" for any other actor.
func AddonIID(ctx context.Context) string { return callOf(ctx).AddonIID }

// AddonRef is the publisher and the name of the addon that acts in ctx, for the events; "" for
// any other actor.
func AddonRef(ctx context.Context) string { return callOf(ctx).AddonRef }

// Spend tells how much of budget b the action spends, in the transaction of the action: the
// retry of a conflict tells it anew (Ledger.Reset). Amounts of one action add up.
func Spend(ctx context.Context, b Budget, amount int64) { callOf(ctx).Ledger.spend(b, amount) }

// Checked tells, in the transaction of the action, that what the call gives is within the
// bounds the admin set and spends nothing (a price in its range). An action of a budget that
// tells neither this nor Spend is not reckoned, and must not commit for an addon.
func Checked(ctx context.Context) { callOf(ctx).Ledger.check() }

// Created tells, in the transaction of the action, that it made the object id of kind (a
// resource of spec/addons: user, payment): an addon may go on with what it made itself.
func Created(ctx context.Context, kind string, id int64) {
	callOf(ctx).Ledger.create(Object{Kind: kind, ID: id})
}

// Undone tells that the action was taken back after it committed: the provider opened no
// invoice and the payment is closed again. A retry of the call then runs anew. Tell it once
// the transaction that took it back has committed.
func Undone(ctx context.Context) { callOf(ctx).Ledger.undo() }
