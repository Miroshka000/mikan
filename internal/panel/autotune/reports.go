package autotune

import (
	"cmp"
	"slices"
	"strings"

	"mikan/internal/panel/devreport"
	"mikan/internal/panel/store/db"
)

// ReportVerdict is, for one inbound, what the mikan apps reported of it within the window
// (device_reports, see devreport): the buckets that started in the window, and only those
// that started after the inbound's last change. Reached is the node's own word beside it.
type ReportVerdict struct {
	OK int // devices that got through
	// Blocked are devices for which it alone failed: two other inbounds of its node got
	// through, one over its transport. A subscription tells it once per bucket, whatever the
	// number of its devices (devreport.PerSubscription).
	Blocked int
	// Networks is how many networks (devreport.NetworkKey) the blocked devices are on; a
	// device whose operator is unknown is on none.
	Networks int
	// Handshake is how many of the blocked devices saw the TLS handshake fail or cut
	// (devreport.Outcome.Handshake): the site's name, not the port, is what is blocked.
	Handshake int
	// Top are the networks of the blocked devices, the most first, at most WhyTop.
	Top []WhyNetwork
	// Reached are the devices the node saw get through to it in the window (Verdict.Reached):
	// they count with OK, so that the apps' word does not outweigh the node's own traffic.
	// Zero when the node did not tell its activity.
	Reached int
}

// reportNetworks is how many networks the apps' reports of a block must come from, one more
// than the activity's two. A report's network is the app's word, and devreport.Lock holds a
// subscription to one network at a time: three networks are three subscriptions at least, so
// two subscriptions of one person (two trials, say) do not move a port for everyone.
const reportNetworks = 3

// CutOff is Verdict.CutOff on the apps' word: blocked devices on three networks at least,
// and no fewer than a quarter of those that get through, by the apps' reports and by the
// node's own traffic (Reached).
func (v ReportVerdict) CutOff() bool {
	return v.Networks >= reportNetworks && 4*v.Blocked >= v.OK+v.Reached
}

// Handshakes: most of the blocked devices saw the handshake fail or cut.
func (v ReportVerdict) Handshakes() bool { return v.Blocked > 0 && 2*v.Handshake > v.Blocked }

// reportNetwork is one network of the rows reportVerdict sums.
type reportNetwork struct {
	key    string // devreport.NetworkKey
	why    WhyNetwork
	nameAt int64 // last_at of the row why.Name comes from
}

// reportVerdict sums what the mikan apps reported of inbound x. Of rows (device_reports)
// only x's count, of the buckets that started at or after since (the window's start, unix
// seconds) and at or after x's last change: a device that reported before checked the port
// or the site x had then. A network's name is the latest one a row of it gives.
func reportVerdict(x db.Inbound, rows []db.DeviceReport, since int64) ReportVerdict {
	from := max(since, x.UpdatedAt)
	var v ReportVerdict
	nets := map[string]*reportNetwork{}
	for _, r := range rows {
		if r.InboundID != x.ID || r.Bucket < from {
			continue
		}
		o := devreport.Outcome(r.Outcome)
		if o == devreport.OK {
			v.OK += int(r.Devices)
		}
		v.Blocked += int(r.Blocked)
		if o.Handshake() {
			v.Handshake += int(r.Blocked)
		}
		key := devreport.NetworkKey(r.Operator, r.Country, r.Region)
		if key == "" {
			continue
		}
		n := nets[key]
		if n == nil {
			n = &reportNetwork{key: key, why: WhyNetwork{Operator: r.Operator, Country: r.Country, Region: r.Region}}
			nets[key] = n
		}
		n.why.Blocked += int(r.Blocked)
		// The rows come in no order: the tie of two names reported at one second goes by the name.
		if r.OperatorName != "" && (n.why.Name == "" || r.LastAt > n.nameAt || r.LastAt == n.nameAt && r.OperatorName < n.why.Name) {
			n.why.Name, n.nameAt = r.OperatorName, r.LastAt
		}
	}
	blocked := make([]*reportNetwork, 0, len(nets))
	for _, n := range nets {
		if n.why.Blocked > 0 {
			blocked = append(blocked, n)
		}
	}
	slices.SortFunc(blocked, func(a, b *reportNetwork) int {
		return cmp.Or(cmp.Compare(b.why.Blocked, a.why.Blocked), strings.Compare(a.key, b.key))
	})
	v.Networks = len(blocked)
	for _, n := range blocked[:min(len(blocked), WhyTop)] {
		v.Top = append(v.Top, n.why)
	}
	return v
}
