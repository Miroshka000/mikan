package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
	"mikan/internal/textutil"
)

const (
	// addonRetryEvery is how often the panel looks for the addons to start again.
	addonRetryEvery = time.Minute
	// addonRetryTime bounds a transaction of a start.
	addonRetryTime = 10 * time.Second
)

// addonRetryAfter is how long after each failed start the panel tries again, as often as there are waits.
var addonRetryAfter = [...]time.Duration{5 * time.Minute, 15 * time.Minute, 45 * time.Minute}

// addonStartRetry starts again the addons that went over to v3 and did not come up: the host tries no
// build twice under one rev, and the admin only pressed "update". Any other addon the admin installed
// himself, and starts himself. Its state is that of one worker.
type addonStartRetry struct {
	p *Panel
	// tried is how often each addon was started here, one more than there are waits once the admin is told.
	// It goes with the process, so a restart of the panel tries anew.
	tried map[string]int
}

func newAddonStartRetry(p *Panel) *addonStartRetry {
	return &addonStartRetry{p: p, tried: map[string]int{}}
}

func (w *wiring) addonStartRetry() {
	if w.p.addonV3Host != nil {
		w.p.addonV3Workers = append(w.p.addonV3Workers, newAddonStartRetry(w.p).run)
	}
}

func (r *addonStartRetry) run(ctx context.Context) { pace.Tick(ctx, addonRetryEvery, r.round) }

// round starts each addon whose wait is over, and tells the admin of one that has none left.
func (r *addonStartRetry) round(ctx context.Context) {
	if r.p.addonsMoving() { // the host is told of nothing until each addon has gone over or stopped
		return
	}
	addons, err := r.p.st.Q.ListMovedAddonsNotStarted(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.p.log.Error("addons v3: the addons to start again after the move are not known", "err", err)
		}
		return
	}
	for _, a := range addons {
		tried := r.tried[a.Iid]
		switch {
		case ctx.Err() != nil:
			return
		case tried > len(addonRetryAfter):
			continue
		case tried == len(addonRetryAfter):
			r.p.tellAdminOfMove(ctx, "start/"+a.Iid, func(lang string) string { return movedStartText(lang, a) })
		case r.p.now().Before(time.Unix(a.FailedAt, 0).Add(addonRetryAfter[tried])):
			continue
		default:
			r.p.log.Info("addons v3: an addon that did not start after the move is started again", "addon", a.Iid, "try", tried+1)
			if err := r.p.startMovedAddon(ctx, a.Iid); err != nil {
				r.p.log.Error("addons v3: an addon is not started again after the move", "addon", a.Iid, "err", err)
			}
		}
		r.tried[a.Iid]++
	}
}

// startMovedAddon starts iid again, unless the admin or the addon has moved on by now.
func (p *Panel) startMovedAddon(ctx context.Context, iid string) error {
	return p.startByItself(ctx, iid, func(ctx context.Context, q *db.Queries) (bool, error) { return movedNotStarted(ctx, q, iid) })
}

// movedNotStarted: iid went over to v3 and has not come up (ListMovedAddonsNotStarted).
func movedNotStarted(ctx context.Context, q *db.Queries, iid string) (bool, error) {
	waits, err := q.ListMovedAddonsNotStarted(ctx)
	return slices.ContainsFunc(waits, func(a db.ListMovedAddonsNotStartedRow) bool { return a.Iid == iid }), err
}

// startByItself starts the stopped iid as the admin would, when waits still says so in the transaction.
func (p *Panel) startByItself(ctx context.Context, iid string, waits func(ctx context.Context, q *db.Queries) (bool, error)) error {
	var was v3auth.Install
	var apply *v3auth.HostApply
	var tookBot bool
	err := p.addonStartTx(ctx, func(ctx context.Context, q *db.Queries) error {
		apply = nil // of a try the database did not take
		if due, err := waits(ctx, q); err != nil || !due {
			return err
		}
		card, err := p.AddonGrants.Card(ctx, q, iid)
		if err != nil {
			return err
		}
		was = card.Install
		started, took, err := p.BotHolder.Start(ctx, q, p.AddonGrants, was, 0)
		apply, tookBot = &started, took
		return err
	})
	if err != nil || apply == nil {
		return err
	}
	defer p.BotHolder.Look()
	host := p.watchedHost()
	refused := host.Apply(ctx, *apply)
	if refused == nil || ctx.Err() != nil { // a panel that stops here writes want.json as it starts
		return nil
	}
	var undone bool
	err = p.addonStartTx(ctx, func(ctx context.Context, q *db.Queries) (err error) {
		undone, err = p.BotHolder.UndoStart(ctx, q, p.AddonGrants, was, tookBot, 0)
		return err
	})
	if err == nil && undone {
		err = host.Retract(ctx, iid)
	}
	return errors.Join(refused, err)
}

func (p *Panel) addonStartTx(ctx context.Context, fn func(ctx context.Context, q *db.Queries) error) error {
	ctx, cancel := context.WithTimeout(ctx, addonRetryTime)
	defer cancel()
	return p.st.Tx(ctx, func(q *db.Queries) error { return fn(ctx, q) })
}

// movedStartText is the message in Telegram HTML of an addon the panel starts no more.
func movedStartText(lang string, a db.ListMovedAddonsNotStartedRow) string {
	w := textutil.ByLang(lang, addonHostRu, addonHostEn)
	lines := []string{w.movedFailed, w.named(a.Iid, a.FailedVersion)}
	lines = append(lines, w.reasons(lang, v3auth.StartFailure{Code: a.FailedCode, Error: a.FailedError})...)
	return strings.Join(append(lines, fmt.Sprintf(w.movedTried, len(addonRetryAfter)), w.startAgain), "\n")
}
