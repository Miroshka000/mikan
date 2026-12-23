package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// The panel sets a TLS fingerprint in three places: its own (settings.KeyFingerprint), which
// every protocol without one of its own sends, a protocol's own (mikan.client.fingerprint of
// its template, the same at each of its addresses), and an external proxy's, which the nodes
// dial it with (nodeapi.ExtSettings.Fingerprint). An outdated one (proto.OutdatedFingerprint)
// sends the hello of a browser nobody runs any more, which tells a DPI the connection is a
// proxy's. The admin sees where one is set and replaces them all at once; nothing changes by
// itself.

// OutdatedInbound is a protocol whose own fingerprint is outdated.
type OutdatedInbound struct {
	ID          int64  `json:"id"`
	Name        string `json:"name" doc:"Имя подключения в панели"`
	NodeID      int64  `json:"node_id"`
	NodeName    string `json:"node_name" doc:"Имя ноды; у своей ноды панели бывает пустым"`
	Fingerprint string `json:"fingerprint"`
}

// OutdatedOutbound is an external proxy of the server's routing whose fingerprint is
// outdated.
type OutdatedOutbound struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Fingerprint string `json:"fingerprint"`
}

// FingerprintFor is what replaces an outdated fingerprint where one must be named (an
// external proxy's, the panel's own): the panel's own, shared, when it is a recommended one
// (proto.RecommendedFingerprints), else proto.DefaultFingerprint. A protocol's is cleared
// instead, so it follows the panel's.
func FingerprintFor(shared string) string {
	if slices.Contains(proto.RecommendedFingerprints, shared) {
		return shared
	}
	return proto.DefaultFingerprint
}

// OutdatedFingerprints are the protocols whose own fingerprint is outdated, in the order of
// their ids. A protocol whose clients dial without uTLS (QUIC, a shared key) sends none, so a
// fingerprint left in its template is not one of them.
func (s *Inbounds) OutdatedFingerprints(ctx context.Context) ([]OutdatedInbound, error) {
	ins, err := s.st.Q.ListInbounds(ctx)
	if err != nil {
		return nil, err
	}
	nodes, err := s.st.Q.ListNodes(ctx)
	if err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(nodes))
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	out := []OutdatedInbound{}
	for _, in := range ins {
		t, err := proto.Parse(in.Config)
		if err != nil || !proto.UsesFingerprint(t) {
			continue
		}
		if fp := t.Ext().Client.Fingerprint; proto.OutdatedFingerprint(fp) {
			out = append(out, OutdatedInbound{ID: in.ID, Name: in.Name, NodeID: in.NodeID, NodeName: names[in.NodeID], Fingerprint: fp})
		}
	}
	return out, nil
}

// OutdatedFingerprints are the external proxies whose fingerprint is outdated, in the order
// of their ids. Only a VLESS one has a fingerprint (nodeapi.NormalizeExt).
func (r *Routing) OutdatedFingerprints(ctx context.Context) ([]OutdatedOutbound, error) {
	list, err := r.ListOutbounds(ctx)
	if err != nil {
		return nil, err
	}
	out := []OutdatedOutbound{}
	for _, o := range list {
		if fp := o.Config.Fingerprint; o.Type == nodeapi.ExtVLESS && proto.OutdatedFingerprint(fp) {
			out = append(out, OutdatedOutbound{ID: o.ID, Name: o.Name, Fingerprint: fp})
		}
	}
	return out, nil
}

// SetOutboundFingerprint gives external proxy id the fingerprint fp and keeps the rest as it
// is saved: no other field is checked anew, its server not looked up again. ErrNotFound when
// there is none; a refusal of fp is the one of the proxy's form (*RoutingError).
func (r *Routing) SetOutboundFingerprint(ctx context.Context, id int64, fp string) (EgressOutbound, error) {
	var out EgressOutbound
	err := r.Store.Tx(ctx, func(q *db.Queries) error {
		row, err := q.GetEgressOutbound(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var cfg nodeapi.ExtSettings
		if err := json.Unmarshal([]byte(row.ConfigJson), &cfg); err != nil {
			return err
		}
		cfg.Fingerprint = fp
		ext := nodeapi.NormalizeExt(nodeapi.ExtOutbound{Type: row.Type, Server: row.Server, Port: int(row.Port), IPVersion: row.IpVersion,
			Secret: row.Secret, ExtSettings: cfg})
		if field := nodeapi.CheckExt(ext, false); field != "" {
			return extFieldErr(field, ext.Server)
		}
		row, err = q.UpdateEgressOutbound(ctx, db.UpdateEgressOutboundParams{ID: id, Name: row.Name, Type: row.Type, Server: row.Server,
			Port: row.Port, IpVersion: row.IpVersion, ConfigJson: mustJSON(ext.ExtSettings), Secret: row.Secret, Enabled: row.Enabled,
			Note: row.Note, At: r.now().Unix()})
		if err != nil {
			return err
		}
		out, err = outboundView(row)
		return err
	})
	return out, err
}
