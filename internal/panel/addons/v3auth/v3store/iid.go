package v3store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/model"
	"mikan/internal/panel/store/db"
)

// IIDRequest is what an installation of the pair (Ref, PublisherFP) needs an iid for (§2.2).
type IIDRequest struct {
	Ref         string
	PublisherFP string
	// Given is the iid the catalog's root names for an official addon; "" picks one.
	Given string
	// HostIDs are the ids of v1 and v2 the host's state names (addons.State), taken until step
	// 10 moves them. The caller reads them before the transaction: a file has no place in one.
	HostIDs []string
}

// IIDPick is the iid of an installation of the pair.
type IIDPick struct {
	IID string
	// Removed: the pair's removed installation takes its row back in its 30 days, with the
	// iid, the KV and the handles (§9.4). The row is locked for the transaction, and the
	// caller brings it back to life.
	Removed bool
}

// InstalledError: the pair has an installation that is not removed; an update goes by its iid.
type InstalledError struct {
	IID string
}

func (e *InstalledError) Error() string { return "v3store: the pair is installed as " + e.IID }

// ErrIIDTaken: no candidate is free. Of the iid the catalog names for an official addon it
// means an addon of v1 or v2 runs under it until step 10 moves it (§16.5).
var ErrIIDTaken = errors.New("v3store: the iid is taken")

// PickIID gives an iid to an installation of the pair in its transaction q (§2.2): the
// pair's removed row in its 30 days takes its iid back; otherwise the first free candidate of
// v3auth.IIDCandidates, or the catalog's iid of an official addon when it is free. A candidate
// is taken by any installation, a removed one in its 30 days too, and by an id of v1 or v2
// (TakenAddonIIDs, HostIDs), all read in one query. Two installations that pick the same name
// at once both write it, and the transaction of the second fails on it and runs again
// (store.Tx). clock is read under the lock of the pair's row (RemovedKeep).
func PickIID(ctx context.Context, q *db.Queries, req IIDRequest, clock func() time.Time) (IIDPick, error) {
	back, err := pairRow(ctx, q, req, clock)
	if err != nil || back.IID != "" {
		return back, err
	}
	candidates, err := iidCandidates(req)
	if err != nil {
		return IIDPick{}, err
	}
	taken, err := q.TakenAddonIIDs(ctx, candidates)
	if err != nil {
		return IIDPick{}, fmt.Errorf("v3store: taken iids of %s: %w", req.Ref, err)
	}
	for _, iid := range candidates {
		if !slices.Contains(taken, iid) && !slices.Contains(req.HostIDs, iid) {
			return IIDPick{IID: iid}, nil
		}
	}
	return IIDPick{}, ErrIIDTaken
}

// pairRow is the pair's removed row taken back, a zero pick when the pair has none to take
// back. Its 30 days go by the clock read under the lock of the row: the sweep passes over a row
// a transaction holds, but may have deleted part of its KV before. A removed row past them goes
// with what is left of its KV (RemovedKeep), and the pair installs anew.
func pairRow(ctx context.Context, q *db.Queries, req IIDRequest, clock func() time.Time) (IIDPick, error) {
	row, err := q.LockAddonInstallOfPair(ctx, db.LockAddonInstallOfPairParams{Ref: req.Ref, PublisherFp: req.PublisherFP})
	if errors.Is(err, sql.ErrNoRows) {
		return IIDPick{}, nil
	}
	if err != nil {
		return IIDPick{}, fmt.Errorf("v3store: the installation of %s: %w", req.Ref, err)
	}
	if v3auth.InstallState(row.State) != v3auth.InstallRemoved {
		return IIDPick{}, &InstalledError{IID: row.Iid}
	}
	if row.RemovedAt.Int64 > clock().Add(-RemovedKeep).Unix() {
		return IIDPick{IID: row.Iid, Removed: true}, nil
	}
	if err := q.DeleteAddonData(ctx, row.Iid); err != nil {
		return IIDPick{}, fmt.Errorf("v3store: the KV of %q: %w", row.Iid, err)
	}
	if err := q.DeleteAddonInstall(ctx, row.Iid); err != nil {
		return IIDPick{}, fmt.Errorf("v3store: the removed %q: %w", row.Iid, err)
	}
	return IIDPick{}, nil
}

// iidCandidates are the iids the request may take, in order.
func iidCandidates(req IIDRequest) ([]string, error) {
	if req.Given != "" {
		if !model.ValidAddonID(req.Given) || v3auth.ReservedIID(req.Ref, req.Given) {
			return nil, fmt.Errorf("v3store: %q is no iid of %s", req.Given, req.Ref)
		}
		return []string{req.Given}, nil
	}
	candidates, ok := v3auth.IIDCandidates(req.Ref, req.PublisherFP)
	if !ok {
		return nil, fmt.Errorf("v3store: %q is no ref", req.Ref)
	}
	return candidates, nil
}
