package proxy

import (
	"context"
	"errors"
	"time"

	"mikan/internal/egress"
)

// add puts t on the list of tunnels, by which it is judged again, cut off and written down.
func (s *Server) add(t *tunnel) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tunnels[t] = struct{}{}
}

// cutAll cuts off every tunnel of an installation.
func (s *Server) cutAll(iid string, code egress.Code) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for t := range s.tunnels {
		if t.iid == iid {
			t.cut(cutOff(code))
		}
	}
}

// finish takes t off the list and writes the rest of it down. code is why it did not go through;
// CodeOK: it did, or its client went away first. What finish gives back is why it ended: when the
// proxy cut it off meanwhile, that is the rule it broke. One that was open then is in two rows: it
// went through, with its bytes, and it was broken off.
func (s *Server) finish(ctx context.Context, t *tunnel, code egress.Code) egress.Code {
	now, why := time.Now(), context.Cause(ctx)
	broken, cut := errors.AsType[cutOff](why)
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tunnels, t)
	switch {
	case t.open && code == egress.CodeOK:
		s.note(t, now)
		if !cut {
			return code
		}
		code = egress.Code(broken)
	case cut:
		code = egress.Code(broken)
	case !t.open && why != nil:
		return code // the client hung up or the proxy stops, and nothing had gone through yet
	}
	row := t.row(code)
	row.Up, row.Down = t.up.Load(), t.down.Load()
	s.record(row, 1, now)
	return code
}

// noteOpen writes down what the open tunnels have carried since the last time.
func (s *Server) noteOpen(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for t := range s.tunnels {
		// Until the host has answered, the handshake may still be refused.
		if t.counted || t.down.Load() > 0 {
			s.note(t, now)
		}
	}
}

// note writes down what t has carried since the last time, and once that it went through; s.mu is
// held.
func (s *Server) note(t *tunnel, now time.Time) {
	row := t.row(egress.CodeOK)
	row.Up, row.Down = t.up.Swap(0), t.down.Swap(0)
	conns := int64(1)
	if t.counted {
		conns = 0
	}
	t.counted = true
	s.record(row, conns, now)
}

// record puts a row into the journal. A request of nobody's has none, nor has a tunnel that ends
// because its installation is gone from the policy: that is the panel's doing.
func (s *Server) record(row egress.Row, conns int64, now time.Time) {
	row.Conns = conns
	if row.IID == "" || row.Result == egress.CodeSource || row.Conns+row.Up+row.Down == 0 {
		return
	}
	s.journal.Add(row, now)
}
