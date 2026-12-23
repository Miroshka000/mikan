package app

import (
	"context"
	"path/filepath"

	"mikan/internal/panel/addons/activity"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/uiserve"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/api"
	"mikan/internal/panel/audit"
)

// addonUIDir is the folder of the files of the addons' page bundles in the data directory
// (§8.6: data/panel/addons/v3/ui on the host), each by the sha256 of its contents.
const addonUIDir = "addons/v3/ui"

// addonsV3 wires what the addon listener checks an addon of protocol v3 against (spec §5, §6):
// its tokens and rate, the objects of its grant, the idempotency keys and budgets of its
// mutations, and the inbox its work comes through. The host of addons v3 tells the panel what it
// runs through Panel.AddonHost, and hears of every handshake. The grants change through
// Panel.AddonGrants; its hooks tell what is outside the database of a change once it commits
// (addonHooks), each part once it runs: a suspension ends in the database first, which every
// request and handshake reads.
func (w *wiring) addonsV3() {
	st, now := w.st, w.o.Now
	limiter := v3auth.NewLimiter()
	w.p.AddonHost = v3store.NewHostTable()
	installs := v3store.NewInstalls(st.Q, w.p.AddonHost)
	w.addonHost(installs)
	feed, runtimes, access := v3store.NewFeed(st), v3store.NewRuntimes(st.Q), v3store.NewObjectAccess(st.Q)
	objects := v3auth.NewObjectResolver(v3auth.ObjectStores{
		Access: access, Subscriptions: v3store.NewSubscriptions(st.Q, now),
		Events: feed, Chats: v3store.NewChats(st.Q), Handles: v3store.NewHandles(st.Q),
	}, now)
	w.p.addonActivity = activity.NewRecorder(st.Q, w.o.Log, now)
	if w.o.AddonsV3 {
		w.p.addonV3Workers = append(w.p.addonV3Workers, w.p.addonActivity.Run)
	}
	grantees := w.addonInbox(feed, objects, runtimes)
	w.botHolder()
	w.botNotices(feed)
	w.addonEgress()
	w.addonNetFetch()
	w.p.AddonGrants = v3store.NewGrants(w.p.addonHooks(), w.p.AddonHost, now)
	w.addonOutcomes()
	w.deps.AddonGrants = w.p.AddonGrants
	w.addonSecrets()
	w.deps.AddonSettings = v3settings.New(st, w.p.AddonGrants, w.p.AddonSecrets, w.p.settledAddon(), now)
	w.deps.AddonInstalls = w.addonInstalls()
	w.p.AddonPayments = v3pay.New(v3pay.Deps{Store: v3store.NewPayments(st.Q, w.p.AddonHost), Tx: st.Tx, Secrets: w.p.AddonSecrets,
		Inbox: w.p.AddonInbox, Reads: w.p.addonActivity, Log: w.o.Log, Now: now})
	w.deps.AddonPayments, w.deps.AddonSettings.Verifier = w.p.AddonPayments, w.p.AddonPayments
	w.addonAlerts()
	w.addonChats()
	w.p.AddonTokens = v3auth.NewTokens(installs, w.p.AddonGrants, v3store.NewTokens(st), v3store.NewInteractions(st.Q), limiter, now)
	grantees.Tokens = w.p.AddonTokens
	if w.p.addonV3Host != nil {
		w.p.AddonTokens.ObserveHandshakes(w.p.watchedHost())
	}
	w.deps.AddonGate = &api.AddonGate{
		Peers: w.p.AddonHost, Tokens: w.p.AddonTokens, Limits: limiter, Objects: objects,
		Idempotency: v3store.NewIdempotency(st.Q), Budgets: v3store.Budgets{}, Exhausted: w.p.addonCallExhausted, Tx: st.Tx,
		Access: access, Journal: audit.Journal{}, Activity: w.p.addonActivity, Handles: v3store.NewHandles(st.Q),
		Inbox: w.p.AddonInbox, Runtimes: runtimes, NetFetch: w.p.addonFetches,
		Secrets: v3secrets.NewUses(w.p.AddonSecrets, w.deps.AddonSettings, w.p.AddonInbox, now, w.p.tellAdminOfFailedChecks),
	}
	if w.p.BotHolder != nil {
		w.deps.AddonGate.Given = w.p.BotHolder.Credits()
		w.deps.AddonGate.Holding = func(ctx context.Context) (string, error) { return holder.Slot(ctx, w.set) }
	}
	w.addonEgressLog()
	if w.o.DataDir != "" {
		w.p.addonUI = v3store.NewUIBundles(st, filepath.Join(w.o.DataDir, addonUIDir), now)
		w.deps.AddonGate.UIBundles = w.p.addonUI
		if w.o.AddonsV3 {
			w.p.frames = uiserve.New(uiserve.Deps{Installs: installs, Bundles: w.p.addonUI, Secrets: w.set, Origins: w.o.addonsOrigins(), Log: w.o.Log, Now: now})
			w.deps.AddonPages = &api.AddonPages{Installs: installs, Frames: w.p.frames, Handles: v3store.NewHandles(st.Q)}
		}
	}
}
