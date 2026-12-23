package v3store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// sweepBatch bounds the rows one statement of the sweep deletes: a backlog after a long stop
// goes in short statements, each its own transaction, rather than one that locks every row
// and writes all of its WAL at once.
const sweepBatch = 1000

// expiredKeep is how long a token, an interaction or a question to a subscriber stays past its end:
// a late request with it still answers token_expired or interaction_expired, not the refusal of an
// unknown one, and a late press of a question's button takes the buttons off its message.
const expiredKeep = time.Hour

// budgetUseKeep is how long the row of a budget's window stays from the window's start: the
// longest window the database counts and a day more. A window is swept a day after its end
// at the earliest, so a clock set back by less than that finds its row and does not count
// the window afresh.
var budgetUseKeep = slices.Max(slices.Collect(maps.Values(v3auth.BudgetWindows))) + 24*time.Hour

// RemovedKeep is how long a removed installation keeps its row, the key of its handles, its
// annotations of subscriptions and its KV (§9.4): the same publisher's key installing the same ref meanwhile takes them back. Past
// it the sweep deletes them, the KV a batch at a time and the row last, passing over a row a
// transaction holds. So an installation takes the pair's removed row back only under a lock
// on it (FOR UPDATE) and by the clock read after the lock, while removed_at is later than
// now minus RemovedKeep; an older row it deletes first in the same transaction, with what is
// left of its KV, as the sweep may have begun on it.
const RemovedKeep = 30 * 24 * time.Hour

const (
	// egressLogKeep is how long a row of the journal of what addons sent out lives (§6.9), of a
	// removed installation too: its row, which the journal goes with, stays as long.
	egressLogKeep = egress.JournalKeepDays * 24 * time.Hour
	// useKeep is how long a row of what addons did as the bot, read and were refused lives, as the
	// admin's journal does.
	useKeep = 180 * 24 * time.Hour
	// egressFilesKeep is how long the name of a file of the egress proxy's spool stays once the file
	// is in: a panel that stopped before it removed the file meets it again as it starts.
	egressFilesKeep = 24 * time.Hour
)

// Sweep deletes what the tables of addons v3 keep past its term, with the rest of the panel's
// housekeeping (app.maintain): the values of the addons' KV past their end (§9.2), those of
// protocol 2 in the same table too, the idempotency keys with their answers (§6.7), the windows of
// budgets long ended (§4.6), what addons sent out egressLogKeep ago with the names of the files
// it came in and what they did as the bot, read and were refused useKeep ago (§6.9), the tokens and interactions an hour after their end (§5.1,
// §4.7: those of a past epoch nothing else pushes out), what an interaction or a slot
// opened (§4.7; own has no end), the bot's messages past their terms (§8.2: sweepBotMessages),
// the questions to the subscribers with their refusals (§8.5), the index of the pages' bundles no
// slot of a grant names (§8.6: UIBundles.SweepFiles takes their files on disk), the secrets no manifest of their
// installation declares any more (§9.3: sweepSecrets), installations removed RemovedKeep
// ago with their KV (§9.4) and the unsigned manifests nothing refers to then: a signed one
// stays, so a version keeps its bytes for good (addon_manifests). A table that fails does not
// stop the others, and the order holds: the files of a bundle before the bundle, the KV of
// an installation before its row, the row before its manifest.
func Sweep(ctx context.Context, q *db.Queries, now time.Time) error {
	at, ended, removed := now.Unix(), now.Add(-expiredKeep).Unix(), now.Add(-RemovedKeep).Unix()
	return errors.Join(
		sweep(ctx, "expired values of the KV", func(ctx context.Context) (int64, error) {
			return q.PruneAddonKV(ctx, db.PruneAddonKVParams{Now: at, Batch: sweepBatch})
		}),
		sweep(ctx, "answers of idempotency keys", func(ctx context.Context) (int64, error) {
			return q.PruneAddonIdempotency(ctx, db.PruneAddonIdempotencyParams{Now: at, Batch: sweepBatch})
		}),
		sweep(ctx, "windows of budgets", func(ctx context.Context) (int64, error) {
			return q.PruneAddonBudgetUse(ctx, db.PruneAddonBudgetUseParams{Before: now.Add(-budgetUseKeep).Unix(), Batch: sweepBatch})
		}),
		sweep(ctx, "journal of what addons sent out", func(ctx context.Context) (int64, error) {
			return q.PruneAddonEgressLog(ctx, db.PruneAddonEgressLogParams{Before: now.Add(-egressLogKeep).Unix(), Batch: sweepBatch})
		}),
		sweep(ctx, "counts of what addons did as the bot", func(ctx context.Context) (int64, error) {
			return q.PruneAddonBotUse(ctx, db.PruneAddonBotUseParams{Before: now.Add(-useKeep).Unix(), Batch: sweepBatch})
		}),
		sweep(ctx, "counts of what addons read and were refused", func(ctx context.Context) (int64, error) {
			return q.PruneAddonActivity(ctx, db.PruneAddonActivityParams{Before: now.Add(-useKeep).Unix(), Batch: sweepBatch})
		}),
		sweep(ctx, "names of the egress proxy's files", func(ctx context.Context) (int64, error) {
			return q.PruneAddonEgressFiles(ctx, db.PruneAddonEgressFilesParams{Before: now.Add(-egressFilesKeep).Unix(), Batch: sweepBatch})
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
		sweepBotMessages(ctx, q, now),
		sweep(ctx, "questions to the subscribers", func(ctx context.Context) (int64, error) {
			return q.PruneAddonQuestions(ctx, db.PruneAddonQuestionsParams{Before: ended, Batch: sweepBatch})
		}),
		sweep(ctx, "refusals of the subscribers", func(ctx context.Context) (int64, error) {
			return q.PruneAddonRefusals(ctx, db.PruneAddonRefusalsParams{Now: at, Batch: sweepBatch})
		}),
		sweep(ctx, "files of the bundles no grant names", func(ctx context.Context) (int64, error) {
			return q.PruneAddonUIFiles(ctx, sweepBatch)
		}),
		sweep(ctx, "bundles no grant names", func(ctx context.Context) (int64, error) {
			return q.PruneAddonUIBundles(ctx, sweepBatch)
		}),
		sweepSecrets(ctx, q, now),
		sweep(ctx, "KV of removed installations", func(ctx context.Context) (int64, error) {
			return q.PruneRemovedAddonKV(ctx, db.PruneRemovedAddonKVParams{Before: removed, Batch: sweepBatch})
		}),
		sweep(ctx, "removed installations", func(ctx context.Context) (int64, error) {
			return q.PruneRemovedAddonInstalls(ctx, db.PruneRemovedAddonInstallsParams{Before: removed, Batch: sweepBatch})
		}),
		sweep(ctx, "unsigned manifests nothing refers to", func(ctx context.Context) (int64, error) {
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
