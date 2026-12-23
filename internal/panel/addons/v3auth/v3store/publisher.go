package v3store

import (
	"context"
	"fmt"

	"mikan/internal/panel/store/db"
)

// MovePublisher has the installation iid go over to its publisher's key now (§2.6). chain are the
// fingerprints from the key it belongs to, to that one, each of whose keys signed the change to the next
// (v3trust.VerifyRotation): the ones before the last become its former keys, whose versions it may go
// back to. Its grant and its tokens stay. false: it has moved meanwhile, or the ref is installed under
// the new key as well, and the two stay apart.
func (s *Grants) MovePublisher(ctx context.Context, q *db.Queries, iid string, chain []string) (bool, error) {
	if len(chain) < 2 {
		return false, nil
	}
	now, last := s.now(), len(chain)-1
	from, to := chain[0], chain[last]
	moved, err := q.MoveAddonPublisher(ctx, db.MoveAddonPublisherParams{Iid: iid, FromFp: from, ToFp: to, Former: chain[:last], At: now.Unix()})
	if err != nil {
		return false, fmt.Errorf("v3store: the publisher's key of %q: %w", iid, err)
	}
	if moved == 0 {
		return false, nil
	}
	return true, writeAudit(ctx, q, now, 0, "addon.publisher_rotated", iid, map[string]any{"from": from, "to": to})
}
