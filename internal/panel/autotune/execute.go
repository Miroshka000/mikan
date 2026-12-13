package autotune

import (
	"context"
	"errors"
	"strings"
	"time"

	"mikan/internal/panel/audit"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
)

// What a round does about a blocked port: the move to a free one, written and recorded.

// remedy tries the next step for an inbound that stays cut off: a new target when the apps
// saw its handshake fail (rep) or its REALITY target is down, else a new port, and a new
// target when the port did not help. Each change keeps why, what the detector saw.
func (t *Tuner) remedy(ctx context.Context, w *world, n db.Node, x db.Inbound, rep ReportVerdict, why Why) {
	tpl, err := proto.Parse(x.Config)
	if err != nil {
		return
	}
	dest, _ := presets.Dest(tpl)
	// Hopping ranges are the admin's, and so are the port and the site a proxy in front
	// forwards by.
	portOK := w.portOn && x.AutoPort != 0 && !strings.Contains(x.Port, "-") && !domain.ListenPinsPort(x.Listen)
	sniOK := w.sniOn && x.AutoSni != 0 && dest != "" && !domain.ListenPinsSNI(x.Listen)
	h := t.history(w, x.ID)
	switch {
	case !portOK && !sniOK:
		t.setStuck(x.ID, "off")
		return
	case h.recent >= t.o.MaxChanges:
		t.setStuck(x.ID, "exhausted")
		return
	}
	portFree := w.now.Sub(h.lastPort) >= t.o.Cooldown
	sniFree := w.now.Sub(h.lastSNI) >= t.o.Cooldown
	if sniOK && sniFree && t.replaceTargetFirst(ctx, w, n, x, tpl, rep, why) {
		return
	}
	if portOK && portFree {
		t.movePort(ctx, w, n, x, "blocked", why)
		return
	}
	if sniOK && sniFree && (!portOK || !h.lastPort.IsZero() && w.now.Sub(h.lastPort) >= t.o.Escalate) {
		reason := "still_blocked"
		if h.lastPort.IsZero() {
			reason = "blocked"
		}
		t.replaceTarget(ctx, w, n, x, tpl, reason, why)
		return
	}
	// Every step that is due was tried above: here the port or the target changed lately,
	// and after a port move another target waits for Escalate.
	t.setStuck(x.ID, "waiting")
}

// replaceTargetFirst gives x a new target before a new port is tried, when the site is what
// fails: the apps saw its handshake fail (rep), or its REALITY target is down. It reports
// whether the target changed.
func (t *Tuner) replaceTargetFirst(ctx context.Context, w *world, n db.Node, x db.Inbound, tpl proto.Template, rep ReportVerdict, why Why) bool {
	// The apps saw the handshake fail or cut: the DPI blocks the site's name, which a new
	// port would keep. Without another site, the steps below still may help.
	if rep.CutOff() && rep.Handshakes() && t.replaceTarget(ctx, w, n, x, tpl, "blocked", why) {
		return true
	}
	// Cut off and the target fails: one failed check is enough here. Without another
	// target, a new port may still help.
	r, err := t.checkTarget(ctx, n.ID, x, tpl, false)
	return err == nil && !r.OK && t.replaceTarget(ctx, w, n, x, tpl, "target_down", why)
}

// nodePorts is node's port map with what its server listens on, as the node last said.
func (t *Tuner) nodePorts(ctx context.Context, n db.Node) (domain.PortMap, error) {
	ports, err := domain.NodePorts(ctx, t.st.Q, n)
	if err != nil {
		return ports, err
	}
	if hv, ok := t.nodes.Health(n.ID); ok {
		ports = ports.WithHost(hv.HostPorts())
	}
	return ports, nil
}

func (t *Tuner) movePort(ctx context.Context, w *world, n db.Node, x db.Inbound, reason string, why Why) {
	network := domain.InboundNetwork(x)
	ports, err := t.nodePorts(ctx, n)
	if err != nil {
		t.log.Error("autotune: node ports", "node", n.ID, "err", err)
		return
	}
	abandoned := t.leftPorts(w.events, n.ID, network, w.now)
	abandoned[x.Port] = true
	free := FreePorts(ports, network, abandoned, w.anyPort)
	if len(free) == 0 {
		t.setStuck(x.ID, "no_port")
		return
	}
	port := free[t.pick(len(free))]
	// The admin or a move off a busy port may have moved it since the round read it: then
	// their port stands.
	prev, next, err := t.inbounds.Update(ctx, x.ID, domain.InboundPatch{Port: &port, FromPort: &x.Port})
	if errors.Is(err, domain.ErrInboundChanged) {
		t.log.Info("autotune: move port: the inbound changed meanwhile, left as it is", "node", n.ID, "inbound", x.Name)
		return
	}
	if err != nil {
		t.log.Error("autotune: move port", "node", n.ID, "inbound", x.Name, "err", err)
		return
	}
	t.changed(ctx, w, n, next, db.AddInboundEventParams{Kind: "port", Network: network, OldValue: prev.Port, NewValue: next.Port, Reason: reason, Evidence: why.Encode()})
}

// changed records an automatic change of a round and updates the round's view.
func (t *Tuner) changed(ctx context.Context, w *world, n db.Node, next db.Inbound, e db.AddInboundEventParams) {
	ev := t.record(ctx, w.now, n, next, e)
	list := w.inbounds[n.ID]
	for i := range list {
		if list[i].ID == next.ID {
			list[i] = next
		}
	}
	w.events = append(w.events, ev)
}

// journal writes an automatic change into the admin's journal. The change is made: a journal
// that does not take it is told in the log.
func (t *Tuner) journal(ctx context.Context, now time.Time, e audit.Entry) {
	if err := audit.Write(ctx, t.st.Q, now, e); err != nil {
		t.log.Warn("autotune: journal not written", "action", e.Action, "target", e.TargetID, "err", err)
	}
}

// record writes down an automatic change (the event the admin's alerts read, the audit
// entry) and pushes it to the node. Clients get it with their next subscription update;
// until then the url-test groups route around.
func (t *Tuner) record(ctx context.Context, now time.Time, n db.Node, next db.Inbound, e db.AddInboundEventParams) db.InboundEvent {
	e.InboundID, e.NodeID, e.CreatedAt = next.ID, n.ID, now.Unix()
	if err := t.st.Q.AddInboundEvent(ctx, e); err != nil {
		t.log.Error("autotune: record event", "err", err)
	}
	t.journal(ctx, now, audit.Entry{Action: "auto.inbound_" + e.Kind, TargetType: "inbound", TargetID: next.Name,
		Details: map[string]any{"node": n.ID, "old": e.OldValue, "new": e.NewValue, "reason": e.Reason}})
	t.log.Warn("autotune: inbound changed", "node", n.ID, "inbound", next.Name, "kind", e.Kind, "old", e.OldValue, "new", e.NewValue, "reason", e.Reason)
	t.mu.Lock()
	s := t.stateLocked(next.ID)
	// What the activity said was of the old port or site.
	s.CutOff, s.Since, s.Stuck, s.fails, s.activityCut = false, time.Time{}, "", 0, false
	if e.Kind == "sni" {
		s.TargetAt = time.Time{}
	}
	t.mu.Unlock()
	t.changes.SlotsChanged()
	return db.InboundEvent{InboundID: e.InboundID, NodeID: e.NodeID, Kind: e.Kind, Network: e.Network,
		OldValue: e.OldValue, NewValue: e.NewValue, Reason: e.Reason, CreatedAt: e.CreatedAt, Evidence: e.Evidence}
}
