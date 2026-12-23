package store

import (
	"context"
	"sync/atomic"

	"mikan/internal/panel/store/db"
)

// Companion goes with one call of the panel's API and writes, in the transaction of the
// call's action, what must be kept if and only if the action happened: the key a retry finds
// it by, what it spent of a budget, who did it (spec §4.6, §6.7, §6.9). The handlers and the
// domain open that transaction themselves (Tx, TxRC), so the companion reaches it through
// their context: WithCompanion.
//
// The action is the call's first transaction to commit. The companion goes with it and
// leaves: the ones after it (a refund, a message told as sent) do not see it. An attempt that
// rolled back, on an error of the action, a conflict or the companion's own refusal, leaves
// the companion to the next one. A transaction that is not the action, though the call opens
// it first (slots added to the pool, a node's state noted on the way), goes WithoutCompanion.
type Companion interface {
	// Begin: an attempt of the transaction starts. What was counted in the one before it is
	// forgotten: that one rolled back.
	Begin()
	// Commit writes on q, last before the transaction commits. An error rolls the action back
	// and is what Tx returns; a serialization conflict in it runs the action again, as one of
	// the action's own does, so the rule of Tx holds here too: database state alone changes.
	Commit(ctx context.Context, q *db.Queries) error
	// Committed: the transaction has committed, with what the last Commit wrote. Told once.
	Committed()
}

// attachment is a call's companion in its context.
type attachment struct {
	companion Companion
	// taken: a transaction has the companion now, or had it when it committed. One at a time
	// does, so one opened inside another's callback, which commits first, is not the action.
	taken atomic.Bool
}

type attachmentKey struct{}

// WithCompanion is ctx of a call whose action c goes with.
func WithCompanion(ctx context.Context, c Companion) context.Context {
	return context.WithValue(ctx, attachmentKey{}, &attachment{companion: c})
}

// WithoutCompanion is ctx for a transaction of the call that is not its action.
func WithoutCompanion(ctx context.Context) context.Context {
	return context.WithValue(ctx, attachmentKey{}, (*attachment)(nil))
}

// commitAction runs fn on q and then commit, with the companion of ctx between the two when
// it has one no other transaction took.
func commitAction(ctx context.Context, q *db.Queries, fn func(q *db.Queries) error, commit func() error) error {
	a, _ := ctx.Value(attachmentKey{}).(*attachment)
	if a == nil || !a.taken.CompareAndSwap(false, true) {
		if err := fn(q); err != nil {
			return err
		}
		return commit()
	}
	committed := false
	defer func() { a.taken.Store(committed) }() // a panic of fn frees it as well
	a.companion.Begin()
	if err := fn(q); err != nil {
		return err
	}
	if err := a.companion.Commit(ctx, q); err != nil {
		return err
	}
	if err := commit(); err != nil {
		return err
	}
	committed = true
	a.companion.Committed()
	return nil
}
