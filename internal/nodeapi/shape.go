package nodeapi

import "mikan/internal/keyhash"

// PolicyShape is who may do what under ps: the policies whole but for what changes with
// every byte, which the node tracks itself between pushes, the quotas left (only whether
// there is one) and their base. The panel sends policies again when it changed, the node
// saves them when it did. It is a key of this process (keyhash), written field by field: the
// thousands of policies at every push are the bulk of the work.
func PolicyShape(ps []Policy) uint64 {
	k := keyhash.New()
	k.Int(int64(len(ps)))
	for i := range ps {
		p := &ps[i]
		k.String(p.Slot)
		k.Bool(p.Allowed)
		k.Int(p.ExpiresAt)
		k.Strings(p.Inbounds)
		k.Int(int64(p.DeviceLimit))
		k.Bool(p.QuotaRemaining < 0)
		k.Strings(p.OtherIPs)
		k.Int(int64(len(p.Pools)))
		for _, q := range p.Pools {
			k.String(q.Pool)
			k.Bool(q.Remaining < 0)
			k.Bool(q.Main)
		}
		k.Bool(p.TorrentExempt)
		k.Int(p.BannedUntil)
		k.Int(int64(p.SpeedMbps))
		k.String(p.Group)
	}
	return k.Sum()
}
