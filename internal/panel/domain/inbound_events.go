package domain

import (
	"context"
	"reflect"
	"slices"
	"time"

	"mikan/internal/panel/action"
	"mikan/internal/panel/events"
	"mikan/internal/panel/events/feed"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// toldInbound tells the addons what changed of an inbound, prev before and saved after, in the
// transaction that changed it; nothing when it is what it was.
func toldInbound(ctx context.Context, q *db.Queries, now time.Time, prev, saved db.Inbound) error {
	changed := inboundChanges(prev, saved)
	if len(changed) == 0 {
		return nil
	}
	return feed.Emit(ctx, q, now, events.InboundChanged, 0, 0,
		events.Inbound{InboundID: saved.ID, NodeID: saved.NodeID, Changed: changed, By: string(action.By(ctx))}, "")
}

// inboundChanges names what differs between two rows of an inbound, never a value of it.
func inboundChanges(prev, next db.Inbound) []string {
	return append(changedNames([]change{
		{"enabled", prev.Enabled != next.Enabled},
		{"port", prev.Port != next.Port},
		{"listen", prev.Listen != next.Listen},
		{"auto_port", prev.AutoPort != next.AutoPort},
		{"auto_sni", prev.AutoSni != next.AutoSni},
		{"in_auto", prev.NoAuto != next.NoAuto},
		{"outbound", prev.Outbound != next.Outbound || prev.ExitNodeID != next.ExitNodeID},
		{"pool", prev.PoolID != next.PoolID},
		{"tags", prev.Tags != next.Tags},
		{"display_name", prev.DisplayName != next.DisplayName},
		{"cert", prev.CertPem != next.CertPem || prev.KeyPem != next.KeyPem},
	}), templateChanges(prev.Config, next.Config)...)
}

// templateChanges is "config" for any change of the template, however it is written, after the
// names of the parts an addon may look for: the site it answers as, the names its clients send
// and where they connect.
func templateChanges(prev, next string) []string {
	if prev == next {
		return nil
	}
	a, aErr := proto.Parse(prev)
	b, bErr := proto.Parse(next)
	if aErr != nil || bErr != nil {
		return []string{"config"}
	}
	aDest, aNames := proto.RealityDest(a)
	bDest, bNames := proto.RealityDest(b)
	return changedNames([]change{
		{"dest", aDest != bDest},
		{"sni", !slices.Equal(aNames, bNames) || a.Ext().Client.SNI != b.Ext().Client.SNI},
		{"client", clientTarget(a) != clientTarget(b)},
		{"config", !reflect.DeepEqual(a, b)},
	})
}
