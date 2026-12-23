package inbox

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// leaseBytes is the randomness of a lease, which inbox.yaml gives in bits.
const leaseBytes = spec.InboxLeaseBits / 8

// newLease is l_ and leaseBytes random bytes in hex: a lease cannot be guessed, as it is all
// an answer names.
func newLease() string {
	b := make([]byte, leaseBytes)
	// crypto/rand.Read does not return an error since Go 1.24: it crashes the program instead.
	_, _ = rand.Read(b)
	return spec.InboxLeasePrefix + hex.EncodeToString(b)
}

// isLease: s has the form of a lease, so nothing else is ever looked up.
func isLease(s string) bool {
	h, ok := strings.CutPrefix(s, spec.InboxLeasePrefix)
	if !ok || len(h) != 2*leaseBytes {
		return false
	}
	for _, r := range h {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// leaseUnknown is the refusal of a lease that is not a live one of the installation's: another
// installation's is as unknown as a made-up one.
func leaseUnknown() error { return refuse(addonauth.CodeLeaseUnknown, "") }

func isLeaseUnknown(err error) bool {
	var p *v3auth.Problem
	return errors.As(err, &p) && p.Detail == string(addonauth.CodeLeaseUnknown)
}

// lease puts c in flight under a new lease. Under d.mu.
func (d *Dispatcher) lease(c *call, l *laneState) {
	c.lease = newLease()
	c.state = leased
	d.leases[c.lease] = c
	l.inFlight++
}

// Answer gives the addon's answer to the caller of the item under lease, and the lease ends.
// A lease that is not a live one of the installation iid's is 404 lease_unknown: the item ran
// out of its deadline or its caller stopped waiting. A failure without a code the admin may see,
// or an answer the caller's Check refuses, is refused and the lease lives on until its
// deadline, so a fixed answer may follow (422 problems_invalid).
func (d *Dispatcher) Answer(iid, lease string, a Answer) error {
	c, err := d.leased(iid, lease)
	if err != nil {
		return err
	}
	a, err = a.checked()
	if err != nil {
		return err
	}
	// The check runs outside the lock: it reads a body of up to 1 MiB.
	if c.req.Check != nil {
		if err := c.req.Check(a); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.leases[lease] != c || !d.clock.Now().Before(c.deadline) {
		return leaseUnknown() // its deadline or its caller ended it meanwhile
	}
	d.finish(c, outcome{answer: a})
	return nil
}

// leased is the item in flight under lease for the installation iid. A lease past its deadline
// is over even before its timer has run.
func (d *Dispatcher) leased(iid, lease string) (*call, error) {
	if !isLease(lease) {
		return nil, leaseUnknown()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.leases[lease]
	if c == nil || c.iid != iid || !d.clock.Now().Before(c.deadline) {
		return nil, leaseUnknown()
	}
	return c, nil
}

// UseItem says whether the installation iid may do something once more on the strength of the item
// itemID of a lane in memory, at most limit times an item: it is of kind, a poll has handed it out,
// and it is neither answered nor past its deadline. An item of another installation is none.
func (d *Dispatcher) UseItem(iid, itemID, kind string, limit int) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.clock.Now()
	for _, c := range d.leases { // few: the items in flight
		if c.iid == iid && c.req.ID == itemID && c.req.Kind == kind && now.Before(c.deadline) && c.uses < limit {
			c.uses++
			return true
		}
	}
	return false
}

// Extend moves the end of the lease g holds to by from now, within its lane's bounds, and
// returns what is left of it. An item in memory extends in the control lane alone, and there
// only lifecycle.migrate: the others answer 409 lease_not_extendable. Any other lease goes to
// the sources of g's lanes that extend, events now; none knowing it is 404 lease_unknown.
func (d *Dispatcher) Extend(ctx context.Context, g Grantee, lease string, by time.Duration) (time.Duration, error) {
	if !isLease(lease) {
		return 0, leaseUnknown()
	}
	if left, found, err := d.extendMemory(g.Principal.IID, lease, by); found {
		return left, err
	}
	return d.extendSource(ctx, g, lease, by)
}

// extendMemory extends a lease of a lane in memory; found false: there is no such lease.
func (d *Dispatcher) extendMemory(iid, lease string, by time.Duration) (time.Duration, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.leases[lease]
	now := d.clock.Now()
	switch {
	case c == nil:
		return 0, false, nil
	case c.iid != iid || !now.Before(c.deadline):
		return 0, true, leaseUnknown()
	case !extends(c.req.Lane, c.req.Kind):
		return 0, true, refuse(addonauth.CodeLeaseNotExtendable, "")
	}
	// An extension never shortens a lease, and never takes it past its lane's limit.
	by = min(by, c.deliveredAt.Add(extendLimit(c.req.Lane)).Sub(now))
	if end := now.Add(by); end.After(c.deadline) {
		c.deadline = end
		c.timer.Stop()
		c.timer = d.clock.AfterFunc(by, func() { d.expire(c) })
	}
	return c.deadline.Sub(now), true, nil
}

// extendSource asks the sources of g's lanes that extend for lease; the first that knows it
// answers.
func (d *Dispatcher) extendSource(ctx context.Context, g Grantee, lease string, by time.Duration) (time.Duration, error) {
	for _, lane := range spec.LaneOrder {
		src := d.sources[lane]
		if src == nil || !spec.Lanes[lane].Extend || !slices.Contains(g.Lanes, lane) {
			continue
		}
		left, err := src.Extend(ctx, g, lease, by)
		if !isLeaseUnknown(err) {
			return left, err
		}
	}
	return 0, leaseUnknown()
}
