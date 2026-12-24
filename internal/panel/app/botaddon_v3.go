package app

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3migrate"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/tgate"
)

const (
	// officialBotEvery is how often the panel looks whether anybody answers in the bot.
	officialBotEvery = time.Minute
	// officialBotAgain is how long the official bot waits after the host did not take it or bring it up, and how
	// often the log says why it is not there.
	officialBotAgain = time.Hour
	// officialBotLookup bounds the reading of the catalog.
	officialBotLookup = 30 * time.Second
	// officialBotMajor begins the versions this panel installs by itself (official/telegram.yaml, addon.major).
	officialBotMajor = "3."
)

// botKeeper has the official bot of v3 answer where the bot is on and no addon does (§16.3): it installs it
// from the catalog, with no more than the ceiling, starts it again when the host did not bring it up, and gives it
// the bot once it runs. What the admin decided about it stands: one he removed, stopped or suspended is left as it
// is, one that waits for his consent waits, and nothing is done once he removed it from the bot (AutoBotKey).
//
// Where the host runs no addons v3 the official bot of v2 is installed (botAddon). Its state is that of one
// worker.
type botKeeper struct {
	p         *Panel
	installer *v3install.Service
	refused   time.Time // when the host last did not take it
	told      string    // the code of what the log said last, at toldAt
	toldAt    time.Time
}

func (w *wiring) botKeeper() {
	p := w.p
	if p.addonV3Host == nil {
		return
	}
	p.botKeeper = &botKeeper{p: p, installer: w.deps.AddonInstaller}
	p.addonV3Workers = append(p.addonV3Workers, func(ctx context.Context) { pace.Tick(ctx, officialBotEvery, p.botKeeper.round) })
}

func (b *botKeeper) round(ctx context.Context) {
	if !b.p.addonReader.RunsV3() || b.p.addonsMoving() {
		return
	}
	if err := b.act(ctx); err != nil && ctx.Err() == nil {
		b.tell(err)
	}
}

// tell logs why nobody answers in the bot, each reason once in officialBotAgain.
func (b *botKeeper) tell(err error) {
	code, now := v3migrate.Code(err), b.p.now()
	if code == b.told && now.Sub(b.toldAt) < officialBotAgain {
		return
	}
	b.told, b.toldAt = code, now
	b.p.log.Warn("addons v3: the panel cannot have the official bot answer in the bot", "code", code, "err", err)
}

func (b *botKeeper) act(ctx context.Context) error {
	if held, err := b.p.runsBotOfV2(ctx); err != nil || held {
		return err
	}
	step, iid, err := b.next(ctx, b.p.st.Q)
	if err != nil {
		return err
	}
	switch step {
	case officialInstall:
		return b.install(ctx)
	case officialStart:
		return b.p.startByItself(ctx, iid, func(ctx context.Context, q *db.Queries) (bool, error) { return b.still(ctx, q, step, iid) })
	case officialTake:
		return b.take(ctx, iid)
	}
	return nil
}

// runsBotOfV2: an addon of v2 answers in the bot. One the host runs no more does not, though the bot stays its
// after the move to v3 (v3migrate.Mover.Holder).
func (p *Panel) runsBotOfV2(ctx context.Context) (bool, error) {
	st, err := p.Addons.State()
	if err != nil {
		return false, err
	}
	return st.Adapters[p.AddonsAPI.Slot(ctx)].Status == "running", nil
}

// officialStep is what is to be done about the official bot.
type officialStep int

const (
	officialRest officialStep = iota
	officialInstall
	officialStart
	officialTake
)

// next is what is to be done by q, and the installation of the official bot. An addon of v2 that has the bot counts
// as none.
func (b *botKeeper) next(ctx context.Context, q *db.Queries) (officialStep, string, error) {
	set := settings.New(q)
	if on, _, err := settings.Get[bool](ctx, set, tgate.KeyEnabled); err != nil || !on {
		return officialRest, "", err
	}
	if auto, err := holder.Auto(ctx, q); err != nil || !auto {
		return officialRest, "", err
	}
	held, err := holder.Slot(ctx, set)
	if err != nil {
		return officialRest, "", err
	}
	if _, err := v3store.NewBotUpdates(q).Holder(ctx, held, ""); errors.Is(err, v3auth.ErrNotFound) {
		held = ""
	} else if err != nil {
		return officialRest, "", err
	}
	bot, err := q.GetOfficialAddon(ctx, addons.OfficialBotRef)
	switch {
	case errors.Is(err, sql.ErrNoRows) && held == "":
		return officialInstall, "", nil
	case errors.Is(err, sql.ErrNoRows):
		return officialRest, "", nil
	case err != nil:
		return officialRest, "", err
	case held == "" && bot.HoldsBot && bot.State == string(v3auth.InstallRunning):
		return officialTake, bot.Iid, nil
	case held != "" && held != bot.Iid || !b.failed(bot):
		return officialRest, "", nil
	}
	// One of the move is started by another worker, which gives up in the end and tells the admin so.
	if moved, err := movedNotStarted(ctx, q, bot.Iid); err != nil || moved {
		return officialRest, "", err
	}
	return officialStart, bot.Iid, nil
}

// failed: the host did not bring up the build the panel approved by itself, long enough ago to try again.
func (b *botKeeper) failed(bot db.GetOfficialAddonRow) bool {
	why := v3auth.StopReason(bot.StateReason)
	return bot.State == string(v3auth.InstallStopped) && (why == v3auth.StopStartFailed || why == v3auth.StopHostRefused) &&
		bot.Approval == string(v3auth.ApprovedAutoInstall) && !b.p.now().Before(time.Unix(bot.UpdatedAt, 0).Add(officialBotAgain))
}

// still: step is to be done about iid by q, in a transaction that is about to.
func (b *botKeeper) still(ctx context.Context, q *db.Queries, step officialStep, iid string) (bool, error) {
	now, at, err := b.next(ctx, q)
	return now == step && at == iid, err
}

// errBotSettled: the official bot is not to be installed any more.
var errBotSettled = errors.New("app: the admin has decided about the bot meanwhile")

func (b *botKeeper) install(ctx context.Context) error {
	p := b.p
	if p.now().Sub(b.refused) < officialBotAgain {
		return nil
	}
	found, err := b.find(ctx)
	if err != nil {
		return err
	}
	bot, err := v3migrate.AutoInstall(found.Verified, found.Indexes, p.addonReader.HostFeatures())
	if err != nil {
		return err
	}
	iid, waits, err := b.installer.AutoInstall(ctx, bot, b.missing)
	switch {
	case errors.Is(err, errBotSettled):
		return nil
	case errors.Is(err, v3install.ErrHostFailed), errors.Is(err, v3auth.ErrHostOutdated):
		b.refused = p.now()
		return err
	case err != nil:
		return err
	case waits:
		p.log.Warn("addons v3: the official bot needs more than the panel gives it by itself, and waits for the admin", "addon", iid, "version", found.Version)
	default:
		p.log.Info("addons v3: installing the official bot", "addon", iid, "version", found.Version)
	}
	return nil
}

// missing refuses with errBotSettled when the official bot is not to be installed by q any more.
func (b *botKeeper) missing(ctx context.Context, q *db.Queries) error {
	if due, err := b.still(ctx, q, officialInstall, ""); err != nil || due {
		return err
	}
	return errBotSettled
}

// find is the latest version of officialBotMajor in the catalog.
func (b *botKeeper) find(ctx context.Context) (v3index.Found, error) {
	ctx, cancel := context.WithTimeout(ctx, officialBotLookup)
	defer cancel()
	catalog := v3index.Place{Kind: v3auth.SourceCatalog}
	found, err := b.p.addonIndex.Lookup(ctx, addons.OfficialBotRef, "", catalog)
	if err != nil || strings.HasPrefix(found.Version, officialBotMajor) {
		return found, err
	}
	for _, index := range found.Indexes {
		doc, listed := index.Docs[addons.OfficialBotRef]
		if !listed {
			continue
		}
		for _, v := range doc.NewestFirst() {
			if strings.HasPrefix(v.Version, officialBotMajor) {
				return b.p.addonIndex.Lookup(ctx, addons.OfficialBotRef, v.Version, catalog)
			}
		}
	}
	return v3index.Found{}, v3trust.ErrNotListed
}

// take gives the bot to iid, the official bot that runs.
func (b *botKeeper) take(ctx context.Context, iid string) error {
	p := b.p
	var from string
	taken := false
	err := p.addonStartTx(ctx, func(ctx context.Context, q *db.Queries) error {
		if err := q.LockAddonInstalling(ctx); err != nil {
			return err
		}
		due, err := b.still(ctx, q, officialTake, iid)
		if err == nil && due {
			from, err = p.BotHolder.Take(ctx, q, iid, 0)
		}
		taken = err == nil && due
		return err
	})
	if err != nil || !taken {
		return err
	}
	p.log.Info("addons v3: the official bot answers in the bot now", "addon", iid)
	p.AddonGrants.AfterChange()
	p.wakeAddons()
	return p.BotHolder.Moved(ctx, from)
}
