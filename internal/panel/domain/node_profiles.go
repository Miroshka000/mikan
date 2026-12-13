package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"mikan/internal/panel/presets"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

var (
	ErrUnknownProfile = errors.New("unknown_profile")
	ErrProfileEmpty   = errors.New("profile_empty")
	ErrProfileName    = errors.New("profile_name_bad")
	ErrProfileHidden  = errors.New("profile_secret_hidden")
)

// ProfileItem describes one connection template in a reusable node connection profile.
type ProfileItem struct {
	Preset      string         `json:"preset,omitempty"`
	Type        string         `json:"type,omitempty"`
	Fields      map[string]any `json:"fields,omitempty"`
	DisplayName string         `json:"display_name,omitempty"`
	Port        string         `json:"port,omitempty"`
	Dest        string         `json:"dest,omitempty"`
	Config      string         `json:"config,omitempty"`
	Tags        []string       `json:"tags,omitempty"`
}

// NodeApplyOutcome reports what ApplyNodeProfile created or skipped on one target node.
type NodeApplyOutcome struct {
	NodeID   int64  `json:"node_id"`
	NodeName string `json:"node_name"`
	Created  int    `json:"created"`
	Skipped  int    `json:"skipped"`
	Removed  int    `json:"removed,omitempty"`
	// Error is why the node got nothing: the code the API refuses the same inbound alone
	// with, or internal for a failure of the panel's own, whose text stays in its log.
	// ErrorValue is what the code's text names, when it names something.
	Error      string `json:"error,omitempty"`
	ErrorValue string `json:"error_value,omitempty"`
	// Err is the error itself, for the API to word as Error: it is never sent.
	Err error `json:"-"`
}

// DecodeProfileItems parses stored JSON profile items.
func DecodeProfileItems(raw []byte) ([]ProfileItem, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []ProfileItem
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

// RedactProfileItems hides the secrets items keep (a custom template's, a schema item's own
// keys) from a reader that may not see them, as an inbound's template is hidden from it.
func RedactProfileItems(items []ProfileItem) {
	for i := range items {
		if items[i].Config != "" {
			items[i].Config = proto.Redact(items[i].Config)
		}
		if items[i].Fields != nil {
			proto.RedactFields(items[i].Fields)
		}
	}
}

// ValidateProfileItems validates every item inside a connection profile before saving.
func ValidateProfileItems(items []ProfileItem) error {
	if len(items) == 0 {
		return ErrProfileEmpty
	}
	for _, it := range items {
		// What a reader got hidden (RedactProfileItems) comes back as proto.Hidden: saved, it
		// would become the key of every node the profile is applied to.
		if strings.Contains(it.Config, proto.Hidden) || hasHiddenValue(it.Fields) {
			return ErrProfileHidden
		}
		switch {
		case it.Preset == presets.Custom:
			t, err := proto.Parse(it.Config)
			if err != nil {
				return err
			}
			if err := proto.Validate(t, proto.Options{AnyDest: true}); err != nil {
				return err
			}
		case it.Preset != "":
			if _, ok := presets.Get(it.Preset); !ok {
				return ErrUnknownPreset
			}
		case it.Type != "":
			if _, err := proto.BuildFromSchema(it.Type, it.Fields, false); err != nil {
				return err
			}
		default:
			return ErrUnknownPreset
		}
		if it.Port != "" {
			if err := checkNewPort(it.Port); err != nil {
				return err
			}
		}
	}
	return nil
}

// EncodeProfileItems validates and serializes profile items to JSON for storage.
func EncodeProfileItems(items []ProfileItem) (json.RawMessage, error) {
	if err := ValidateProfileItems(items); err != nil {
		return nil, err
	}
	b, err := json.Marshal(items)
	if err != nil {
		return nil, err
	}
	return b, nil
}

// ApplyNodeProfile applies a saved connection profile to the given node IDs, each node on a
// transaction of its own. Non-replace mode adds each profile item that does not yet exist (by
// preset or display_name/type) on each node, picking free ports when defaults conflict;
// replace mode first removes the inbounds whose going leaves every tariff a server
// (removableInbounds). An outcome's Err says why its node got nothing.
func ApplyNodeProfile(ctx context.Context, st *store.Store, inbounds *Inbounds, profileID int64, nodeIDs []int64, replace bool) ([]NodeApplyOutcome, error) {
	items, err := profileItems(ctx, st.Q, profileID)
	if err != nil {
		return nil, err
	}
	nodes, err := st.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]db.Node, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	seen := map[int64]bool{}
	var results []NodeApplyOutcome
	for _, nid := range nodeIDs {
		if nid <= 0 || seen[nid] {
			continue
		}
		seen[nid] = true
		node, ok := byID[nid]
		if !ok {
			results = append(results, NodeApplyOutcome{NodeID: nid, Err: ErrUnknownNode})
			continue
		}
		results = append(results, applyProfileTo(ctx, st, inbounds, node, items, replace))
	}
	return results, nil
}

// profileItems are the items of profile id; a profile without any is ErrProfileEmpty.
func profileItems(ctx context.Context, q *db.Queries, id int64) ([]ProfileItem, error) {
	prof, err := q.GetNodeProfile(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnknownProfile
	}
	if err != nil {
		return nil, err
	}
	items, err := DecodeProfileItems(prof.Items)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrProfileEmpty
	}
	return items, nil
}

// applyProfileTo applies items to node. The new inbounds are checked by the node over the
// network, so they are planned before the transaction, on the node's inbounds as they are
// then; the transaction writes only while they are still those, and the plan is made again
// on what another admin, the CLI or the automatic moves changed meanwhile.
func applyProfileTo(ctx context.Context, st *store.Store, inbounds *Inbounds, node db.Node, items []ProfileItem, replace bool) NodeApplyOutcome {
	res := NodeApplyOutcome{NodeID: node.ID, NodeName: node.Name, Err: ErrInboundChanged}
	for range updateTries {
		p, err := planProfile(ctx, st.Q, inbounds, node, items, replace)
		if err != nil {
			res.Err = err
			return res
		}
		res.Removed, res.Created, err = p.write(ctx, st, inbounds)
		if errors.Is(err, errStale) {
			continue
		}
		if res.Err = err; err == nil {
			res.Skipped = p.skipped
		}
		return res
	}
	return res
}

// profilePlan is what applying a profile does to a node, planned on the node's inbounds as
// they were (existing): the inbounds to remove (replace mode) and the ones to create.
type profilePlan struct {
	node     db.Node
	replace  bool
	existing []db.Inbound
	remove   []int64
	create   []preparedInbound
	skipped  int
}

func planProfile(ctx context.Context, q *db.Queries, inbounds *Inbounds, node db.Node, items []ProfileItem, replace bool) (profilePlan, error) {
	p := profilePlan{node: node, replace: replace}
	var err error
	if p.existing, err = q.ListNodeInbounds(ctx, node.ID); err != nil {
		return p, err
	}
	leaving := map[int64]bool{}
	if replace {
		if p.remove, err = removableInbounds(ctx, q, p.existing); err != nil {
			return p, err
		}
		for _, id := range p.remove {
			leaving[id] = true
		}
	}
	for _, it := range items {
		if !replace && profileItemExists(p.existing, it) {
			p.skipped++
			continue
		}
		prep, err := inbounds.prepareInbound(ctx, NewInbound{
			NodeID:      node.ID,
			Preset:      it.Preset,
			Type:        it.Type,
			Fields:      it.Fields,
			DisplayName: it.DisplayName,
			Port:        it.Port,
			Dest:        it.Dest,
			Config:      it.Config,
			Tags:        slices.Clone(it.Tags),
		}, p.create, leaving)
		if err != nil {
			return p, err
		}
		p.create = append(p.create, prep)
	}
	return p, nil
}

// write carries p out on one transaction. The ports and names of the new inbounds were
// chosen on the node's inbounds p was planned on, and around the ones it removes: while the
// node has other inbounds now, or replace mode would remove others, it is errStale and
// writes nothing.
func (p profilePlan) write(ctx context.Context, st *store.Store, inbounds *Inbounds) (removed, created int, err error) {
	err = st.Tx(ctx, func(q *db.Queries) error {
		removed, created = 0, 0 // the transaction may run again (Store.Tx): only the committed one counts
		if err := p.checkUnchanged(ctx, q); err != nil {
			return err
		}
		for _, id := range p.remove {
			if err := q.DeleteInbound(ctx, id); err != nil {
				return err
			}
			removed++
		}
		if _, err := DropRoutingInbounds(ctx, q, p.remove, inbounds.now().Unix()); err != nil {
			return err
		}
		for _, prep := range p.create {
			if _, err := inbounds.writeInbound(ctx, q, prep); err != nil {
				return err
			}
			created++
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return removed, created, nil
}

// checkUnchanged is errStale while the node's inbounds are not the ones p was planned on, or
// replace mode would remove others of them now.
func (p profilePlan) checkUnchanged(ctx context.Context, q *db.Queries) error {
	cur, err := q.ListNodeInbounds(ctx, p.node.ID)
	if err != nil {
		return err
	}
	if !slices.Equal(cur, p.existing) {
		return errStale
	}
	if p.replace {
		remove, err := removableInbounds(ctx, q, cur)
		if err != nil {
			return err
		}
		if !slices.Equal(remove, p.remove) {
			return errStale
		}
	}
	return nil
}

// removableInbounds are the inbounds of existing that may go together: those whose going
// leaves every tariff of chosen servers a server. They are taken in order, each against the
// ones taken before it: a tariff that keeps to two of them would lose both at once.
func removableInbounds(ctx context.Context, q *db.Queries, existing []db.Inbound) ([]int64, error) {
	pins, err := q.ListTariffInboundPins(ctx)
	if err != nil {
		return nil, err
	}
	left := map[int64]int{}        // tariff → its inbounds that stay
	keepers := map[int64][]int64{} // inbound → the tariffs that keep to it
	for _, p := range pins {
		left[p.TariffID]++
		keepers[p.InboundID] = append(keepers[p.InboundID], p.TariffID)
	}
	var ids []int64
	for _, in := range existing {
		if slices.ContainsFunc(keepers[in.ID], func(t int64) bool { return left[t] == 1 }) {
			continue // a tariff's last server
		}
		for _, t := range keepers[in.ID] {
			left[t]--
		}
		ids = append(ids, in.ID)
	}
	return ids, nil
}

// profileItemExists says whether a node has an item already: by its name when it has one (a
// node's names are its own, writeInbound refuses a second), else by its preset or its type
// (a custom item's is its template's), on its port when the item names one. Applying a
// profile again then adds nothing.
func profileItemExists(existing []db.Inbound, it ProfileItem) bool {
	if name := strings.TrimSpace(it.DisplayName); name != "" {
		return slices.ContainsFunc(existing, func(r db.Inbound) bool { return strings.EqualFold(ProxyName(r), name) })
	}
	typ := it.Type
	if it.Preset == presets.Custom {
		if t, err := proto.Parse(it.Config); err == nil {
			typ = t.Type()
		}
	}
	return slices.ContainsFunc(existing, func(r db.Inbound) bool {
		if it.Port != "" && r.Port != it.Port {
			return false
		}
		if it.Preset != "" && it.Preset != presets.Custom {
			return r.Preset == it.Preset
		}
		return typ != "" && inboundType(r) == typ
	})
}

// inboundType is the protocol of an inbound's template; "" when it does not parse.
func inboundType(in db.Inbound) string {
	t, err := proto.Parse(in.Config)
	if err != nil {
		return ""
	}
	return t.Type()
}
