package domain

import (
	"context"
	"net/netip"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Routing is the server's routing: external proxies, groups, profiles of rules and the
// profiles of each node. Every change is checked whole before it is saved: the refusals are
// *RoutingError (422) and *RoutingInUseError (409), and a change that sends a node's traffic
// through another node gives that node its relay and the source its key there (UseExit), in
// the same transaction, or is refused with the chain's routing_exit_* code.
type Routing struct {
	Store *store.Store
	// Geo are the panel's geo bases; nil: none, and a rule naming GEOSITE or GEOIP is refused
	// (routing_geo_missing).
	Geo GeoBases
	// Resolve looks a name up for the checks that judge where it leads (an external proxy's
	// server, the route test's host); nil: the system's resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Host is what listens on a node's server, for the relays the routing makes.
	Host HostLookup
	Now  func() time.Time
}

func (r *Routing) now() time.Time {
	if r.Now == nil {
		return time.Now()
	}
	return r.Now()
}

func (r *Routing) ListOutbounds(ctx context.Context) ([]EgressOutbound, error) {
	rows, err := r.Store.Q.ListEgressOutbounds(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]EgressOutbound, 0, len(rows))
	for _, row := range rows {
		o, err := outboundView(row)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

func (r *Routing) CreateOutbound(ctx context.Context, in EgressOutboundInput) (EgressOutbound, error) {
	return r.saveOutbound(ctx, 0, in)
}

// UpdateOutbound replaces external proxy id; ErrNotFound when there is none.
func (r *Routing) UpdateOutbound(ctx context.Context, id int64, in EgressOutboundInput) (EgressOutbound, error) {
	return r.saveOutbound(ctx, id, in)
}

// DeleteOutbound deletes external proxy id: *RoutingInUseError while a rule or a group names it.
func (r *Routing) DeleteOutbound(ctx context.Context, id int64) error {
	return r.Store.Tx(ctx, func(q *db.Queries) error {
		refs, err := routingRefs(ctx, q, TargetExt, id)
		if err != nil {
			return err
		}
		if len(refs) > 0 {
			return &RoutingInUseError{Refs: refs}
		}
		n, err := q.DeleteEgressOutbound(ctx, id)
		if err == nil && n == 0 {
			return ErrNotFound
		}
		return err
	})
}

// OutboundSecret reads external proxy id with its secret, for a node alone (the probe);
// ErrNotFound when there is none.
func (r *Routing) OutboundSecret(ctx context.Context, id int64) (EgressOutboundSecret, error) {
	row, err := r.Store.Q.GetEgressOutbound(ctx, id)
	if err != nil {
		return EgressOutboundSecret{}, notFound(err)
	}
	return outboundSecret(row)
}

// ExtFor is external proxy o as a node gets it (EXT-<id>), its secret included.
func ExtFor(o EgressOutboundSecret) nodeapi.ExtOutbound {
	return nodeapi.NormalizeExt(nodeapi.ExtOutbound{Name: nodeapi.ExtName(o.ID), Type: o.Type, Server: o.Server, Port: o.Port,
		IPVersion: o.IPVersion, Secret: o.Secret, ExtSettings: o.Config})
}

// outboundDraft is an external proxy as the admin gives it, checked but for its secret,
// which depends on the one saved (outboundDraft.secret).
type outboundDraft struct {
	name, note string
	ext        nodeapi.ExtOutbound
	clear      bool
	enabled    bool
}

// draftOutbound checks in but for its secret; the server, a name, is looked up here, before
// any transaction.
func (r *Routing) draftOutbound(ctx context.Context, in EgressOutboundInput) (outboundDraft, error) {
	name, err := routingName("name", in.Name, false)
	if err != nil {
		return outboundDraft{}, err
	}
	note, err := routingNote("note", in.Note)
	if err != nil {
		return outboundDraft{}, err
	}
	ext := nodeapi.NormalizeExt(nodeapi.ExtOutbound{Type: in.Type, Server: in.Server, Port: in.Port, IPVersion: in.IPVersion,
		Secret: in.Secret, ExtSettings: in.Config})
	// CheckExt names the server first: anything else it says waits for the secret.
	if nodeapi.CheckExt(ext, false) == "server" || !r.leadsPublic(ctx, ext.Server) {
		return outboundDraft{}, extFieldErr("server", in.Server)
	}
	return outboundDraft{name: name, note: note, ext: ext, clear: in.ClearSecret, enabled: in.Enabled}, nil
}

// secret is what the proxy keeps: none when the admin clears it, a new one, else the one
// saved for the same type (cur nil: a new proxy).
func (d outboundDraft) secret(cur *db.EgressOutbound) string {
	switch {
	case d.clear:
		return ""
	case d.ext.Secret != "":
		return d.ext.Secret
	case cur != nil && cur.Type == d.ext.Type:
		return cur.Secret
	}
	return ""
}

// saveOutbound creates (id 0) or replaces external proxy id.
func (r *Routing) saveOutbound(ctx context.Context, id int64, in EgressOutboundInput) (EgressOutbound, error) {
	d, err := r.draftOutbound(ctx, in)
	if err != nil {
		return EgressOutbound{}, err
	}
	var out EgressOutbound
	err = r.Store.Tx(ctx, func(q *db.Queries) error {
		row, err := r.writeOutbound(ctx, q, id, d)
		if err != nil {
			return err
		}
		out, err = outboundView(row)
		return err
	})
	return out, err
}

func (r *Routing) writeOutbound(ctx context.Context, q *db.Queries, id int64, d outboundDraft) (db.EgressOutbound, error) {
	rows, err := q.ListEgressOutbounds(ctx)
	if err != nil {
		return db.EgressOutbound{}, err
	}
	cur, err := claim(rows, id, d.name, MaxEgressOutbounds, func(o db.EgressOutbound) (int64, string) { return o.ID, o.Name })
	if err != nil {
		return db.EgressOutbound{}, err
	}
	ext := d.ext
	ext.Secret = d.secret(cur)
	ext = nodeapi.NormalizeExt(ext)
	if field := nodeapi.CheckExt(ext, false); field != "" {
		return db.EgressOutbound{}, extFieldErr(field, ext.Server)
	}
	at, config := r.now().Unix(), mustJSON(ext.ExtSettings)
	var row db.EgressOutbound
	if cur == nil {
		row, err = q.CreateEgressOutbound(ctx, db.CreateEgressOutboundParams{Name: d.name, Type: ext.Type, Server: ext.Server,
			Port: int32(ext.Port), IpVersion: ext.IPVersion, ConfigJson: config, Secret: ext.Secret, Enabled: d.enabled,
			Note: d.note, At: at})
	} else {
		row, err = q.UpdateEgressOutbound(ctx, db.UpdateEgressOutboundParams{ID: id, Name: d.name, Type: ext.Type, Server: ext.Server,
			Port: int32(ext.Port), IpVersion: ext.IPVersion, ConfigJson: config, Secret: ext.Secret, Enabled: d.enabled,
			Note: d.note, At: at})
	}
	return row, nameConflict(err)
}
