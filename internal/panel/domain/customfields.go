package domain

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"mikan/internal/panel/store/db"
)

// FieldChange is a checked value of one of the admin's own fields to write for a user or a node:
// "" clears it.
type FieldChange struct {
	Field int64
	Value string
}

// LiveFieldChanges keeps the changes whose field still exists and locks those fields until the
// transaction ends: a field deleted since the values were checked takes its value along.
func LiveFieldChanges(ctx context.Context, q *db.Queries, changes []FieldChange) ([]FieldChange, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(changes))
	for i, c := range changes {
		ids[i] = c.Field
	}
	live, err := q.LockCustomFields(ctx, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(changes), func(c FieldChange) bool { return !slices.Contains(live, c.Field) }), nil
}

// setUserFields writes the values of the user's own fields on q's transaction.
func setUserFields(ctx context.Context, q *db.Queries, userID int64, changes []FieldChange) error {
	changes, err := LiveFieldChanges(ctx, q, changes)
	if err != nil {
		return err
	}
	for _, c := range changes {
		if c.Value == "" {
			err = q.ClearUserFieldValue(ctx, db.ClearUserFieldValueParams{UserID: userID, FieldID: c.Field})
		} else {
			err = q.SetUserFieldValue(ctx, db.SetUserFieldValueParams{UserID: userID, FieldID: c.Field, Value: c.Value})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// SetFields writes the values of the user's own fields alone: nothing of the user's access changes,
// so the nodes are told nothing.
func (s *Users) SetFields(ctx context.Context, id int64, changes []FieldChange) (db.User, error) {
	var u db.User
	err := s.st.Tx(ctx, func(q *db.Queries) (err error) {
		if u, err = q.GetUser(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		return setUserFields(ctx, q, id, changes)
	})
	return u, err
}
