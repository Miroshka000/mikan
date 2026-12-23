package app

import "mikan/internal/panel/addons/egresslog"

// addonEgressLog has the panel take in what the egress proxy writes down of the addons (spec §10.4):
// the journal of what they send out and the bytes of their day's budget.
func (w *wiring) addonEgressLog() {
	if !w.o.AddonsV3 || w.o.EgressSpool == "" {
		return
	}
	journal := egresslog.NewStore(w.st, w.o.Now)
	journal.OnExhausted(w.p.addonEgressExhausted)
	journal.OnNamesClosed(w.p.tellAdminOfClosedNames)
	w.p.addonV3Workers = append(w.p.addonV3Workers, egresslog.NewIngester(journal, w.o.EgressSpool, w.o.Log).Run)
}
