package nodesync

import (
	"context"
	"testing"

	"mikan/internal/nodeapi"
	"mikan/internal/panel/store/db"
)

func dbTraffic(id, down int64) db.AddUserTrafficParams {
	return db.AddUserTrafficParams{Down: down, ID: id}
}

// drain takes a pending signal off ch, if there is one.
func drain(ch chan struct{}) {
	select {
	case <-ch:
	default:
	}
}

// policies are the node's policies as its state loop builds them, from the snapshot it
// would be given now.
func (s *Syncer) policies(ctx context.Context) (epoch string, out []nodeapi.Policy, slotUser map[string]int64, err error) {
	snap, err := s.m.snapshot(ctx, s.id)
	if err != nil {
		return "", nil, nil, err
	}
	defer s.m.unpin(s.id)
	epoch, out, slotUser, _ = s.policiesFrom(snap)
	return epoch, out, slotUser, nil
}

// shared is the snapshot s's state loop would be given now, not kept pinned.
func shared(t *testing.T, s *Syncer) *snapshot {
	t.Helper()
	snap, err := s.m.snapshot(context.Background(), s.id)
	if err != nil {
		t.Fatal(err)
	}
	s.m.unpin(s.id)
	return snap
}
