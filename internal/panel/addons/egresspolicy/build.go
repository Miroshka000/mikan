package egresspolicy

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/egress"
	"mikan/internal/panel/addons/egresslog"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/store/db"
)

// builder makes the policy of what the host runs and the database says. It is one goroutine's.
type builder struct {
	q      *db.Queries
	usage  *egresslog.Store
	closer closer
	subnet netip.Prefix
	now    func() time.Time

	// manifests are those the last policy was made of, by the hex sha256: nil for one that does not
	// parse. lists are what it had, by iid.
	manifests map[string]*manifest.Manifest
	lists     map[string]list
}

// build is the policy, but for its seq, of the installations the host runs as running tells. What of it
// had to be left out goes to f.
func (b *builder) build(ctx context.Context, running map[string]v3store.HostRuntime, f faults) (egress.Doc, error) {
	doc := egress.Doc{Format: egress.PolicyFormat, Installs: []egress.Installation{}}
	lists, err := b.open(ctx, reachable(running, f))
	if err != nil {
		return egress.Doc{}, err
	}
	if b.lists = lists; len(lists) == 0 {
		doc.Closed = b.closer.last // nobody is there to close anything to, and the file remembers it
		return doc, nil
	}
	if doc.Closed, err = b.closer.closed(ctx, f); err != nil {
		return egress.Doc{}, err
	}
	limits := make(map[string]int64, len(lists))
	for iid, l := range lists {
		limits[iid] = l.limit
	}
	budgets, err := b.usage.Budgets(ctx, limits)
	if err != nil {
		return egress.Doc{}, err
	}
	for _, iid := range slices.Sorted(maps.Keys(lists)) {
		maps.Copy(f, lists[iid].faults)
		in := egress.Installation{IID: iid, Rules: lists[iid].rules(iid, doc.Closed, f), Budget: budgets[iid]}
		if addr := running[iid].Addr; !addr.IsLoopback() {
			in.Addr = addr.String()
		}
		if err := b.check(in); err != nil {
			f["the installation "+iid] = err.Error()
			continue
		}
		doc.Installs = append(doc.Installs, in)
	}
	return doc, nil
}

// check holds in to the rules of a policy by itself: in the whole one it would spoil the rest.
func (b *builder) check(in egress.Installation) error {
	_, err := egress.NewPolicy(egress.Doc{Format: egress.PolicyFormat, Seq: 1, Installs: []egress.Installation{in}}, b.subnet)
	return err
}

// reachable are those of running that have an address to go out from, theirs alone, and are not held
// stopped by the host.
func reachable(running map[string]v3store.HostRuntime, f faults) map[string]v3store.HostRuntime {
	at := map[netip.Addr]int{}
	for _, rt := range running {
		at[rt.Addr]++
	}
	out := map[string]v3store.HostRuntime{}
	for iid, rt := range running {
		switch {
		case !rt.Addr.IsValid() || rt.Epoch < 1 || rt.Stopped:
		case at[rt.Addr] > 1 && !rt.Addr.IsLoopback():
			f["the installation "+iid] = "another one has its address too, neither goes out"
		default:
			out[iid] = rt
		}
	}
	return out
}

// open are the lists of those of running that may go out, by iid.
func (b *builder) open(ctx context.Context, running map[string]v3store.HostRuntime) (map[string]list, error) {
	lists := map[string]list{}
	if len(running) == 0 {
		b.manifests = nil
		return lists, nil
	}
	rows, err := b.q.ListAddonEgressGrants(ctx, db.ListAddonEgressGrantsParams{
		Iids: slices.Sorted(maps.Keys(running)), Known: slices.Sorted(maps.Keys(b.manifests))})
	if err != nil {
		return nil, fmt.Errorf("the grants: %w", err)
	}
	b.learn(rows)
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].Iid == rows[0].Iid {
			n++
		}
		if row := slotThatRuns(rows[:n], running[rows[0].Iid], b.now()); row != nil {
			lists[row.Iid] = b.list(*row)
		}
		rows = rows[n:]
	}
	return lists, nil
}

// learn keeps the manifests rows name: those that came with them, and of the others what is known.
func (b *builder) learn(rows []db.ListAddonEgressGrantsRow) {
	named := make(map[string]*manifest.Manifest, len(rows))
	for _, row := range rows {
		m := b.manifests[row.ManifestSha256]
		if len(row.Body) > 0 {
			m, _ = manifest.Parse(row.Body) // nil when it does not: listOf tells of it
		}
		named[row.ManifestSha256] = m
	}
	b.manifests = named
}

func (b *builder) list(row db.ListAddonEgressGrantsRow) list {
	if was, ok := b.lists[row.Iid]; ok && was.manifest == row.ManifestSha256 && was.tier == row.Tier && was.values == row.SavedValues {
		return was
	}
	return listOf(row, b.manifests[row.ManifestSha256])
}

// slotThatRuns is the one of rows, the slots of one grant, that approves the very build the host runs as
// rt tells; nil when none does, or its approval does not hold now.
func slotThatRuns(rows []db.ListAddonEgressGrantsRow, rt v3store.HostRuntime, now time.Time) *db.ListAddonEgressGrantsRow {
	inst := v3auth.Install{Epoch: rt.Epoch, RunningDigest: rt.RunningDigest, RunningManifestSHA256: rt.ManifestSHA256}
	for _, row := range rows {
		grant := &v3auth.GrantRecord{Slot: v3auth.GrantSlot(row.Slot), State: v3auth.GrantState(row.GrantState), Digest: row.Digest,
			ManifestSHA256: row.ManifestSha256, ApprovedEpoch: row.ApprovedEpoch}
		if row.DevUntil.Valid {
			grant.DevUntil = time.Unix(row.DevUntil.Int64, 0)
		}
		if grant.Slot == v3auth.SlotNext {
			inst.Next = grant
		} else {
			inst.Grant = grant
		}
	}
	g := inst.HandshakeGrant()
	if g == nil || g.Digest != rt.RunningDigest || rt.ManifestSHA256 != "" && g.ManifestSHA256 != rt.ManifestSHA256 ||
		g.State != v3auth.GrantActive || g.DevOver(now) {
		return nil
	}
	return &rows[slices.IndexFunc(rows, func(row db.ListAddonEgressGrantsRow) bool { return row.Slot == string(g.Slot) })]
}
