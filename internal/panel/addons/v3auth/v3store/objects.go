package v3store

import (
	"context"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// ObjectAccess is v3auth.ObjectAccessStore over addon_object_access and addon_contacts.
type ObjectAccess struct {
	q *db.Queries
}

var _ v3auth.ObjectAccessStore = (*ObjectAccess)(nil)

// NewObjectAccess reads through q; RecordOwn writes through the action's own transaction.
func NewObjectAccess(q *db.Queries) *ObjectAccess {
	return &ObjectAccess{q: q}
}

// Sources are the live sources only: an interaction or a slot past its end opens nothing.
func (s *ObjectAccess) Sources(ctx context.Context, iid, kind, objectID string, now time.Time) ([]v3auth.AccessSource, error) {
	rows, err := s.q.ListAddonObjectSources(ctx, db.ListAddonObjectSourcesParams{
		Iid: iid, Kind: kind, ObjectID: objectID, Now: now.Unix(),
	})
	if err != nil {
		return nil, fmt.Errorf("v3store: access of %q to %s %s: %w", iid, kind, objectID, err)
	}
	sources := make([]v3auth.AccessSource, len(rows))
	for i, r := range rows {
		sources[i] = v3auth.AccessSource(r)
	}
	return sources, nil
}

// RecordOwn is idempotent: a retried transaction records the object once.
func (s *ObjectAccess) RecordOwn(ctx context.Context, q *db.Queries, iid, kind, objectID string) error {
	if err := q.AddAddonOwnObject(ctx, db.AddAddonOwnObjectParams{Iid: iid, Kind: kind, ObjectID: objectID}); err != nil {
		return fmt.Errorf("v3store: %q created %s %s: %w", iid, kind, objectID, err)
	}
	return nil
}

func (s *ObjectAccess) IsContact(ctx context.Context, iid string, tgID int64, since time.Time) (bool, error) {
	ok, err := s.q.IsAddonContact(ctx, db.IsAddonContactParams{Iid: iid, TgID: tgID, Since: since.Unix()})
	if err != nil {
		return false, fmt.Errorf("v3store: contact of %q: %w", iid, err)
	}
	return ok, nil
}
