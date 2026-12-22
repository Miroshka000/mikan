package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/v3auth"
)

// What the panel tells an addon by itself (§12.3): its grant changed, its settings were saved, an
// update has to move its data. It keeps no such item. Each is due by what the database has of the
// installation against what the addon has seen of it, so a restart of the panel loses none, and
// whoever changes a grant or saves settings sends nothing.

const (
	// lookEvery is how often Run looks for what is due to the addons that poll the lane: one that
	// begins to, the build of an update above all, hears within it.
	lookEvery = 5 * time.Second
	// newsDeadline is how long an addon has to take in a change: it makes the handshake anew, or
	// reads its settings.
	newsDeadline = 30 * time.Second
	// retryPause is how long an item the addon failed waits to go to it again (inbox.yaml,
	// lifecycle.migrate).
	retryPause = 30 * time.Second
	// newsTries is how often an addon gets one change, when it asks for it again (error.retry).
	newsTries = 3
	// storeTimeout bounds one try to store what came of an item, once the panel stops as well.
	storeTimeout = 5 * time.Second
)

// notice is an item the panel derives from its database for the addon of iid.
type notice struct {
	iid  string
	item Request
	// settle stores what came of the item and gives how it stands then.
	settle func(ctx context.Context, r reply) (standing, error)
}

// reply is what came of an item the addon had.
type reply struct {
	// failure is the addon's, nil once it took the item in. An addon that did not answer by the
	// deadline is silent, and its failure is addon_timeout.
	failure *AnswerError
	silent  bool
	at      time.Time // when the addon answered, or its deadline passed
	// times is how often the addon has had the item since the panel started, this one included.
	times int
}

// standing is what is left to do about an item the addon had.
type standing int

const (
	settled standing = iota // the database has it due no more
	again                   // it goes again retryPause after the answer
	over                    // it goes no more before the panel starts anew
)

// try is an item the addon had that is due still.
type try struct {
	id    string
	times int
	after time.Time // when it may go again; zero: not in this run of the panel
}

// tryKey is a kind of item of an installation.
type tryKey struct{ iid, kind string }

func (n notice) key() tryKey { return tryKey{n.iid, n.item.Kind} }

// settleOnce tries to store what came of n within storeTimeout, which a panel that stops does not
// cut short: what the addon answered holds all the same.
func (n notice) settleOnce(ctx context.Context, r reply) (standing, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	return n.settle(ctx, r)
}

// Run tells the addons what the database has for them (grant.changed, settings.changed,
// lifecycle.migrate) until ctx ends, and returns once the items on their way have ended. It asks
// the database about the installations that poll the lane alone, and about none when none does.
func (c *Control) Run(ctx context.Context) {
	var sent sync.WaitGroup
	defer sent.Wait()
	for {
		for _, n := range c.look(ctx) {
			sent.Go(func() {
				more := c.tell(ctx, n)
				c.release(n.iid)
				if more {
					c.Wake()
				}
			})
		}
		if !c.rest(ctx, c.news) {
			return
		}
	}
}

// Wake makes Run look at once rather than within 5 seconds. Whoever changed a grant or saved
// settings may call it when that has committed.
func (c *Control) Wake() {
	select {
	case c.news <- struct{}{}:
	default:
	}
}

// rest waits lookEvery, or less when wake says so; false: ctx ended.
func (c *Control) rest(ctx context.Context, wake <-chan struct{}) bool {
	due := make(chan struct{})
	timer := c.clock.AfterFunc(lookEvery, func() { close(due) })
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wake:
	case <-due:
	}
	return true
}

// look is what goes to the addons now, an item each, as the lane holds one.
func (c *Control) look(ctx context.Context) []notice {
	live := c.untold(c.inbox.LiveOn(laneControl))
	if len(live) == 0 {
		return nil
	}
	due, err := c.store.ControlDue(ctx, live)
	if err != nil {
		if ctx.Err() == nil {
			c.log.Error("look for what the addons are to be told", "err", err)
		}
		return nil
	}
	notices := make([][]notice, len(due))
	for i, d := range due {
		notices[i] = c.notices(d)
	}
	return c.choose(live, notices)
}

// untold are those of iids nothing of Run's is on its way to.
func (c *Control) untold(iids []string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.DeleteFunc(iids, func(iid string) bool { return c.telling[iid] })
}

// choose is the first of due to each addon that may go now. Its installation is out of the looks
// that follow until release: the database has the item due till its outcome is stored. What is
// remembered of an item goes when it is due no more to one of live, so an installation removed and
// installed anew, whose revs start over, has had none.
func (c *Control) choose(live []string, due [][]notice) []notice {
	c.mu.Lock()
	defer c.mu.Unlock()
	ids := map[tryKey]string{}
	for _, notices := range due {
		for _, n := range notices {
			ids[n.key()] = n.item.ID
		}
	}
	maps.DeleteFunc(c.tries, func(k tryKey, t try) bool { return ids[k] != t.id && slices.Contains(live, k.iid) })
	now := c.clock.Now()
	var next []notice
	for _, notices := range due {
		if i := slices.IndexFunc(notices, func(n notice) bool { return c.mayGo(n, now) }); i >= 0 {
			next = append(next, notices[i])
			c.telling[notices[i].iid] = true
		}
	}
	return next
}

func (c *Control) release(iid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.telling, iid)
}

// mayGo: the addon has not had n, or it is time for it to have it again. Under c.mu.
func (c *Control) mayGo(n notice, now time.Time) bool {
	t, had := c.tries[n.key()]
	return !had || (!t.after.IsZero() && !now.Before(t.after))
}

// notices are the items of what is due, in the order they go: the move of the data first, as the
// addon has nothing to do with the rest until its data are its own. An item keeps its id however
// often it goes.
func (c *Control) notices(d v3auth.ControlDue) []notice {
	var due []notice
	if d.MigrateFrom != "" {
		due = append(due, c.moveOf(d))
	}
	if d.GrantRev > 0 {
		due = append(due, newsOf(d.IID, "grant.changed", d.GrantRev, c.store.GrantSeen))
	}
	if d.SettingsRev > 0 {
		due = append(due, newsOf(d.IID, "settings.changed", d.SettingsRev, c.store.SettingsSeen))
	}
	return due
}

// newsOf is the news of kind that iid's grant or settings are of rev now, which seen stores as
// known to the addon. It goes once (inbox.yaml): an addon that took it in, or failed it for good,
// has had it. One that asks for it again gets it newsTries times; one that did not answer may
// have taken it in and gets it once more when the panel starts anew.
func newsOf(iid, kind string, rev int64, seen func(ctx context.Context, iid string, rev int64) error) notice {
	at := strconv.FormatInt(rev, 10)
	settle := func(ctx context.Context, r reply) (standing, error) {
		switch {
		case r.silent:
			return over, nil
		case r.failure == nil || !r.failure.Retry:
			return settled, seen(ctx, iid, rev)
		case r.times < newsTries:
			return again, nil
		}
		return over, nil
	}
	return notice{iid: iid, settle: settle, item: Request{ID: kind + "_" + at, Lane: laneControl, Kind: kind, Deadline: newsDeadline,
		Body: json.RawMessage(`{"rev":` + at + `}`), Yields: true}}
}

// moveOf is the move of the addon's data to the build that runs (lifecycle.migrate), which the
// approval of that build names. The database counts its failures, no answer among them, and has
// it due until it is done or there are v3auth.MigrateFailuresMax; one the addon does not want to
// try again is as many.
func (c *Control) moveOf(d v3auth.ControlDue) notice {
	settle := func(ctx context.Context, r reply) (standing, error) {
		if r.failure == nil {
			return settled, c.store.Migrated(ctx, d.IID, d.MigrateFrom, d.MigrateTo)
		}
		failures, err := c.store.MigrationFailed(ctx, v3auth.MigrationFailure{IID: d.IID, From: d.MigrateFrom, To: d.MigrateTo,
			Code: r.failure.Code, Final: !r.silent && !r.failure.Retry})
		switch {
		case err != nil:
			return over, err
		case failures >= v3auth.MigrateFailuresMax:
			return settled, nil
		}
		return again, nil
	}
	// Two strings: nothing of it fails to encode.
	body, _ := json.Marshal(struct {
		From string `json:"from"`
		To   string `json:"to"`
	}{d.MigrateFrom, d.MigrateTo})
	return notice{iid: d.IID, settle: settle, item: Request{ID: migrateKind + "_" + strconv.FormatInt(d.ApprovedAt.Unix(), 10),
		Lane: laneControl, Kind: migrateKind, Body: body, Yields: true}}
}

// tell gives an addon its item and stores what came of it. It says whether something may be due to
// the addon at once: once it had the item, and when another process of it took over, which waits
// for what is due to it. Otherwise the addon never had the item, which is due as before: it stopped
// polling, the item gave its place to an admin's, or the panel stops.
func (c *Control) tell(ctx context.Context, n notice) bool {
	a, err := c.inbox.Call(ctx, n.iid, n.item)
	r := reply{failure: a.Error, silent: errors.Is(err, ErrTimeout), at: c.clock.Now(), times: c.triesOf(n) + 1}
	if err != nil && !r.silent {
		return errors.Is(err, errReplaced)
	}
	if r.silent {
		r.failure = &AnswerError{Code: string(addonauth.CodeAddonTimeout)}
	}
	stands := c.record(ctx, n, r)
	if r.failure != nil {
		c.log.Warn("an addon failed an item of the panel", "addon", n.iid, "item", n.item.ID, "code", r.failure.Code, "again", stands == again)
	}
	c.keep(n, r, stands)
	return true
}

// record stores what came of n and gives how it stands then. Until the database has it nobody else
// knows: there a move of the data that is done is due still, and one that failed has no failure. So
// a database that does not take it is tried again every lookEvery, and Run has nothing else for the
// addon meanwhile. A panel that stops ends it with the try at hand, or one more: what is not stored
// by then is due once it starts anew.
func (c *Control) record(ctx context.Context, n notice, r reply) standing {
	for {
		stands, err := n.settleOnce(ctx, r)
		if err == nil {
			return stands
		}
		c.log.Error("store what an addon was told", "addon", n.iid, "item", n.item.ID, "err", err)
		if ctx.Err() != nil {
			return over
		}
		c.rest(ctx, nil)
	}
}

// triesOf is how often the addon has had n since the panel started.
func (c *Control) triesOf(n notice) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tries[n.key()].times
}

// keep remembers how n stands after r, unless the database knows.
func (c *Control) keep(n notice, r reply, stands standing) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stands == settled {
		delete(c.tries, n.key())
		return
	}
	t := try{id: n.item.ID, times: r.times}
	if stands == again {
		t.after = r.at.Add(retryPause)
		c.clock.AfterFunc(t.after.Sub(c.clock.Now()), c.Wake)
	}
	c.tries[n.key()] = t
}
