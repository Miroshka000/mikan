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
	// SourceKind is where the installation comes from: the names of the official addons go to
	// the catalog's getmikan/* alone (§2.2).
	SourceKind v3auth.SourceKind
	// Given is the iid the catalog's root names for an official addon; "" picks one.
	Given string
	// HostIDs are the ids of v1 and v2 the host's state names (addons.State), taken until the move
	// of each is settled (v3migrate). The caller reads them before the transaction: a file has no place
	// in one.
	HostIDs []string
	// Stopping are the ids of v1 and v2 that stop in the transaction itself: they keep their names.
	Stopping []string
}

// IIDPick is the iid of an installation of the pair.
type IIDPick struct {
	IID string
	// Removed: the pair's removed installation takes its row back in its 30 days, with the
	// iid, the KV and the handles (§9.4). The row is locked for the transaction, it is under the
	// key of the request, and the caller brings it back to life.
	Removed bool
}

// InstalledError: the pair, or the official addon under any key, has an installation that is not
// removed; an update goes by its iid.
type InstalledError struct {
	IID string
}

func (e *InstalledError) Error() string { return "v3store: the pair is installed as " + e.IID }

// ErrIIDTaken: no candidate is free. Of the iid the catalog names for an official addon it
// means an addon of v1 or v2 has it that is not moved yet (§16.5): the official one may be that very
// addon, and would go without its data under another name.
var ErrIIDTaken = errors.New("v3store: the iid is taken")

// PickIID gives an iid to an installation of the pair in its transaction q (§2.2): the pair's removed row
// in its 30 days takes its iid back; otherwise the first free candidate of v3auth.IIDCandidates, for an
// official addon after the catalog's iid of it: another installation may have that one, as an addon of v2
// the admin put there himself does once it stopped. An official addon is getmikan's under any key: when a
// release of mikan replaces the key (§2.4), the row removed under the one before goes over to the new one,
// which the caller has verified by the build (v3trust.Link): it holds the only iid the addon has. A
// candidate is taken by any installation, a removed one in its 30 days too, and by an id of v1 or v2
// (TakenAddonIIDs), all read in one query. Two installations that pick the same name at once both write
// it, and the transaction of the second fails on it and runs again (store.Tx). clock is read under the
// lock of the pair's row (RemovedKeep).
func PickIID(ctx context.Context, q *db.Queries, req IIDRequest, clock func() time.Time) (IIDPick, error) {
	back, err := TakePair(ctx, q, req, clock)
	if err != nil || back.IID != "" {
		return back, err
	}
	candidates, err := iidCandidates(req)
	if err != nil {
		return IIDPick{}, err
	}
	taken, err := q.TakenAddonIIDs(ctx, db.TakenAddonIIDsParams{Candidates: candidates, HostIds: req.HostIDs})
	if err != nil {
		return IIDPick{}, fmt.Errorf("v3store: taken iids of %s: %w", req.Ref, err)
	}
	for _, iid := range candidates {
		if slices.Contains(req.Stopping, iid) {
			continue
		}
		i := slices.IndexFunc(taken, func(t db.TakenAddonIIDsRow) bool { return t.Iid == iid })
		switch {
		case i < 0:
			return IIDPick{IID: iid}, nil
		case iid == req.Given && !taken[i].Installed:
			return IIDPick{}, ErrIIDTaken
		}
	}
	return IIDPick{}, ErrIIDTaken
}

// TakePair is the pair's removed row taken back, a zero pick when the pair has none to take
// back. Its 30 days go by the clock read under the lock of the row: the sweep passes over a row
// a transaction holds, but may have deleted part of its KV before. A removed row past them goes
// with what is left of its KV (RemovedKeep), and the pair installs anew. The row of an official
// addon under another key is the pair's too, and leaves here under the key of req.
func TakePair(ctx context.Context, q *db.Queries, req IIDRequest, clock func() time.Time) (IIDPick, error) {
	row, err := q.LockAddonInstallOfPair(ctx, db.LockAddonInstallOfPairParams{
		Ref: req.Ref, PublisherFp: req.PublisherFP, Official: v3auth.OfficialRef(req.Ref, req.SourceKind)})
	if errors.Is(err, sql.ErrNoRows) {
		return IIDPick{}, nil
	}
	if err != nil {
		return IIDPick{}, fmt.Errorf("v3store: the installation of %s: %w", req.Ref, err)
	}
	if v3auth.InstallState(row.State) != v3auth.InstallRemoved {
		return IIDPick{}, &InstalledError{IID: row.Iid}
	}
	if now := clock(); row.RemovedAt.Int64 > now.Add(-RemovedKeep).Unix() {
		if row.PublisherFp != req.PublisherFP {
			move := db.MoveRemovedAddonPublisherParams{Iid: row.Iid, PublisherFp: req.PublisherFP, At: now.Unix()}
			if err := q.MoveRemovedAddonPublisher(ctx, move); err != nil {
				return IIDPick{}, fmt.Errorf("v3store: the publisher's key of the removed %q: %w", row.Iid, err)
			}
		}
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

// iidCandidates are the iids the request may take, in order. getmikan/* from anywhere but the
// catalog is refused, which the manifest's checks do before (§2.1): its name would be an
// official addon's, which payments and the webhooks of providers reach by it.
func iidCandidates(req IIDRequest) ([]string, error) {
	if v3auth.OfficialNamespace(req.Ref) && req.SourceKind != v3auth.SourceCatalog {
		return nil, fmt.Errorf("v3store: %s comes from the catalog alone, not from the %s", req.Ref, req.SourceKind)
	}
	if req.Given != "" && (!v3auth.OfficialRef(req.Ref, req.SourceKind) || !model.ValidAddonID(req.Given)) {
		return nil, fmt.Errorf("v3store: %q is no iid of %s from the %s", req.Given, req.Ref, req.SourceKind)
	}
	candidates, ok := v3auth.IIDCandidates(req.Ref, req.PublisherFP, req.SourceKind)
	if !ok {
		return nil, fmt.Errorf("v3store: %q is no ref", req.Ref)
	}
	if req.Given != "" && !slices.Contains(candidates, req.Given) {
		candidates = slices.Insert(candidates, 0, req.Given)
	}
	return candidates, nil
}
