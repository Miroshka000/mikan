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

// RecordOwn is one statement for any number of objects, and idempotent: an object is recorded
// once however often the action tells of it.
func (s *ObjectAccess) RecordOwn(ctx context.Context, q *db.Queries, iid string, objects []v3auth.ObjectKey) error {
	if len(objects) == 0 {
		return nil
	}
	kinds, ids := make([]string, len(objects)), make([]string, len(objects))
	for i, o := range objects {
		kinds[i], ids[i] = o.Kind, o.ID
	}
	if err := q.AddAddonOwnObjects(ctx, db.AddAddonOwnObjectsParams{Iid: iid, Kinds: kinds, ObjectIds: ids}); err != nil {
		return fmt.Errorf("v3store: %d objects %q created: %w", len(objects), iid, err)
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
