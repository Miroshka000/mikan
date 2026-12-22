package app

import (
	"context"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
)

// addonInbox makes the inbox of the addons of protocol v3 (spec §12.3): the lanes in memory, the
// events lane over feed by the objects of each grant, the control lane with what the panel tells
// an addon by itself, and how the installations do by all of it (§12.4). The polls read their
// credential again through the grantees it gives. Their token service the caller sets before the
// first request: the tokens go by the grants, and the grants tell the inbox of a suspension.
func (w *wiring) addonInbox(feed *v3store.Feed, objects *v3auth.StoreObjectResolver, runtimes *v3store.Runtimes) *inbox.TokenGrantees {
	p, clock, log := w.p, inbox.SystemClock{}, w.o.Log
	grantees := &inbox.TokenGrantees{}
	p.AddonInbox = inbox.New(clock, grantees, map[string]inbox.LaneSource{"events": inbox.NewEventLane(feed, objects, clock, log)})
	p.AddonControl = inbox.NewControl(p.AddonInbox, runtimes, clock, log)
	// What the host finds wrong with a container comes with the reconciler of its files (step 6).
	p.AddonHealths = inbox.NewHealths(p.AddonInbox, runtimes, nil, clock)
	w.deps.AddonControl = p.AddonControl
	if w.o.AddonsV3 {
		hub := w.hub
		p.addonV3Workers = append(p.addonV3Workers, p.AddonControl.Run, func(ctx context.Context) { inbox.FollowEvents(ctx, p.AddonInbox, hub) })
	}
	return grantees
}
