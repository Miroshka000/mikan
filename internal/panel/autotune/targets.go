package autotune

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/domain"
	"mikan/internal/panel/presets"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
	"mikan/internal/proto"
	"mikan/internal/scan"
)

// The REALITY targets: every one checked from its node, one that keeps failing replaced by a
// site next to the server, and a fresh inbound moved off the stock site.

// checkTarget tests an inbound's REALITY target on its node; a check younger than
// CheckEvery is reused unless fresh is set.
func (t *Tuner) checkTarget(ctx context.Context, nodeID int64, x db.Inbound, tpl proto.Template, fresh bool) (nodeapi.TargetResult, error) {
	dest, names := presets.Dest(tpl)
	t.mu.Lock()
	s := t.stateLocked(x.ID)
	cached := !fresh && !s.TargetAt.IsZero() && t.now().Sub(s.TargetAt) < t.o.CheckEvery
	last := nodeapi.TargetResult{OK: s.TargetOK, Error: s.TargetError}
	t.mu.Unlock()
	if cached {
		return last, nil
	}
	req := nodeapi.TargetCheckRequest{Dest: dest}
	if len(names) > 0 {
		req.SNI = names[0]
	}
	r, err := t.nodes.CheckTarget(ctx, nodeID, req)
	if err != nil {
		t.log.Debug("autotune: check target", "node", nodeID, "inbound", x.Name, "err", err)
		return r, err
	}
	now := t.now()
	t.mu.Lock()
	s = t.stateLocked(x.ID)
	s.TargetOK, s.TargetError, s.TargetAt = r.OK, scan.Problem(r), now
	if r.OK {
		s.fails = 0
	} else {
		s.fails++
		t.failed[strings.ToLower(dest)] = now
	}
	t.mu.Unlock()
	return r, nil
}

// checkTargets checks every REALITY target and replaces one that failed TargetFails
// checks in a row. Targets are checked even with replacement off: the admin sees them.
// The nodes are asked side by side, one goroutine each (a node that does not answer holds
// only its own checks), and a site shared by several inbounds of a node is asked about
// once; the replacements, which read what the checks found, follow in the nodes' order.
func (t *Tuner) checkTargets(ctx context.Context, w *world) {
	found := make([][]targetCandidate, len(w.nodes))
	stock := make([][]targetCandidate, len(w.nodes)) // on the site a fresh inbound starts with, and it answers
	var wg sync.WaitGroup
	for i, n := range w.nodes {
		wg.Go(func() { found[i], stock[i] = t.checkNodeTargets(ctx, w, n) })
	}
	wg.Wait()
	for _, list := range found {
		for _, c := range list {
			if ctx.Err() != nil {
				return
			}
			t.replaceFailedTarget(ctx, w, c)
		}
	}
	for _, list := range stock {
		for _, c := range list {
			if ctx.Err() != nil {
				return
			}
			t.leaveStockSite(ctx, w, c.n, c.x, c.tpl)
		}
	}
}

// targetCandidate is an inbound of node n whose REALITY target a round may change.
type targetCandidate struct {
	n   db.Node
	x   db.Inbound
	tpl proto.Template
}

// checkNodeTargets checks the REALITY targets of node n's enabled inbounds, a site shared by
// several of them once: found are the inbounds whose target failed, stock those on the site a
// fresh inbound starts with, which answers.
func (t *Tuner) checkNodeTargets(ctx context.Context, w *world, n db.Node) (found, stock []targetCandidate) {
	seen := map[string]*nodeapi.TargetResult{} // dest/sni → the answer, nil: it failed to be asked
	for _, x := range w.inbounds[n.ID] {
		if x.Enabled == 0 || ctx.Err() != nil {
			continue
		}
		tpl, err := proto.Parse(x.Config)
		if err != nil {
			continue
		}
		dest, names := presets.Dest(tpl)
		if dest == "" {
			continue
		}
		r := t.checkTargetOnce(ctx, seen, n, x, tpl, dest, names)
		if r == nil {
			continue
		}
		if !r.OK {
			found = append(found, targetCandidate{n, x, tpl})
		} else if dest == presets.DefaultDest {
			stock = append(stock, targetCandidate{n, x, tpl})
		}
	}
	return found, stock
}

// checkTargetOnce checks x's REALITY target (dest, names) and returns the answer, nil when the
// site failed to be asked about. A site already asked about for another inbound of node n in
// the round (seen) is not asked again: x takes that answer, noted for it as well.
func (t *Tuner) checkTargetOnce(ctx context.Context, seen map[string]*nodeapi.TargetResult, n db.Node, x db.Inbound, tpl proto.Template, dest string, names []string) *nodeapi.TargetResult {
	key := strings.ToLower(dest)
	if len(names) > 0 {
		key += "/" + strings.ToLower(names[0])
	}
	if prev, ok := seen[key]; ok {
		if prev != nil {
			t.noteTarget(x.ID, dest, *prev)
		}
		return prev
	}
	r, err := t.checkTarget(ctx, n.ID, x, tpl, true)
	if err != nil {
		seen[key] = nil
		return nil
	}
	seen[key] = &r
	return &r
}

// replaceFailedTarget replaces c's REALITY target once it failed TargetFails checks in a row,
// if the automatic site moves may change the inbound now.
func (t *Tuner) replaceFailedTarget(ctx context.Context, w *world, c targetCandidate) {
	t.mu.Lock()
	fails := t.stateLocked(c.x.ID).fails
	t.mu.Unlock()
	h := t.history(w, c.x.ID)
	if fails >= t.o.TargetFails && w.sniOn && c.x.AutoSni != 0 && !domain.ListenPinsSNI(c.x.Listen) && w.now.Sub(h.lastSNI) >= t.o.Cooldown && h.recent < t.o.MaxChanges {
		t.replaceTarget(ctx, w, c.n, c.x, c.tpl, "target_down", Why{})
	}
}

// ReasonStock is why an inbound nobody used yet left the site every installation starts with.
const ReasonStock = "default_site"

// stockRetry is how often a site next to the server is looked for again for an inbound that
// stays on the stock site because none was found: a search is some 250 connections to the
// node's neighbors, not something to repeat every round.
const stockRetry = 24 * time.Hour

// leaveStockSite moves x off presets.DefaultDest to a site next to its server while no
// client has reached x: every fresh installation starts on that one site, and its
// certificate on a hoster's address is a mark of its own. Nobody uses x yet, so nobody
// loses a connection to the change; an inbound that has clients keeps its site ("Check
// node" says so), as a change would cut them off until their subscription is read again.
// Nothing found is no trouble: the stock site works, and the search is tried again later.
func (t *Tuner) leaveStockSite(ctx context.Context, w *world, n db.Node, x db.Inbound, tpl proto.Template) {
	if !w.sniOn || x.AutoSni == 0 || domain.ListenPinsSNI(x.Listen) || w.reached(x.ID) {
		return
	}
	if h := t.history(w, x.ID); !h.lastSNI.IsZero() && w.now.Sub(h.lastSNI) < t.o.Cooldown || h.recent >= t.o.MaxChanges {
		return
	}
	t.mu.Lock()
	tried, ok := t.stockTried[x.ID]
	wait := ok && w.now.Sub(tried) < stockRetry
	if !wait {
		t.stockTried[x.ID] = w.now
	}
	t.mu.Unlock()
	if wait {
		return
	}
	results, err := t.sitesNear(ctx, w, n)
	if err != nil {
		if !errors.Is(err, errNoAddress) {
			t.log.Warn("autotune: scan targets", "node", n.ID, "err", err)
		}
		return
	}
	oldDest, oldNames := presets.Dest(tpl)
	if pick := t.chooseTarget(w, results, oldDest, oldNames, w.siteNames(n.ID, x.ID)); pick != nil {
		t.moveTarget(ctx, w, n, x, oldDest, oldNames, pick, ReasonStock, Why{})
	}
}

// noteTarget records, for an inbound that shares a site with one already checked, the
// answer of that check.
func (t *Tuner) noteTarget(inbound int64, dest string, r nodeapi.TargetResult) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.stateLocked(inbound)
	s.TargetOK, s.TargetError, s.TargetAt = r.OK, scan.Problem(r), now
	if r.OK {
		s.fails = 0
	} else {
		s.fails++
		t.failed[strings.ToLower(dest)] = now
	}
}

// replaceTarget points a REALITY inbound at the best working site next to its node:
// never the panel's or a node's own name, never a target that failed lately, preferably
// one the node's other inbounds do not use. It reports whether the target changed.
func (t *Tuner) replaceTarget(ctx context.Context, w *world, n db.Node, x db.Inbound, tpl proto.Template, reason string, why Why) bool {
	results, err := t.sitesNear(ctx, w, n)
	if errors.Is(err, errNoAddress) {
		t.setStuck(x.ID, "no_target")
		return false
	} else if err != nil {
		t.log.Warn("autotune: scan targets", "node", n.ID, "err", err)
		return false
	}
	oldDest, oldNames := presets.Dest(tpl)
	pick := t.chooseTarget(w, results, oldDest, oldNames, w.siteNames(n.ID, x.ID))
	if pick == nil {
		t.setStuck(x.ID, "no_target")
		return false
	}
	return t.moveTarget(ctx, w, n, x, oldDest, oldNames, pick, reason, why)
}

// errNoAddress: the node has no address to look for sites around.
var errNoAddress = errors.New("the node has no public address")

// sitesNear are the sites next to node's server, the search made once a round: several
// inbounds of a node that need a site in one round share it, and the node is not scanned
// once for each.
func (t *Tuner) sitesNear(ctx context.Context, w *world, n db.Node) ([]nodeapi.TargetResult, error) {
	if found, ok := w.scans[n.ID]; ok {
		return found, nil
	}
	ip, err := t.nodeIP(ctx, w, n)
	if err != nil {
		return nil, errNoAddress
	}
	wide, err := t.set.On(ctx, settings.WideScan)
	if err != nil {
		return nil, err
	}
	limit := 16
	if wide {
		limit = scan.WideEnough
	}
	found, err := t.nodes.ScanTargets(ctx, n.ID, nodeapi.TargetScanRequest{IP: ip, Limit: limit, Wide: wide})
	if err != nil {
		return nil, err
	}
	if w.scans == nil {
		w.scans = map[int64][]nodeapi.TargetResult{}
	}
	// A site under another country's zone would stand out on this node (scan.ForeignZone).
	w.scans[n.ID] = scan.LocalSites(found.Results, n.Country)
	return w.scans[n.ID], nil
}

// moveTarget points x at pick and writes the change down, with why the detector made it
// (the zero Why for a change it did not make).
func (t *Tuner) moveTarget(ctx context.Context, w *world, n db.Node, x db.Inbound, oldDest string, oldNames []string, pick *nodeapi.TargetResult, reason string, why Why) bool {
	w.took(n.ID, pick.SNI)
	// The scan above took minutes at most; the admin may have edited the inbound meanwhile.
	// Update applies the new target to the row as it is now, not to the round's snapshot.
	_, next, err := t.inbounds.Update(ctx, x.ID, domain.InboundPatch{Dest: &pick.Dest, ServerName: &pick.SNI})
	if err != nil {
		t.log.Error("autotune: new target", "inbound", x.Name, "err", err)
		return false
	}
	old := oldDest
	if len(oldNames) > 0 {
		old = oldNames[0]
	}
	t.changed(ctx, w, n, next, db.AddInboundEventParams{Kind: "sni", OldValue: old, NewValue: pick.SNI, Reason: reason, Evidence: why.Encode()})
	return true
}

// chooseTarget is the site of a scan to move to: one that works and whose name leads to
// where it was found, not the panel's or a node's own name, not the site being left, not
// one that failed lately. Of those it takes, in this order: a site used (the names the
// node's other inbounds show) already holds, so that the node's ports show one certificate
// and not several strangers'; a site people open; a weak name (scan.Weak), used or not.
// Results come fastest first within each; nil when none will do.
func (t *Tuner) chooseTarget(w *world, results []nodeapi.TargetResult, oldDest string, oldNames []string, used map[string]bool) *nodeapi.TargetResult {
	const (
		shared = iota // the node's site already, and a site people open
		plain         // a site people open
		weak          // a weak name
		none
	)
	var pick *nodeapi.TargetResult
	best := none
	for i := range results {
		c := &results[i]
		sni := strings.ToLower(c.SNI)
		if !c.OK || !c.DNSMatch || w.ownNames[sni] || c.Dest == oldDest || slices.ContainsFunc(oldNames, func(s string) bool { return strings.EqualFold(s, sni) }) {
			continue
		}
		if at, ok := t.failed[strings.ToLower(c.Dest)]; ok && w.now.Sub(at) < 24*time.Hour {
			continue
		}
		rank := plain
		switch {
		case scan.Weak(sni):
			rank = weak
		case used[sni]:
			rank = shared
		}
		if rank < best {
			pick, best = c, rank
		}
	}
	return pick
}

// nodeIP is the IPv4 address clients reach the node at: the /24 around it is scanned.
func (t *Tuner) nodeIP(ctx context.Context, w *world, n db.Node) (string, error) {
	host := n.PublicHost
	if n.Address == "" {
		host = w.panelHost
	}
	return scan.ResolveIPv4(ctx, host)
}
