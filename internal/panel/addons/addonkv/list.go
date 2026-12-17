package addonkv

import (
	"context"

	"mikan/internal/panel/store/db"
)

// listBytes bounds the values of one page of List past its first value: a page of a thousand
// values of 64 KiB would be 64 MiB in the panel's memory and in one answer.
const listBytes = 1 << 20

// List is a page of the live values of ns whose keys start with prefix, past the key after,
// in key order: at most limit of them and about a MiB of values, one value at least. next is
// the after of the page that follows, "" at the end.
func (s *Store) List(ctx context.Context, ns, prefix, after string, limit int) (page []Entry, next string, err error) {
	rows, err := pageRows(limit)
	if err != nil {
		return nil, "", err
	}
	found, err := s.st.Q.ListAddonValues(ctx, db.ListAddonValuesParams{AddonID: ns, Prefix: prefix, After: after,
		Now: s.now().Unix(), Lim: rows, MaxBytes: listBytes})
	if err != nil {
		return nil, "", err
	}
	entries := make([]Entry, len(found))
	for i, r := range found {
		entries[i] = Entry{Key: r.Key, Value: r.Value, Version: r.Version, ExpiresAt: r.ExpiresAt.Int64}
	}
	page, next = cut(entries, limit)
	return page, next, nil
}

// Keys is List without the values: the list of Panel API v2, which never had them.
func (s *Store) Keys(ctx context.Context, ns, prefix, after string, limit int) (page []Entry, next string, err error) {
	rows, err := pageRows(limit)
	if err != nil {
		return nil, "", err
	}
	found, err := s.st.Q.ListAddonKeys(ctx, db.ListAddonKeysParams{AddonID: ns, Prefix: prefix, After: after,
		Now: s.now().Unix(), Lim: rows})
	if err != nil {
		return nil, "", err
	}
	entries := make([]Entry, len(found))
	for i, r := range found {
		entries[i] = Entry{Key: r.Key, Version: r.Version, ExpiresAt: r.ExpiresAt.Int64}
	}
	page, next = cut(entries, limit)
	return page, next, nil
}

// pageRows is how many rows a page of limit keys reads: one more tells that there is more.
func pageRows(limit int) (int32, error) {
	if limit < 1 || limit > MaxList {
		return 0, ErrBadLimit
	}
	return int32(limit) + 1, nil
}

// cut is the page of rows: at most limit of them, and none past listBytes of values but the
// first. next is the page's last key when rows go on past it, "" when the page is the last.
func cut(rows []Entry, limit int) (page []Entry, next string) {
	total := 0
	for i, e := range rows {
		total += len(e.Value)
		if i == limit || i > 0 && total > listBytes {
			return rows[:i], rows[i-1].Key
		}
	}
	return rows, ""
}
