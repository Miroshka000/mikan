package v3migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// Decision is what the admin does with keys of the API the addons had, by the ids of the rows they were found
// in (FoundCredential.ID): never by those of the keys, so that nothing but what was found is revoked here.
type Decision struct {
	Revoke, Keep []int64
}

// ErrDecidedTwice: a decision revokes and keeps one key.
var ErrDecidedTwice = errors.New("v3migrate: a key is both revoked and kept")

// Decide revokes and keeps keys by the word of the admin by: all of it or, for v3auth.ErrNotFound on an id
// that is of no key found, nothing. The decision is on the key, wherever it was found. One that is deleted by
// then has nothing left to decide.
func (d *Desk) Decide(ctx context.Context, x Decision, by int64) error {
	err := d.m.d.Store.Tx(ctx, func(q *db.Queries) error {
		rows, err := q.LockFoundKeys(ctx, db.LockFoundKeysParams{Ids: slices.Concat(x.Revoke, x.Keep), Kind: string(credscan.KindAPIKey)})
		if err != nil {
			return err
		}
		revoke, err := keysOf(rows, x.Revoke)
		if err != nil {
			return err
		}
		keep, err := keysOf(rows, x.Keep)
		if err != nil {
			return err
		}
		for id := range revoke {
			if _, both := keep[id]; both {
				return ErrDecidedTwice
			}
		}
		if err := d.decide(ctx, q, revoke, decisionRevoked, by); err != nil {
			return err
		}
		if err := d.decide(ctx, q, keep, decisionKept, by); err != nil {
			return err
		}
		return q.DeleteFoundKeys(ctx, slices.Collect(maps.Keys(revoke)))
	})
	if err != nil {
		return fmt.Errorf("v3migrate: decide on the keys the addons had: %w", err)
	}
	return nil
}

// keysOf are the names of the live keys of ids among rows, by the id of the key.
func keysOf(rows []db.LockFoundKeysRow, ids []int64) (map[int64]string, error) {
	keys := map[int64]string{}
	for _, id := range ids {
		i := slices.IndexFunc(rows, func(r db.LockFoundKeysRow) bool { return r.ID == id })
		if i < 0 {
			return nil, v3auth.ErrNotFound
		}
		if key := rows[i].ApiKeyID; key != 0 {
			keys[key] = rows[i].KeyName
		}
	}
	return keys, nil
}

// decide notes decision on keys, with a line of the journal for each.
func (d *Desk) decide(ctx context.Context, q *db.Queries, keys map[int64]string, decision string, by int64) error {
	if len(keys) == 0 {
		return nil
	}
	now := d.m.d.Now()
	err := q.DecideFoundKeys(ctx, db.DecideFoundKeysParams{Decision: decision, DecidedBy: sql.NullInt64{Int64: by, Valid: by != 0}, At: now.Unix(), Keys: slices.Collect(maps.Keys(keys))})
	if err != nil {
		return err
	}
	lines := map[string]any{}
	for id, name := range keys {
		lines[strconv.FormatInt(id, 10)] = map[string]any{"decision": decision, "name": name}
	}
	return audit.WriteTargets(ctx, q, now, audit.Entry{AdminID: by, Action: "credential.found", TargetType: "api_key"}, lines)
}
