package v3migrate

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"mikan/internal/panel/addons/bot/holder"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/model"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// MoverDeps are what a move is carried out with. All are required.
type MoverDeps struct {
	Store *store.Store
	// Installer writes the installations of protocol 3 (v3install.Service.Adopt).
	Installer *v3install.Service
	Scanner   *Scanner
	Settings  *AdapterSettings
	// Newer is the catalog the panel has read when it is a later one than root, with the doc of ref, nil
	// otherwise (v3index.Index.Newer).
	Newer func(ctx context.Context, root *v3trust.Root, ref string) *v3trust.Index
	Log   *slog.Logger
	Now   func() time.Time
}

// Mover carries a plan out: Begin, Items, Holder and, once what follows outside of this package is done
// too, Finish. Each may be called again at any point, by another process as well: what is settled stays as
// it is.
type Mover struct{ d MoverDeps }

// NewMover makes a Mover of d.
func NewMover(d MoverDeps) *Mover { return &Mover{d: d} }

// Run is a plan under way: what it says of each addon, by the iid the addon has in the panel.
type Run struct {
	// ID is the plan's.
	ID     string
	holder Holder
	moves  []move
}

// move is what a run does with one addon. One of item, stop and refused tells how it goes; an orphan has
// none.
type move struct {
	iid     string
	item    *Item
	stop    *PlanStop
	refused *Refused
}

// protocol is what the addon was of. One the plan has no entry of is an official one of the table, or an
// orphan: only an addon of protocol 2 left a grant or a KV.
func (m move) protocol() int16 {
	switch {
	case m.stop != nil:
		return int16(m.stop.Protocol)
	case m.item != nil && m.item.From != nil:
		return int16(m.item.From.Protocol)
	case m.refused != nil && m.refused.From != nil:
		return int16(m.refused.From.Protocol)
	case m.item != nil:
		return int16(m.item.Official.Protocol)
	}
	if i := slices.IndexFunc(officials, func(o Official) bool { return o.ID == m.iid }); m.refused != nil && i >= 0 {
		return int16(officials[i].Protocol)
	}
	return 2
}

// versions are what the plan says of the version before and after.
func (m move) versions() (from, to string) {
	item := PlanItem{}
	switch {
	case m.stop != nil:
		return m.stop.Version, ""
	case m.item != nil:
		item = m.item.PlanItem
	case m.refused != nil:
		item = m.refused.PlanItem
	}
	if item.From != nil {
		from = item.From.Version
	}
	return from, item.Version
}

// order is when the addon has its turn: the ways of paying first, the bot next, and then all that stops.
func (m move) order() int {
	switch {
	case m.item != nil && m.item.isAdapter():
		return 0
	case m.item != nil:
		return 1
	}
	return 2
}

// Traces are the ids of the addons of v1 and v2 that left something in the panel and that no run has a row
// of, by id: there is a move to make. It reads the KV by its keys alone.
func (m *Mover) Traces(ctx context.Context) ([]string, error) {
	traces, err := m.traces(ctx, m.d.Store.Q)
	var ids []string
	for _, t := range traces {
		if !t.Planned {
			ids = append(ids, t.ID)
		}
	}
	return ids, err
}

// traces are what is left of the addons whose move is not settled. An id that no addon has is passed over:
// such a setting is of nobody's.
func (m *Mover) traces(ctx context.Context, q *db.Queries) ([]db.ListAddonTracesRow, error) {
	rows, err := q.ListAddonTraces(ctx)
	if err != nil {
		return nil, fmt.Errorf("v3migrate: what the addons of v1 and v2 left: %w", err)
	}
	return slices.DeleteFunc(rows, func(t db.ListAddonTracesRow) bool {
		if model.ValidAddonID(t.ID) {
			return false
		}
		m.d.Log.Warn("addons v3: data under a name no addon can have are left alone", "name", t.ID)
		return true
	}), nil
}

// Begin writes down what the plan does with each addon: those it names, those only the panel has something
// of, which stop (orphans), and the settings of adapters that are long gone (leftover). A plan over an
// unfinished one takes over what that one has not settled.
func (m *Mover) Begin(ctx context.Context, c Checked) (*Run, error) {
	run := &Run{ID: c.Plan.ID, holder: c.Plan.Holder}
	err := m.d.Store.Tx(ctx, func(q *db.Queries) error {
		p, now := c.Plan, m.d.Now().Unix()
		if err := q.LockAddonInstalling(ctx); err != nil {
			return err
		}
		err := q.AddAddonMoveRun(ctx, db.AddAddonMoveRunParams{ID: p.ID, Release: p.Release, FromRelease: p.FromRelease, Basis: string(p.Basis),
			Ack: string(p.Ack), Holder: string(p.Holder), StartedAt: now})
		if err != nil {
			return err
		}
		if run.moves, err = m.lay(ctx, q, c, now); err != nil {
			return err
		}
		if err := q.DropUnplannedAddonMoves(ctx, p.ID); err != nil {
			return err
		}
		return q.CloseAddonMoveRuns(ctx, db.CloseAddonMoveRunsParams{At: now, ID: p.ID})
	})
	if err != nil {
		return nil, fmt.Errorf("v3migrate: begin the plan %s: %w", c.Plan.ID, err)
	}
	return run, nil
}

// lay writes the rows of what c does with each addon and gives it in the order of their turns. The addons
// that come new are named last, once the settings of an adapter that is gone hold its name no more.
func (m *Mover) lay(ctx context.Context, q *db.Queries, c Checked, now int64) ([]move, error) {
	traces, err := m.traces(ctx, q)
	if err != nil {
		return nil, err
	}
	moves, leftover := layOut(c, traces)
	if err := planMoves(ctx, q, c.Plan.ID, now, moves, leftover); err != nil {
		return nil, err
	}
	fresh, err := m.nameFresh(ctx, q, c, moves)
	if err != nil {
		return nil, err
	}
	if err := planMoves(ctx, q, c.Plan.ID, now, fresh, nil); err != nil {
		return nil, err
	}
	moves = append(moves, fresh...)
	slices.SortStableFunc(moves, func(a, b move) int { return a.order() - b.order() })
	return moves, nil
}

// layOut is what a plan does with the addons the server had, and the ids of the settings that are of none.
// A grant or a KV of an addon the plan does not name are an orphan's: the addon was taken off the host, and
// its data stayed.
func layOut(c Checked, traces []db.ListAddonTracesRow) (moves []move, leftover []string) {
	named := map[string]bool{}
	add := func(m move) { moves, named[m.iid] = append(moves, m), true }
	for i := range c.Bring {
		if item := &c.Bring[i]; !item.Fresh {
			add(move{iid: item.IID, item: item})
		}
	}
	for i := range c.Refused {
		if r := &c.Refused[i]; !r.Fresh {
			add(move{iid: r.IID, refused: r})
		}
	}
	for i := range c.Stop {
		add(move{iid: c.Stop[i].IID, stop: &c.Stop[i]})
	}
	for _, t := range traces {
		switch {
		case named[t.ID]:
		case t.Granted || t.Stored:
			add(move{iid: t.ID})
		default:
			leftover = append(leftover, t.ID)
		}
	}
	return moves, leftover
}

// nameFresh gives each addon that comes new its iid, the catalog's unless an addon that stops has it. had
// are the moves of the addons the server had.
func (m *Mover) nameFresh(ctx context.Context, q *db.Queries, c Checked, had []move) ([]move, error) {
	var stopping []string
	for _, h := range had {
		stopping = append(stopping, h.iid)
	}
	var out []move
	for i := range c.Bring {
		item := &c.Bring[i]
		if !item.Fresh {
			continue
		}
		v := item.Version
		pick, err := v3store.PickIID(ctx, q, v3store.IIDRequest{Ref: v.Ref, PublisherFP: v.PublisherFP, SourceKind: v.Kind, Given: v.IID, Stopping: stopping}, m.d.Now)
		iid := pick.IID
		if installed := installedAs(err); installed != "" {
			iid, err = installed, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, move{iid: iid, item: item})
	}
	for i := range c.Refused {
		if r := &c.Refused[i]; r.Fresh {
			out = append(out, move{iid: refusedName(*r, stopping), refused: r})
		}
	}
	return out, nil
}

// refusedName is what a refused addon that comes new is told of by: the catalog's iid, or where an addon
// that stops has that one, a name with a suffix. Its key is not known, so no installation has the name.
func refusedName(r Refused, stopping []string) string {
	names, _ := v3auth.IIDCandidates(r.Ref, "", v3auth.SourceCatalog)
	for _, name := range slices.Concat([]string{r.IID}, names) {
		if !slices.Contains(stopping, name) {
			return name
		}
	}
	return r.IID
}

func planMoves(ctx context.Context, q *db.Queries, run string, now int64, moves []move, leftover []string) error {
	rows := db.PlanAddonMovesParams{RunID: run, At: now}
	add := func(iid, outcome string, protocol int16, orphan bool, from, to string) {
		rows.Iids, rows.Outcomes = append(rows.Iids, iid), append(rows.Outcomes, outcome)
		rows.Protocols, rows.Orphans = append(rows.Protocols, protocol), append(rows.Orphans, orphan)
		rows.FromVersions, rows.ToVersions = append(rows.FromVersions, from), append(rows.ToVersions, to)
	}
	for _, m := range moves {
		from, to := m.versions()
		add(m.iid, outcomePending, m.protocol(), m.orphan(), from, to)
	}
	for _, id := range leftover {
		add(id, outcomeLeftover, 1, false, "", "")
	}
	if len(rows.Iids) == 0 {
		return nil
	}
	return q.PlanAddonMoves(ctx, rows)
}

func (m move) orphan() bool { return m.item == nil && m.stop == nil && m.refused == nil }

// Items brings the official addons of run over and stops the others, each in a transaction of its own: one
// that fails holds no other back, and is noted with why (Code). The error is ctx's end, or a database that
// does not even take that note.
func (m *Mover) Items(ctx context.Context, run *Run) error {
	for _, w := range run.moves {
		err := m.carryOut(ctx, w)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			continue
		}
		if err := m.fail(ctx, w.iid, err); err != nil {
			return err
		}
	}
	return nil
}

func (m *Mover) carryOut(ctx context.Context, w move) error {
	switch {
	case w.refused != nil:
		return w.refused.Err
	case w.item != nil:
		return m.adopt(ctx, w)
	}
	return m.stop(ctx, w)
}

// fail notes that iid did not go over for cause. The journal has a line of each new cause, not of each try.
func (m *Mover) fail(ctx context.Context, iid string, cause error) error {
	code := Code(cause)
	m.d.Log.Warn("addons v3: an addon did not go over to v3", "addon", iid, "code", code, "err", cause)
	err := m.d.Store.Tx(ctx, func(q *db.Queries) error {
		news, err := q.FailAddonMove(ctx, db.FailAddonMoveParams{Iid: iid, Code: code, At: m.d.Now().Unix()})
		if err != nil || !slices.Contains(news, true) {
			return err
		}
		return audit.Write(ctx, q, m.d.Now(), audit.Entry{Action: "addon.adoption_failed", TargetType: "addon", TargetID: iid, Details: map[string]any{"code": code}})
	})
	if err != nil {
		return fmt.Errorf("v3migrate: note that %q did not go over: %w", iid, err)
	}
	return nil
}

// Holder notes what the plan says of the bot, once a run: whether the panel gives it to the official bot by
// itself is the admin's to say from then on, whatever is tried again. The bot stays with who has it: the
// official one takes it once it runs.
func (m *Mover) Holder(ctx context.Context, run *Run) error {
	err := m.d.Store.Tx(ctx, func(q *db.Queries) error {
		news, err := q.AdoptAddonMoveRun(ctx, db.AdoptAddonMoveRunParams{ID: run.ID, At: m.d.Now().Unix()})
		if err != nil || news == 0 || run.holder == HolderKeep {
			return err
		}
		return settings.Set(ctx, settings.New(q), holder.AutoBotKey, run.holder == HolderOfficial)
	})
	if err != nil {
		return fmt.Errorf("v3migrate: what the plan %s says of the bot: %w", run.ID, err)
	}
	return nil
}

// Finish says that nothing of run is left to do but what failed, and tells whether it was said before.
func (m *Mover) Finish(ctx context.Context, run *Run) (before bool, err error) {
	n, err := m.d.Store.Q.FinishAddonMoveRun(ctx, db.FinishAddonMoveRunParams{ID: run.ID, At: m.d.Now().Unix()})
	if err != nil {
		return false, fmt.Errorf("v3migrate: finish the plan %s: %w", run.ID, err)
	}
	return n == 0, nil
}

// The outcomes a mark never has: addon_migrations.outcome before the addon had its turn, and of settings
// whose adapter is gone.
const (
	outcomePending  = "pending"
	outcomeLeftover = "leftover"
	outcomeRemoved  = "removed"
)

// settle notes what became of iid, in the transaction that did it.
func (m *Mover) settle(ctx context.Context, q *db.Queries, iid, outcome, from, to string, warnings []Warning) error {
	if warnings == nil {
		warnings = []Warning{}
	}
	doc, err := json.Marshal(warnings)
	if err != nil {
		return err
	}
	return q.SettleAddonMove(ctx, db.SettleAddonMoveParams{Iid: iid, Outcome: outcome, FromVersion: from, ToVersion: to, Warnings: string(doc), At: m.d.Now().Unix()})
}

// installedOutcome is what became of an addon that has an installation already, as after a restore of the
// host's state alone, or when a run is carried out twice at once.
func installedOutcome(row db.AddonInstall) string {
	switch {
	case v3auth.InstallState(row.State) == v3auth.InstallRemoved:
		return outcomeRemoved
	case row.Protocol != 3:
		return string(OutcomeStopped)
	case v3auth.InstallState(row.State) == v3auth.InstallPendingConsent:
		return string(OutcomePendingConsent)
	}
	return string(OutcomeMoved)
}

// ownerOf is the owner of a repository on GitHub, github.com/<owner>/<name>, as a namespace of v3; "" for
// any other address.
func ownerOf(repo string) string {
	path, ok := strings.CutPrefix(repo, "github.com/")
	owner, name, two := strings.Cut(path, "/")
	if !ok || !two || name == "" || strings.Contains(name, "/") {
		return ""
	}
	return strings.ToLower(owner)
}
