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
	Error    string `json:"error,omitempty"`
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

// ApplyNodeProfile applies a saved connection profile to the given node IDs.
// Non-replace mode adds each profile item that does not yet exist (by preset or display_name/type)
// on each node, picking free ports when defaults conflict.
func ApplyNodeProfile(ctx context.Context, st *store.Store, inbounds *Inbounds, profileID int64, nodeIDs []int64, replace bool) ([]NodeApplyOutcome, error) {
	prof, err := st.Q.GetNodeProfile(ctx, profileID)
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

	seen := map[int64]bool{}
	var results []NodeApplyOutcome
	for _, nid := range nodeIDs {
		if nid <= 0 || seen[nid] {
			continue
		}
		seen[nid] = true
		node, err := st.Q.GetNode(ctx, nid)
		if errors.Is(err, sql.ErrNoRows) {
			results = append(results, NodeApplyOutcome{NodeID: nid, Error: ErrUnknownNode.Error()})
			continue
		}
		if err != nil {
			results = append(results, NodeApplyOutcome{NodeID: nid, Error: err.Error()})
			continue
		}
		res := NodeApplyOutcome{NodeID: node.ID, NodeName: node.Name}
		existing, err := st.Q.ListNodeInbounds(ctx, node.ID)
		if err != nil {
			res.Error = err.Error()
			results = append(results, res)
			continue
		}
		var removeIDs []int64
		ignoreIDs := map[int64]bool{}
		if replace {
			removeIDs, err = unpinnedInboundIDs(ctx, st.Q, existing)
			if err != nil {
				res.Error = err.Error()
				results = append(results, res)
				continue
			}
			for _, id := range removeIDs {
				ignoreIDs[id] = true
			}
		}
		var prepared []preparedInbound
		var reserved []PortSpec
		skipped := 0
		var prepErr error
		for _, it := range items {
			if !replace && profileItemExists(existing, it) {
				skipped++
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
			}, reserved, ignoreIDs)
			if err != nil {
				prepErr = err
				break
			}
			reserved = append(reserved, PortSpec{Port: prep.port, Network: prep.network})
			prepared = append(prepared, prep)
		}
		if prepErr != nil {
			res.Error = prepErr.Error()
			results = append(results, res)
			continue
		}
		removed := 0
		created := 0
		if err := st.Tx(ctx, func(q *db.Queries) error {
			removed, created = 0, 0 // the transaction may run again (Store.Tx): only the committed one counts
			if replace {
				curExisting, err := q.ListNodeInbounds(ctx, node.ID)
				if err != nil {
					return err
				}
				txRemoveIDs, err := unpinnedInboundIDs(ctx, q, curExisting)
				if err != nil {
					return err
				}
				for _, id := range txRemoveIDs {
					if err := q.DeleteInbound(ctx, id); err != nil {
						return err
					}
					removed++
				}
			}
			for _, prep := range prepared {
				if _, err := inbounds.writeInbound(ctx, q, prep); err != nil {
					return err
				}
				created++
			}
			return nil
		}); err != nil {
			res.Error = err.Error()
			results = append(results, res)
			continue
		}
		res.Removed = removed
		res.Created = created
		res.Skipped = skipped
		results = append(results, res)
	}
	return results, nil
}

func unpinnedInboundIDs(ctx context.Context, q *db.Queries, existing []db.Inbound) ([]int64, error) {
	var ids []int64
	for _, r := range existing {
		left, err := q.TariffsLeftWithoutServers(ctx, db.TariffsLeftWithoutServersParams{InboundID: r.ID})
		if err != nil {
			return nil, err
		}
		if len(left) == 0 {
			ids = append(ids, r.ID)
		}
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
