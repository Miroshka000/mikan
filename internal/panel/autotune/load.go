package autotune

import (
	"context"
	"strings"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// What a round reads from the database (world): the nodes, their inbounds, which slot's
// profile holds which of them, who got through to what, and the panel's own names.

// world is the database as one round sees it; changes made in the round update it.
type world struct {
	now          time.Time
	portOn       bool
	anyPort      bool // settings.AnyPort: moves may go past domain.PortPool
	sniOn        bool
	nodes        []db.Node              // enabled nodes
	inbounds     map[int64][]db.Inbound // by node id, enabled or not
	users        map[string]User        // by slot name: the users' own keys and their devices'
	reach        map[string]map[int64]int64
	events       []db.InboundEvent
	ownNames     map[string]bool // the panel's and nodes' own names: never a REALITY target
	panelHost    string
	panelPort    int
	eventsWindow time.Duration
	// picked are the sites this round moved an inbound or a relay to, by node id: the next
	// one of the node to need a site takes the same, before the snapshot shows the first move.
	picked map[int64]string
	// scans are the sites found next to a node's server in this round, by node id (sitesNear).
	scans map[int64][]nodeapi.TargetResult
	// reports are the mikan apps' reports of the window (device_reports) by inbound id; nil
	// with settings.DeviceReports off.
	reports map[int64][]db.DeviceReport
}

// reached says whether a client got through to the inbound within the time the tuner
// remembers (reachKeep).
func (w *world) reached(inbound int64) bool {
	for _, by := range w.reach {
		if by[inbound] != 0 {
			return true
		}
	}
	return false
}

// siteNames are the names node's other enabled inbounds show to a stranger, and the site
// this round already picked for the node: a node keeps to one site, so that all its ports
// show one certificate and not a neighbor's each. skip is the inbound being moved (0: none).
func (w *world) siteNames(node, skip int64) map[string]bool {
	used := map[string]bool{}
	for _, in := range w.inbounds[node] {
		if in.ID == skip || in.Enabled == 0 {
			continue
		}
		if other, err := proto.Parse(in.Config); err == nil {
			_, names := presets.Dest(other)
			for _, name := range names {
				used[strings.ToLower(name)] = true
			}
		}
	}
	if name := w.picked[node]; name != "" {
		used[name] = true
	}
	return used
}

// took notes the site node was moved to in this round.
func (w *world) took(node int64, sni string) {
	if w.picked == nil {
		w.picked = map[int64]string{}
	}
	w.picked[node] = strings.ToLower(sni)
}

// fetchesKeep: a device that has not taken its profile for this long is gone or has
// auto-update off; either way its silence proves nothing.
const fetchesKeep = 30 * 24 * time.Hour

// reachKeep: how long the tuner remembers that a device got through to an inbound. A port
// blocked for longer than that has long been moved or given up on.
const reachKeep = 30 * 24 * time.Hour

// load reads the world a round sees.
func (t *Tuner) load(ctx context.Context) (*world, error) {
	w := &world{now: t.now(), inbounds: map[int64][]db.Inbound{}, users: map[string]User{}, ownNames: map[string]bool{},
		eventsWindow: max(t.o.ChangesWindow, t.o.Abandon, t.o.Cooldown)}
	q := t.st.Q
	if err := t.loadSwitches(ctx, w); err != nil {
		return nil, err
	}
	inbounds, err := loadNodes(ctx, q, w)
	if err != nil {
		return nil, err
	}
	if err := t.loadUsers(ctx, q, w, inbounds); err != nil {
		return nil, err
	}
	if err := loadReach(ctx, q, w); err != nil {
		return nil, err
	}
	if w.events, err = q.ListInboundEventsSince(ctx, w.now.Add(-w.eventsWindow).Unix()); err != nil {
		return nil, err
	}
	if err = t.loadReports(ctx, w); err != nil {
		return nil, err
	}
	if err := t.loadPanel(ctx, w); err != nil {
		return nil, err
	}
	return w, nil
}

// own notes one of the panel's and the nodes' own names, never a REALITY target.
func (w *world) own(name string) {
	if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
		w.ownNames[name] = true
	}
}

// loadSwitches reads which automatic moves are on.
func (t *Tuner) loadSwitches(ctx context.Context, w *world) error {
	var err error
	if w.portOn, err = t.set.On(ctx, settings.AutoPort); err != nil {
		return err
	}
	if w.anyPort, err = t.set.On(ctx, settings.AnyPort); err != nil {
		return err
	}
	w.sniOn, err = t.set.On(ctx, settings.AutoSNI)
	return err
}

// loadNodes reads the nodes, the enabled ones into w, and every inbound by its node; the
// inbounds come back as one list too.
func loadNodes(ctx context.Context, q *db.Queries, w *world) ([]db.Inbound, error) {
	nodes, err := q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range nodes {
		w.own(n.Domain)
		w.own(n.PublicHost)
		if n.Enabled != 0 {
			w.nodes = append(w.nodes, n)
		}
	}
	inbounds, err := q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	for _, in := range inbounds {
		w.inbounds[in.NodeID] = append(w.inbounds[in.NodeID], in)
	}
	return inbounds, nil
}

// loadUsers reads the slots into w: the users' own and their bound devices', each with the
// inbounds its profile holds and when it took the profile.
func (t *Tuner) loadUsers(ctx context.Context, q *db.Queries, w *world, inbounds []db.Inbound) error {
	slotName, err := slotNames(ctx, q)
	if err != nil {
		return err
	}
	fetched, err := subFetches(ctx, q, w.now.Add(-fetchesKeep).Unix())
	if err != nil {
		return err
	}
	users, err := q.ListUsers(ctx)
	if err != nil {
		return err
	}
	servers, err := domain.LoadServerBook(ctx, q)
	if err != nil {
		return err
	}
	spent, err := t.spentPools(ctx, q)
	if err != nil {
		return err
	}
	allowed := make(map[int64][]int64, len(users))
	for _, u := range users {
		allowed[u.ID] = allowedInbounds(u, servers, spent[u.ID], inbounds)
		if u.SlotID.Valid {
			w.users[slotName[u.SlotID.Int64]] = User{Inbounds: allowed[u.ID], SubFetched: fetched[u.ID]}
		}
	}
	return loadDevices(ctx, q, w, allowed, fetched)
}

// slotNames are the slots' names by id.
func slotNames(ctx context.Context, q *db.Queries) (map[int64]string, error) {
	slots, err := q.ListSlots(ctx)
	if err != nil {
		return nil, err
	}
	slotName := make(map[int64]string, len(slots))
	for _, s := range slots {
		slotName[s.ID] = s.Name
	}
	return slotName, nil
}

// subFetches are when each user's profile last went out to each address since since: by
// user id, then by address.
func subFetches(ctx context.Context, q *db.Queries, since int64) (map[int64]map[string]int64, error) {
	fetches, err := q.ListSubFetchesSince(ctx, since)
	if err != nil {
		return nil, err
	}
	fetched := map[int64]map[string]int64{}
	for _, f := range fetches {
		if fetched[f.UserID] == nil {
			fetched[f.UserID] = map[string]int64{}
		}
		fetched[f.UserID][f.Ip] = f.FetchedAt
	}
	return fetched, nil
}

// spentPools are the groups out of each user's profile, by user id, then by group id. A
// group closed for a user, or one with a limit of its own run out, is out of the user's
// profile as the subscription leaves it out: a device that reached it before is no proof
// its port or SNI is blocked now.
func (t *Tuner) spentPools(ctx context.Context, q *db.Queries) (map[int64]map[int64]bool, error) {
	groups, err := q.ListAllUserPools(ctx)
	if err != nil {
		return nil, err
	}
	left, err := domain.LoadGrantsLeft(ctx, q, t.now())
	if err != nil {
		return nil, err
	}
	spent := map[int64]map[int64]bool{}
	for _, g := range groups {
		if g.Mode == domain.PoolClosed || domain.PoolExhausted(g, left.Pool(g.UserID, g.PoolID)) {
			if spent[g.UserID] == nil {
				spent[g.UserID] = map[int64]bool{}
			}
			spent[g.UserID][g.PoolID] = true
		}
	}
	return spent, nil
}

// allowedInbounds are the ids of the inbounds u's profile holds: what its access allows,
// but for those of the groups spent for it (out).
func allowedInbounds(u db.User, servers domain.ServerBook, out map[int64]bool, inbounds []db.Inbound) []int64 {
	access := domain.AccessOf(u, servers.Of(u))
	if len(out) == 0 {
		return access.IDs(inbounds)
	}
	ids := []int64{}
	for _, in := range inbounds {
		if access.Allows(in) && !(in.PoolID.Valid && out[in.PoolID.Int64]) {
			ids = append(ids, in.ID)
		}
	}
	return ids
}

// loadDevices reads the bound devices' slots into w. Bound devices use keys of their own: the
// same profile as their user's, fetched on their own schedule. A device is seen as it asks for
// its keys, before the profile is made: one turned away with a notice, or left without a
// profile by an error, took nothing. Its last visit counts only if the profile went out to its
// address then.
func loadDevices(ctx context.Context, q *db.Queries, w *world, allowed map[int64][]int64, fetched map[int64]map[string]int64) error {
	devices, err := q.ListDeviceSlots(ctx)
	if err != nil {
		return err
	}
	for _, d := range devices {
		u := User{Inbounds: allowed[d.UserID]}
		if fetched[d.UserID][d.LastIp] >= d.LastSeen {
			u.Fetched = d.LastSeen
		}
		w.users[d.SlotName] = u
	}
	return nil
}

// loadReach reads which slot got through to which inbound, and when, within reachKeep.
func loadReach(ctx context.Context, q *db.Queries, w *world) error {
	reach, err := q.ListInboundReachSince(ctx, w.now.Add(-reachKeep).Unix())
	if err != nil {
		return err
	}
	w.reach = make(map[string]map[int64]int64)
	for _, r := range reach {
		if w.reach[r.Slot] == nil {
			w.reach[r.Slot] = map[int64]int64{}
		}
		w.reach[r.Slot][r.InboundID] = r.At
	}
	return nil
}

// loadPanel reads the panel's own names and its address.
func (t *Tuner) loadPanel(ctx context.Context, w *world) error {
	panelDomain, err := t.set.String(ctx, settings.KeyDomain)
	if err != nil {
		return err
	}
	if w.panelHost, err = t.set.String(ctx, settings.KeyPublicHost); err != nil {
		return err
	}
	w.own(panelDomain)
	w.own(w.panelHost)
	w.panelPort, _, err = settings.Get[int](ctx, t.set, settings.KeyPanelPort)
	return err
}

// loadReports reads the mikan apps' reports of the window into w, unless the panel does not
// take them (settings.DeviceReports): then no inbound has any.
func (t *Tuner) loadReports(ctx context.Context, w *world) error {
	on, err := t.set.On(ctx, settings.DeviceReports)
	if err != nil || !on {
		return err
	}
	rows, err := t.st.Q.ListDeviceReportsSince(ctx, w.now.Add(-t.o.Window).Unix())
	if err != nil {
		return err
	}
	w.reports = make(map[int64][]db.DeviceReport)
	for _, r := range rows {
		w.reports[r.InboundID] = append(w.reports[r.InboundID], r)
	}
	return nil
}
