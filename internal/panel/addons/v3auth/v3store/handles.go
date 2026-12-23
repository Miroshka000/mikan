package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Handles are the installations' handles of accounts acc_… (§4.7), of those who open their pages
// adm_… (§8.6) and of devices hwid_… (§9.4): each installation's are made with a key of its own, made with the first of them.
// Whose an account's one is the panel keeps, to turn it back; no addon sends back the others.
type Handles struct {
	q *db.Queries
}

// NewHandles keeps the handles through q.
func NewHandles(q *db.Queries) *Handles {
	return &Handles{q: q}
}

// Of gives the handle each of accounts has in iid, by the account, and keeps whose they are: a
// page of accounts is one statement.
func (h *Handles) Of(ctx context.Context, iid string, accounts []int64) (map[int64]string, error) {
	key, err := handleKey(ctx, h.q, iid)
	if err != nil {
		return nil, err
	}
	return giveHandles(ctx, h.q, iid, key, accounts)
}

// Account is the account handle stands for in iid. ErrNotFound: the installation was never given
// it; another installation's handle is as unknown as a made-up one.
func (h *Handles) Account(ctx context.Context, iid, handle string) (int64, error) {
	if !v3auth.IsAccountHandle(handle) {
		return 0, v3auth.ErrNotFound
	}
	tgID, err := h.q.GetAddonAccountRef(ctx, db.GetAddonAccountRefParams{Iid: iid, Ref: handle})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, v3auth.ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("v3store: an account of %q by its handle: %w", iid, err)
	}
	return tgID, nil
}

// Admin is the handle the admin of id has in iid.
func (h *Handles) Admin(ctx context.Context, iid string, id int64) (string, error) {
	key, err := handleKey(ctx, h.q, iid)
	if err != nil {
		return "", err
	}
	return v3auth.AdminHandle(key, id), nil
}

// Operator is the handle a support operator has in iid by the access he was given.
func (h *Handles) Operator(ctx context.Context, iid string, access int64) (string, error) {
	key, err := handleKey(ctx, h.q, iid)
	if err != nil {
		return "", err
	}
	return v3auth.OperatorHandle(key, access), nil
}

// Devices gives the handle each of hwids has in iid, by the HWID. Nothing of them is kept: no addon
// names a device by it.
func (h *Handles) Devices(ctx context.Context, iid string, hwids []string) (map[string]string, error) {
	key, err := handleKey(ctx, h.q, iid)
	if err != nil {
		return nil, err
	}
	handles := make(map[string]string, len(hwids))
	for _, hwid := range hwids {
		handles[hwid] = v3auth.DeviceHandle(key, hwid)
	}
	return handles, nil
}

// handleKey is the key of iid's handles, made now when it has none: of two that make it at once
// the first one's stays, as the handles given with it do.
func handleKey(ctx context.Context, q *db.Queries, iid string) ([]byte, error) {
	key, err := q.GetAddonHandleKey(ctx, iid)
	if err == nil && key == nil {
		key, err = q.MakeAddonHandleKey(ctx, db.MakeAddonHandleKeyParams{Iid: iid, HandleKey: v3auth.NewHandleKey()})
		if errors.Is(err, sql.ErrNoRows) {
			key, err = q.GetAddonHandleKey(ctx, iid)
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, v3auth.ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("v3store: the key of the handles of %q: %w", iid, err)
	}
	return key, nil
}

// giveHandles makes the handles of accounts in iid with its key and keeps whose they are.
func giveHandles(ctx context.Context, q *db.Queries, iid string, key []byte, accounts []int64) (map[int64]string, error) {
	if len(accounts) == 0 {
		return map[int64]string{}, nil
	}
	if len(key) != v3auth.HandleKeyBytes {
		return nil, fmt.Errorf("v3store: %q has no key of handles", iid)
	}
	accounts = slices.Clone(accounts)
	slices.Sort(accounts)
	accounts = slices.Compact(accounts)
	handles, refs := make(map[int64]string, len(accounts)), make([]string, len(accounts))
	for i, tgID := range accounts {
		refs[i] = v3auth.AccountHandle(key, tgID)
		handles[tgID] = refs[i]
	}
	if err := q.AddAddonAccountRefs(ctx, db.AddAddonAccountRefsParams{Iid: iid, Refs: refs, TgIds: accounts}); err != nil {
		return nil, fmt.Errorf("v3store: keep the handles of %q: %w", iid, err)
	}
	return handles, nil
}
