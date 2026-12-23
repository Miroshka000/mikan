package app

import (
	"context"
	"time"

	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/subsrc"
)

// What only grows is cut here, every ten minutes with the rest of the housekeeping. The
// hourly traffic is cut by the node syncer, which writes it.
const (
	// trafficDailyKeep: the dashboard shows 30 days and the month's top; a year back is
	// there for the admin's own reports.
	trafficDailyKeep = 400 * 24 * time.Hour
	// auditKeep is how long the admin's journal reaches back.
	auditKeep = 180 * 24 * time.Hour
	// paymentTrafficKeep outlasts the longest renewal window (domain.PaymentAccessMaxDays).
	paymentTrafficKeep = 30 * 24 * time.Hour
	// addonUpdatesKeep: Telegram keeps an update no bot took for a day itself.
	addonUpdatesKeep = 24 * time.Hour
	// removalsPerRound bounds the inactive subscriptions one round removes: rules turned on
	// over years of them go over a few rounds, each removal a short transaction of its own.
	removalsPerRound = 200
)

// maintain forgets what is too old to matter (daily traffic, the subscriptions' request log
// and the apps' problem reports by their retention settings, the audit journal, the feed of
// events with the addons' expired values and the bot's updates no addon took, what the
// tables of addons v3 keep past its term and the files of page bundles nothing refers to,
// devices nobody has used for 90 days: their keys burn), folds each client's rows of
// connection changes into one (sub_conn_users), moves the subscriptions' lifecycle on,
// tells of the terms and the traffic that run out, and ends the developer modes of addons past
// their term.
func (p *Panel) maintain(ctx context.Context) {
	now := p.now()
	if err := p.st.Q.PrunePaymentAccessTraffic(ctx, now.Add(-paymentTrafficKeep).Unix()); err != nil {
		p.log.Error("prune payment access traffic", "err", err)
	}
	if err := p.st.Q.PruneTrafficDaily(ctx, now.Add(-trafficDailyKeep).Unix()/86400); err != nil {
		p.log.Error("prune daily traffic", "err", err)
	}
	if err := p.st.Q.PruneNodeTrafficDaily(ctx, now.Add(-trafficDailyKeep).Unix()/86400); err != nil {
		p.log.Error("prune daily node traffic", "err", err)
	}
	if _, err := p.st.Q.PruneUserSites(ctx, domain.SiteDay(now.AddDate(0, 0, -domain.DetailDays(ctx, settings.New(p.st.Q))))); err != nil {
		p.log.Error("prune user sites", "err", err)
	}
	if _, err := subsrc.PruneLog(ctx, p.st.Q, settings.New(p.st.Q), now); err != nil {
		p.log.Error("prune subscription request log", "err", err)
	}
	if _, err := subsrc.PruneReports(ctx, p.st.Q, settings.New(p.st.Q), now); err != nil {
		p.log.Error("prune problem reports", "err", err)
	}
	if _, err := p.st.Q.PruneAudit(ctx, now.Add(-auditKeep).Unix()); err != nil {
		p.log.Error("prune audit log", "err", err)
	}
	if n, err := p.devices.ForgetIdle(ctx); err != nil {
		p.log.Error("forget idle devices", "err", err)
	} else if n > 0 {
		p.log.Info("forgot idle devices", "count", n)
	}
	if n, err := p.devices.ExpireExtra(ctx); err != nil {
		p.log.Error("expire bought device places", "err", err)
	} else if n > 0 {
		p.log.Info("bought device places ended with their term", "subscriptions", n)
	}
	if err := p.devices.Prune(ctx); err != nil {
		p.log.Error("prune device pauses and unbinds", "err", err)
	}
	if _, err := p.st.Q.CompactSubConnUsers(ctx); err != nil {
		p.log.Error("compact the clients' counts of connection changes", "err", err)
	}
	p.lifecycle(ctx)
	// After the lifecycle: a term the next tariff took over from is not over.
	p.tellNotices(ctx)
	p.expireDevModes(ctx)
	// Last, as a backlog after a long stop must not hold the lifecycle back.
	p.pruneAddonData(ctx, now)
	if err := v3store.Sweep(ctx, p.st.Q, now); err != nil {
		p.log.Error("sweep the addons v3 tables", "err", err)
	}
	if p.addonUI != nil {
		if err := p.addonUI.SweepFiles(ctx); err != nil {
			p.log.Error("sweep the files of the addons' page bundles", "err", err)
		}
	}
}

// tellNotices tells the feed of events of the terms and the traffic that run out and forgets
// what it told long ago.
func (p *Panel) tellNotices(ctx context.Context) {
	if n, err := p.notices.Round(ctx); err != nil {
		p.log.Error("tell of the terms and the traffic that run out", "told", n, "err", err)
	}
	if err := p.notices.Prune(ctx); err != nil {
		p.log.Error("prune the notices told", "err", err)
	}
}

// pruneAddonData forgets what addons of every protocol leave: the values of their store past
// their term, which reads skip already, the bot's updates no addon took, who came with a link code
// past its term and the events of the feed older than a week.
func (p *Panel) pruneAddonData(ctx context.Context, now time.Time) {
	if _, err := p.addonKV.Prune(ctx); err != nil {
		p.log.Error("prune the addons' values", "err", err)
	}
	if _, err := p.st.Q.PruneAddonUpdates(ctx, now.Add(-addonUpdatesKeep).Unix()); err != nil {
		p.log.Error("prune the bot's updates no addon took", "err", err)
	}
	if err := p.st.Q.PruneTgLinkUses(ctx, now.Unix()); err != nil {
		p.log.Error("prune the used link codes", "err", err)
	}
	if _, err := feed.Prune(ctx, p.st.Q, now); err != nil {
		p.log.Error("prune the feed of events", "err", err)
	}
}

// expireDevModes ends the owner's developer modes of addons v3 past their 7 days (spec §2.8): the
// grants approved in one refuse by their own end since then, and here they are suspended, so the
// admin sees it and the host stops the addon. It runs with the listener of addons off as well: a
// mode left on in the database is over all the same.
func (p *Panel) expireDevModes(ctx context.Context) {
	var ended []v3store.EndedDevGrant
	err := p.st.Tx(ctx, func(q *db.Queries) error {
		var err error
		ended, err = p.AddonGrants.ExpireDevModes(ctx, q)
		return err
	})
	if err != nil {
		p.log.Error("end the developer modes of addons past their term", "err", err)
		return
	}
	if len(ended) == 0 {
		return
	}
	p.log.Info("the developer mode of addons is over: the grants approved in it are suspended", "installations", len(ended))
	if failed, err := p.AddonGrants.AfterDevModeEnd(ctx, ended); err != nil {
		p.log.Warn("addons not stopped at the end of the developer mode", "addons", failed, "err", err)
	}
}

// lifecycle is the housekeeping's round of the subscriptions' lifecycle (domain/lifecycle.go):
// the terms that wait for their first connection keep their clocks still, the next tariffs
// take over from the terms that end before the next round (domain.SwitchAhead: this round is
// ten minutes from it), and the subscriptions inactive long enough go by the admin's rules.
func (p *Panel) lifecycle(ctx context.Context) {
	if _, err := p.users.SlideWaiting(ctx); err != nil {
		p.log.Error("hold the waiting terms", "err", err)
	}
	if n, err := p.users.SwitchDue(ctx); err != nil {
		p.log.Error("switch to the next tariffs", "switched", n, "err", err)
	} else if n > 0 {
		p.log.Info("switched to the next tariffs", "subscriptions", n)
	}
	rules, err := domain.LoadLifecycle(ctx, p.Settings)
	if err != nil {
		p.log.Error("read the lifecycle rules", "err", err)
		return
	}
	if n, err := p.users.RemoveInactive(ctx, rules.Removal, removalsPerRound); err != nil {
		p.log.Error("remove inactive subscriptions", "removed", n, "err", err)
	} else if n > 0 {
		p.log.Info("removed inactive subscriptions", "count", n, "days", rules.Removal.Days)
	}
}
