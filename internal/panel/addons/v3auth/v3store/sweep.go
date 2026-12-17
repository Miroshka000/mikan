package v3store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// sweepBatch bounds the rows one statement of the sweep deletes: a backlog after a long stop
// goes in short statements, each its own transaction, rather than one that locks every row
// and writes all of its WAL at once.
const sweepBatch = 1000

// expiredKeep is how long a token or an interaction stays past its end: a late request with
// it still answers token_expired or interaction_expired, not the refusal of an unknown one.
const expiredKeep = time.Hour

// budgetUseKeep is how long the row of a budget's window stays from the window's start: the
// longest window the database counts and a day more. A window is swept a day after its end
// at the earliest, so a clock set back by less than that finds its row and does not count
// the window afresh.
var budgetUseKeep = slices.Max(slices.Collect(maps.Values(v3auth.BudgetWindows))) + 24*time.Hour

// removedKeep is how long a removed installation keeps its row, the key of its handles and its
// KV (§9.4): the same publisher's key installing the same ref meanwhile takes them back.
const removedKeep = 30 * 24 * time.Hour

// Sweep deletes what the tables of addons v3 keep past its term, with the rest of the panel's
// housekeeping (app.maintain): the answers of idempotency keys (§6.7), the windows of
// budgets long ended (§4.6), the tokens and interactions an hour after their end (§5.1,
// §4.7: those of a past epoch nothing else pushes out), what an interaction or a slot
// opened (§4.7; own has no end), installations removed 30 days ago with their KV (§9.4) and
// the manifests nothing refers to then. A table that fails does not stop the others, and the
// order holds: the KV of an installation before its row, the row before its manifest.
func Sweep(ctx context.Context, q *db.Queries, now time.Time) error {
	at, ended, removed := now.Unix(), now.Add(-expiredKeep).Unix(), now.Add(-removedKeep).Unix()
	return errors.Join(
		sweep(ctx, "answers of idempotency keys", func(ctx context.Context) (int64, error) {
			return q.PruneAddonIdempotency(ctx, db.PruneAddonIdempotencyParams{Now: at, Batch: sweepBatch})
		}),
		sweep(ctx, "windows of budgets", func(ctx context.Context) (int64, error) {
			return q.PruneAddonBudgetUse(ctx, db.PruneAddonBudgetUseParams{Before: now.Add(-budgetUseKeep).Unix(), Batch: sweepBatch})
		}),
		sweep(ctx, "tokens", func(ctx context.Context) (int64, error) {
			return q.PruneAddonTokens(ctx, db.PruneAddonTokensParams{Before: ended, Batch: sweepBatch})
		}),
		sweep(ctx, "interactions", func(ctx context.Context) (int64, error) {
			return q.PruneAddonInteractions(ctx, db.PruneAddonInteractionsParams{Before: ended, Batch: sweepBatch})
		}),
		sweep(ctx, "objects an interaction or a slot opened", func(ctx context.Context) (int64, error) {
			return q.PruneAddonObjectAccess(ctx, db.PruneAddonObjectAccessParams{Now: at, Batch: sweepBatch})
		}),
		sweep(ctx, "KV of removed installations", func(ctx context.Context) (int64, error) {
			return q.PruneRemovedAddonKV(ctx, db.PruneRemovedAddonKVParams{Before: removed, Batch: sweepBatch})
		}),
		sweep(ctx, "removed installations", func(ctx context.Context) (int64, error) {
			return q.PruneRemovedAddonInstalls(ctx, db.PruneRemovedAddonInstallsParams{Before: removed, Batch: sweepBatch})
		}),
		sweep(ctx, "manifests nothing refers to", func(ctx context.Context) (int64, error) {
			return q.PruneAddonManifests(ctx, sweepBatch)
		}),
	)
}

// sweep repeats prune, one batch of deletions, until a batch comes back short.
func sweep(ctx context.Context, what string, prune func(context.Context) (int64, error)) error {
	for {
		n, err := prune(ctx)
		if err != nil {
			return fmt.Errorf("v3store: sweep the %s: %w", what, err)
		}
		if n < sweepBatch {
			return nil
		}
	}
}
