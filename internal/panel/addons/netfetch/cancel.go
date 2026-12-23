package netfetch

import "github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

// Cancel ends the requests the panel makes for iid at the moment: the addon gets grant_suspended for
// each, and the host may have got it. It implements v3auth.FetchCanceler, which is told after the
// policy of egress has dropped the installation. A request that comes later finds nothing open there,
// so none slips between the two (Runner.fetch).
func (r *Runner) Cancel(iid string) {
	r.flights.mu.Lock()
	defer r.flights.mu.Unlock()
	for f := range r.flights.byIID[iid] {
		f.end(&Error{Code: addonauth.CodeGrantSuspended})
	}
}
