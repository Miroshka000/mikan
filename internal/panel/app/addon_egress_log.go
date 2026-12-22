package app

import "mikan/internal/panel/addons/egresslog"

// addonEgressLog has the panel take in what the egress proxy writes down of the addons (spec §10.4):
// the journal of what they send out and the bytes of their day's budget.
func (w *wiring) addonEgressLog() {
	if !w.o.AddonsV3 {
		return
	}
	if w.o.EgressSpool == "" {
		w.o.Log.Warn("addons v3: MIKAN_EGRESS_SPOOL is not set, so nothing of the egress proxy comes into the journal")
		return
	}
	journal := egresslog.NewStore(w.st, w.o.Now)
	w.p.addonV3Workers = append(w.p.addonV3Workers, egresslog.NewIngester(journal, w.o.EgressSpool, w.o.Log).Run)
}
