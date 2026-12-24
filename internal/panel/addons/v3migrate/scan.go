package v3migrate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// A page of a namespace is searched at a time: scanRows rows, and scanBytes of values past the
// first, so that a stop of the panel waits for neither the search nor the transaction for long.
const (
	scanRows  = 100
	scanBytes = 256 << 10
)

// errWrittenSince: a value of the page was written after it was read. Nothing of the page is
// changed, and it is read again.
var errWrittenSince = errors.New("v3migrate: a value was written after it was read")

// Scanner takes the panel's credentials out of what the addons of v1 and v2 kept in the panel and
// notes which they were, for the admin to revoke (§16.6).
type Scanner struct {
	st  *store.Store
	now func() time.Time
}

func NewScanner(st *store.Store, now func() time.Time) *Scanner { return &Scanner{st: st, now: now} }

// Scan takes the panel's credentials out of the KV of iid, the names of its keys included, and says
// in addon_migrations that it did (kv_scanned_at): no version of v3 is to read the KV before. An
// addon the move has no row for is sql.ErrNoRows.
//
// Stopped at any point it goes over the namespace again from the start: what was taken out is noted
// in the transaction that takes it out, so nothing is found twice. The KV of an installation of
// protocol 3 is not touched: an id gets one only with nothing of v2 left to search.
func (s *Scanner) Scan(ctx context.Context, iid string) error {
	if err := s.scan(ctx, iid); err != nil {
		return fmt.Errorf("v3migrate: search the KV of %q for credentials: %w", iid, err)
	}
	return nil
}

func (s *Scanner) scan(ctx context.Context, iid string) error {
	after := ""
	for {
		space, err := s.st.Q.GetAddonKVScan(ctx, iid)
		if err != nil || space.Done {
			return err
		}
		if space.V3 {
			return s.finish(ctx, iid)
		}
		page, err := s.st.Q.ListAddonKVToScan(ctx, db.ListAddonKVToScanParams{AddonID: iid, After: after, Lim: scanRows, MaxBytes: scanBytes})
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return s.finish(ctx, iid)
		}
		switch err := s.clean(ctx, iid, page); {
		case errors.Is(err, errWrittenSince):
			continue
		case err != nil:
			return err
		}
		after = page[len(page)-1].Key
	}
}

// clean takes the credentials out of a page. A page without any is neither locked nor written.
func (s *Scanner) clean(ctx context.Context, iid string, page []db.ListAddonKVToScanRow) error {
	values := make([]any, 0, 2*len(page))
	for _, row := range page {
		values = append(values, row.Key, row.Value)
	}
	secrets, err := credscan.LoadSecrets(ctx, s.st.Q, values...)
	if err != nil {
		return err
	}
	now := s.now().Unix()
	put := db.CleanAddonKVParams{AddonID: iid, Now: now}
	var removed []credscan.Removed
	for _, row := range page {
		if err := ctx.Err(); err != nil {
			return err
		}
		key, ofKey := credscan.RedactKey(row.Key, secrets)
		value, ofValue := credscan.Redact(row.Value, secrets)
		if ofKey == nil && ofValue == nil {
			continue
		}
		next := row.Version
		if ofValue != nil {
			next++
		}
		put.Keys, put.Versions = append(put.Keys, row.Key), append(put.Versions, row.Version)
		put.CleanKeys, put.Vals, put.NextVersions = append(put.CleanKeys, key), append(put.Vals, value), append(put.NextVersions, next)
		removed = append(append(removed, ofKey...), ofValue...)
	}
	if len(put.Keys) == 0 {
		return nil
	}
	return s.st.TxRC(ctx, func(q *db.Queries) error {
		n, err := q.CleanAddonKV(ctx, put)
		if err != nil {
			return err
		}
		if n != int64(len(put.Keys)) {
			return errWrittenSince
		}
		return noteFound(ctx, q, iid, foundInKV, removed, now)
	})
}

// finish says that the namespace is searched, and in the journal what was in it.
func (s *Scanner) finish(ctx context.Context, iid string) error {
	return s.st.TxRC(ctx, func(q *db.Queries) error {
		now := s.now()
		n, err := q.FinishAddonKVScan(ctx, db.FinishAddonKVScanParams{Iid: iid, Now: now.Unix()})
		if err != nil || n == 0 {
			return err
		}
		found, err := q.CountFoundCredentials(ctx, db.CountFoundCredentialsParams{Iid: iid, Source: foundInKV})
		if err != nil || len(found) == 0 {
			return err
		}
		kinds := make(map[string]int64, len(found))
		for _, f := range found {
			kinds[f.Kind] = f.Count
		}
		return journalFound(ctx, q, now, iid, foundInKV, kinds)
	})
}
