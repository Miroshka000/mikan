package v3migrate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"net/netip"
	"sync/atomic"
	"time"

	"mikan/internal/pace"
	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store/db"
	"mikan/internal/panel/webhooks"
)

const (
	// planEvery is how often the panel looks whether the host has put another plan there.
	planEvery = 2 * time.Second
	// againEvery is how often it asks the host for a plan it waits for, and tries again what failed for a
	// cause of this server.
	againEvery = 10 * time.Minute
	// planAge is how old a plan is when the panel asks for another by itself, for what this one is wrong in:
	// the catalog may have a better version by then.
	planAge = 24 * time.Hour
	// tellAfter is how many times a plan is asked for in vain before the admin hears of it.
	tellAfter = 2
)

// roundAgain is the pause before another try at what the database or the disk did not take.
var roundAgain = pace.Backoff{Base: time.Second, Max: againEvery}

// Host is the host of addons v3 as a Runner asks it to act (v3host.Host).
type Host interface {
	// Release lets want.json be written: the database has every installation there is.
	Release()
	// WriteWant writes it and gives its gen.
	WriteWant(ctx context.Context) (int64, error)
}

// RunnerDeps are what a Runner works with. All are required.
type RunnerDeps struct {
	Mover *Mover
	// Dir is addons/ of the panel's data directory, where the host puts its plan and finds the mark.
	Dir string
	// Catalog is whose documents a plan is proved by, and Take gives the panel's own index of it those of
	// the plan (v3index.Index.Take).
	Catalog v3trust.Origin
	Take    func(v3index.GivenCatalog) error
	Host    Host
	// Wake has the host look at the mark (hostchan.Channel.WakeAddons).
	Wake func() error
	// Webhooks turns off the endpoints that go where the stopped addons answered, but for those of before,
	// which it has turned off already.
	Webhooks func(ctx context.Context, targets []webhooks.Target, before []int64) (webhooks.Disabled, error)
	// Own are the addresses of this server.
	Own func(ctx context.Context) []netip.Addr
	// Tell tells the admin of a run that is over, and TellWaiting that the addons wait for a plan the host
	// does not give. Neither waits for the message to go.
	Tell        func(ctx context.Context, t Told)
	TellWaiting func(ctx context.Context)
}

// Runner carries the move out while the panel runs: it waits for the plan of the host, has the Mover do what
// it says, marks what came of it for the host, and does what goes on behind the mark. What it was cut off
// at, or what failed, it takes up again.
type Runner struct {
	d RunnerDeps
	// held: want.json waits, as the database may lack an installation. moving: addons go over now.
	held, moving atomic.Bool
	pressed      chan struct{}

	// The rest is Run's alone. seen is the plan the last round went by (planMark), and asks how often one
	// was asked for since a plan was of use.
	seen string
	asks int
	// The constants of these names, but in tests.
	planEvery, againEvery time.Duration
}

// NewRunner makes a Runner of d. Before Run has looked at the database the move is pending.
func NewRunner(d RunnerDeps) *Runner {
	r := &Runner{d: d, pressed: make(chan struct{}, 1), planEvery: planEvery, againEvery: againEvery}
	r.held.Store(true)
	return r
}

// Pending: the panel does not know yet what becomes of each addon of before v3. Until it does nothing is
// installed, neither by the admin nor by itself.
func (r *Runner) Pending() bool { return r.held.Load() || r.moving.Load() }

// Retry has the addon iid that did not go over, or with "" every such addon, tried again and does not wait
// for it. What the plan is wrong in takes another plan, which the host is asked for. v3auth.ErrNotFound: iid
// did not fail.
func (r *Runner) Retry(ctx context.Context, iid string) error {
	if iid != "" {
		s, err := r.d.Mover.stand(ctx)
		if err != nil {
			return err
		}
		if _, failed := s.failed()[iid]; !failed {
			return v3auth.ErrNotFound
		}
	}
	select {
	case r.pressed <- struct{}{}:
	default: // a word waits already
	}
	return nil
}

// Run carries the move out until ctx ends. When it is over, or there is nothing to move, the database is
// asked no more and only the place of the plan is looked at: a host that is updated later puts one there and
// waits for the mark.
func (r *Runner) Run(ctx context.Context) {
	for failures, pressed := 0, false; ; {
		over, err := r.round(ctx, pressed)
		if ctx.Err() != nil {
			return
		}
		again := r.againEvery
		switch {
		case err != nil:
			r.d.Mover.d.Log.Error("addons v3: the move of the addons of before v3 stopped half way", "err", err)
			again = roundAgain.Next(failures)
			failures++
		case over:
			failures, again = 0, never
		default:
			failures = 0
		}
		// What the admin asked for in vain is still asked for.
		if pressed = r.wait(ctx, again) || pressed && err != nil; ctx.Err() != nil {
			return
		}
	}
}

// never is a pause that nothing but its other ends cuts short.
const never = time.Duration(math.MaxInt64)

// wait returns when there may be something to do: the admin asked for it (pressed), the host has put another
// plan there, or again has passed.
func (r *Runner) wait(ctx context.Context, again time.Duration) (pressed bool) {
	due := time.NewTimer(again)
	defer due.Stop()
	look := time.NewTicker(r.planEvery)
	defer look.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-r.pressed:
			return true
		case <-due.C:
			return false
		case <-look.C:
			if planMark(ReadPlan(r.d.Dir)) != r.seen {
				return false
			}
		}
	}
}

// planMark tells one plan from another, "" for none. One that does not read is told by why.
func planMark(p Plan, err error) string {
	switch {
	case err == nil:
		return p.ID
	case errors.Is(err, fs.ErrNotExist):
		return ""
	}
	return err.Error()
}

// round does all there is to do now, and tells whether the move is over with it.
func (r *Runner) round(ctx context.Context, pressed bool) (over bool, err error) {
	plan, unread := ReadPlan(r.d.Dir)
	r.seen = planMark(plan, unread)
	s, err := r.d.Mover.stand(ctx)
	if err != nil {
		return false, err
	}
	none := errors.Is(unread, fs.ErrNotExist)
	// A server that has been through a run has every installation in the database, whatever the plan says.
	if !s.incomplete() && (none || len(s.runs) > 0) {
		r.release()
	}
	switch {
	case none && !s.open():
		r.asks = 0
		return true, nil
	case none:
		return false, r.needPlan(ctx, "", "")
	case unread != nil:
		r.d.Mover.d.Log.Error("addons v3: the plan of the host does not read", "err", unread)
		return false, r.needPlan(ctx, "", Code(unread))
	}
	if code, outlived := r.outlived(plan, s); outlived {
		if err := r.dropPlan(plan.ID); err != nil {
			return false, err
		}
		return false, r.needPlan(ctx, plan.ID, code)
	}
	return r.follow(ctx, plan, s, pressed)
}

// outlived: plan was carried out and the database s is of a moment before that, as after a restore of the
// database alone. The versions of the plan are of then too, so it takes another. Where the mark asks for
// another plan in the place of this one, for code, it does not tell whether this one was carried out before or
// was never of use: a day old it is given up either way.
func (r *Runner) outlived(plan Plan, s standing) (code string, outlived bool) {
	_, known := s.runs[plan.ID]
	mark, err := readStatus(r.d.Dir)
	if known || err != nil || mark.PlanID != plan.ID {
		return "", false
	}
	return mark.Code, mark.State == StateDone || r.d.Mover.d.Now().Sub(time.UnixMilli(plan.At)) >= planAge
}

// dropPlan deletes the plan id: what is there from now on is another.
func (r *Runner) dropPlan(id string) error {
	if err := RemovePlan(r.d.Dir, id); err != nil {
		return err
	}
	r.seen = ""
	return nil
}

// follow does what plan has left to do. One that is carried out goes away when nothing of it failed.
func (r *Runner) follow(ctx context.Context, plan Plan, s standing, pressed bool) (over bool, err error) {
	run, before := s.runs[plan.ID], s
	var c Checked
	if !run.finished || hereAny(s.failed()) {
		if c, err = plan.Verify(r.d.Dir, r.d.Catalog, r.d.Mover.d.Now()); err != nil {
			return false, r.refuse(ctx, plan, err)
		}
		if s, err = r.carry(ctx, c); err != nil {
			return false, err
		}
		r.asks = 0
	}
	if r.owes(plan.ID, run.finished, before, s) {
		if err := r.mark(ctx, plan.ID, s); err != nil {
			return false, err
		}
	}
	if !run.finished {
		if err := r.behind(ctx, c, before, s); err != nil {
			return false, err
		}
	}
	failed := s.failed()
	if len(failed) == 0 {
		err := r.dropPlan(plan.ID)
		return err == nil, err
	}
	old := r.d.Mover.d.Now().Sub(time.Unix(s.runs[plan.ID].startedAt, 0)) >= planAge
	if code := byPlan(failed); code != "" && (pressed || old) {
		return false, r.needPlan(ctx, plan.ID, code)
	}
	return false, nil
}

// refuse answers for a plan that is of no use for err. When a document is not there, the host may have put
// a new plan in the place of this one meanwhile: the next look tells.
func (r *Runner) refuse(ctx context.Context, plan Plan, err error) error {
	if errors.Is(err, fs.ErrNotExist) && planMark(ReadPlan(r.d.Dir)) != plan.ID {
		return nil
	}
	r.d.Mover.d.Log.Error("addons v3: the plan of the host is of no use", "plan", plan.ID, "err", err)
	return r.needPlan(ctx, plan.ID, Code(err))
}

// carry has every addon of c that is not settled go over or stop, and gives how the move stands then.
func (r *Runner) carry(ctx context.Context, c Checked) (standing, error) {
	r.moving.Store(true)
	defer r.moving.Store(false)
	r.takeCatalog(c)
	m := r.d.Mover
	run, err := m.Begin(ctx, c)
	if err != nil {
		return standing{}, err
	}
	if err := m.Items(ctx, run); err != nil {
		return standing{}, err
	}
	if err := m.Holder(ctx, run); err != nil {
		return standing{}, err
	}
	s, err := m.stand(ctx)
	if err == nil {
		r.release()
	}
	return s, err
}

func (r *Runner) release() {
	if r.held.CompareAndSwap(true, false) {
		r.d.Host.Release()
	}
}

// takeCatalog has the panel go on by the catalog of the plan: want.json gives the host documents of the
// panel's index, and the host has seen those of the plan. Without them the host does not start the addons
// before the panel has read the catalog by itself.
func (r *Runner) takeCatalog(c Checked) {
	if c.Plan.Docs == nil {
		return
	}
	g, err := given(r.d.Dir, c)
	if err == nil {
		err = r.d.Take(g)
	}
	if err != nil {
		r.d.Mover.d.Log.Warn("addons v3: the panel does not go by the catalog of the plan", "err", err)
	}
}

// given is the catalog of the plan of c with what of it proves the addons that go over.
func given(dir string, c Checked) (v3index.GivenCatalog, error) {
	var g v3index.GivenCatalog
	d := c.Plan.Docs
	for _, f := range []struct {
		to  *[]byte
		sum string
	}{{&g.Root, d.Index}, {&g.RootSig, d.IndexSig}, {&g.Timestamp, d.Timestamp}, {&g.TimestampSig, d.TimestampSig}} {
		b, err := ReadDocument(dir, f.sum)
		if err != nil {
			return g, err
		}
		*f.to = b
	}
	for _, item := range c.Bring {
		for _, sum := range []string{item.DocSHA256, item.PublisherDocSHA256, item.ManifestSHA256} {
			if sum == "" {
				continue
			}
			b, err := ReadDocument(dir, sum)
			if err != nil {
				return g, err
			}
			g.Documents = append(g.Documents, b)
		}
	}
	return g, nil
}

// owes: the host has no mark that tells how the addons of the plan id stand, or one that asks for a plan
// nothing needs any more. finished: the run was over before this round, and has marked them once.
func (r *Runner) owes(id string, finished bool, before, after standing) bool {
	mark, err := readStatus(r.d.Dir)
	switch {
	case err == nil && mark.State == StateDone && mark.PlanID == id:
		return !maps.Equal(mark.Installs, after.installs())
	case err == nil && mark.State == StateNeedPlan && len(after.failed()) == 0:
		return true
	}
	return !finished || !maps.Equal(before.installs(), after.installs())
}

// mark has the host run what went over, and then tells it that the old containers may go.
func (r *Runner) mark(ctx context.Context, id string, s standing) error {
	gen, err := r.d.Host.WriteWant(ctx)
	if err != nil {
		return err
	}
	return r.tellHost(Status{State: StateDone, PlanID: id, WantGen: gen, Installs: s.installs()})
}

// tellHost writes the mark m and wakes the host. One that is not woken finds the mark later: whoever waits
// for it looks by itself.
func (r *Runner) tellHost(m Status) error {
	m.At = r.d.Mover.d.Now().UnixMilli()
	if err := WriteStatus(r.d.Dir, m); err != nil {
		return err
	}
	if err := r.d.Wake(); err != nil {
		r.d.Mover.d.Log.Warn("addons v3: the host is not woken for the mark of the move", "err", err)
	}
	return nil
}

// needPlan asks the host for a plan: there is none, or that of id is of no use for code.
func (r *Runner) needPlan(ctx context.Context, id, code string) error {
	r.d.Mover.d.Log.Info("addons v3: the move of the addons of before v3 waits for a plan of the host", "code", code)
	if err := r.tellHost(Status{State: StateNeedPlan, PlanID: id, Code: code}); err != nil {
		return err
	}
	if r.asks++; r.asks == tellAfter && r.held.Load() {
		r.d.TellWaiting(ctx)
	}
	return nil
}

// behind is what goes on once the host has its mark: the ways of paying and the bot do not wait for the
// search of every KV. Then the run is over, and the admin hears of it.
func (r *Runner) behind(ctx context.Context, c Checked, before, s standing) error {
	m := r.d.Mover
	if err := r.search(ctx, c.Plan, s.unscanned()); err != nil {
		return err
	}
	if err := r.turnOffWebhooks(ctx, c); err != nil {
		return err
	}
	keys, err := m.d.Store.Q.CountUndecidedAddonKeys(ctx)
	if err != nil {
		return fmt.Errorf("v3migrate: the keys found in the data of the addons: %w", err)
	}
	over, err := m.Finish(ctx, &Run{ID: c.Plan.ID})
	if err != nil || over {
		return err
	}
	if t := s.told(c.Plan.ID); t.news(before.failedBesides(c.Plan.ID)) {
		t.Keys = keys
		r.d.Tell(ctx, t)
	}
	return nil
}

// search takes the panel's credentials out of the KV of iids and lists the keys used from this server. One
// KV that cannot be searched now holds up no other.
func (r *Runner) search(ctx context.Context, plan Plan, iids []string) error {
	scanner := r.d.Mover.d.Scanner
	var errs []error
	for _, iid := range iids {
		if err := scanner.Scan(ctx, iid); err != nil {
			errs = append(errs, err)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	var nets []netip.Prefix
	if b := plan.OldBridge; b != nil {
		net, err := netip.ParsePrefix(b.Subnet)
		if err != nil {
			return fmt.Errorf("v3migrate: the network of the old addons: %w", err)
		}
		nets = append(nets, net)
	}
	return scanner.KeysByAddress(ctx, nets, r.d.Own(ctx))
}

// RunWebhook is an endpoint in addon_migration_runs.webhooks: turned off with the addon it goes to, or, when
// Unresolved, on as it was, as nobody knows where its name leads.
type RunWebhook struct {
	webhooks.Named
	Unresolved bool `json:"unresolved,omitempty"`
}

func (r *Runner) turnOffWebhooks(ctx context.Context, c Checked) error {
	targets, err := targetsOf(c)
	if err != nil || len(targets) == 0 {
		return err
	}
	before, err := r.turnedOff(ctx)
	if err != nil {
		return err
	}
	done, err := r.d.Webhooks(ctx, targets, before)
	if err != nil {
		return fmt.Errorf("v3migrate: the webhooks to the stopped addons: %w", err)
	}
	list := make([]RunWebhook, 0, len(done.Off)+len(done.Unresolved))
	for _, w := range done.Off {
		list = append(list, RunWebhook{Named: w})
	}
	for _, w := range done.Unresolved {
		list = append(list, RunWebhook{Named: w, Unresolved: true})
	}
	doc, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := r.d.Mover.d.Store.Q.SetAddonMoveRunWebhooks(ctx, db.SetAddonMoveRunWebhooksParams{ID: c.Plan.ID, Webhooks: string(doc)}); err != nil {
		return fmt.Errorf("v3migrate: note the webhooks to the stopped addons: %w", err)
	}
	return nil
}

// turnedOff are the endpoints the runs so far have turned off.
func (r *Runner) turnedOff(ctx context.Context) ([]int64, error) {
	runs, err := r.d.Mover.d.Store.Q.ListAddonMoveRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("v3migrate: the runs of the move: %w", err)
	}
	var ids []int64
	for _, run := range runs {
		list, err := webhooksOf(run)
		if err != nil {
			return nil, err
		}
		for _, w := range list {
			if !w.Unresolved {
				ids = append(ids, w.ID)
			}
		}
	}
	return ids, nil
}

// targetsOf are where the addons that stop answered: their published ports first, which tell whose they were,
// and the network they were in. mikan does not stop a process of the admin's own, so nobody else takes its
// port.
func targetsOf(c Checked) ([]webhooks.Target, error) {
	var out []webhooks.Target
	for _, stop := range c.Stop {
		if stop.Listen == "" || stop.Source == addons.SourceExternal {
			continue
		}
		addr, err := netip.ParseAddrPort(stop.Listen)
		if err != nil {
			return nil, fmt.Errorf("v3migrate: where %q answered: %w", stop.IID, err)
		}
		out = append(out, webhooks.Target{Addr: addr, IID: stop.IID})
	}
	if b := c.Plan.OldBridge; b != nil {
		net, err := netip.ParsePrefix(b.Subnet)
		if err != nil {
			return nil, fmt.Errorf("v3migrate: the network of the old addons: %w", err)
		}
		out = append(out, webhooks.Target{Net: net})
	}
	return out, nil
}

// hereAny: one of failed may go over by the same plan.
func hereAny(failed map[string]string) bool {
	for _, code := range failed {
		if here(code) {
			return true
		}
	}
	return false
}
