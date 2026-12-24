package v3migrate

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3install"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store/db"
)

// SuccessorState is whether an addon of v1 or v2 that stopped has a version of v3.
type SuccessorState string

const (
	SuccessorAvailable SuccessorState = "available"
	SuccessorNone      SuccessorState = "none"
	// SuccessorUnknown: what lists the addon cannot be read now, or tells no numbers of its repository.
	SuccessorUnknown SuccessorState = "unknown"
	// SuccessorOwn: the addon is the admin's own, and no index lists it. He builds its version himself.
	SuccessorOwn SuccessorState = "own"
)

// Successor is the version of v3 of an addon that stopped (§16.8).
type Successor struct {
	State SuccessorState
	v3index.Place
	// Ref and Version are of the latest version there, "" but for SuccessorAvailable.
	Ref, Version string
	// Proof is what the data go to it by, with the Reason where they do not (v3install.Prove).
	Proof  v3consent.Proof
	Reason v3consent.PreviousReason
}

// successorDocs is how many addons of the registry are looked at for one that stopped: a repository has at
// most as many.
const successorDocs = 16

// OfferedAddons is what the places offer (v3index.Index).
type OfferedAddons interface {
	List(ctx context.Context) ([]v3index.Entry, v3index.Freshness, error)
	Snapshot(ctx context.Context, refs ...string) ([]*v3trust.Index, error)
}

// Successors finds the versions of v3 of the addons that stopped.
type Successors struct {
	q          *db.Queries
	index      OfferedAddons
	identities *Identities
}

// NewSuccessors looks in index, by the repositories identities learns.
func NewSuccessors(q *db.Queries, index OfferedAddons, identities *Identities) *Successors {
	return &Successors{q: q, index: index, identities: identities}
}

// Of is the version of v3 of the installation iid, which stopped with its protocol: an addon of the same
// place, by its repository in the registry and by its id anywhere else. v3auth.ErrNotFound for any other
// installation.
func (x *Successors) Of(ctx context.Context, iid string) (Successor, error) {
	was, err := x.stopped(ctx, iid)
	if err != nil {
		return Successor{}, err
	}
	out := Successor{State: SuccessorOwn, Place: v3index.Place{Kind: v3auth.SourceKind(was.SourceKind), SourceID: was.SourceID}}
	switch {
	case out.Kind == v3auth.SourceLocal:
		return out, nil
	case out.Kind == v3auth.SourceRegistry && was.OwnerID == 0:
		x.identities.Fill(ctx)
		if was, err = x.stopped(ctx, iid); err != nil {
			return Successor{}, err
		}
	}
	entries, fresh, err := x.index.List(ctx)
	if err != nil {
		return Successor{}, err
	}
	out.State = SuccessorNone
	if state := fresh.Of(out.Place).State; state != v3index.StateFresh && state != v3index.StateAbsent || out.Kind == v3auth.SourceRegistry && was.RepoID == 0 {
		out.State = SuccessorUnknown
	}
	return x.find(ctx, was, entries, out)
}

// stopped is the installation iid of an addon of v1 or v2.
func (x *Successors) stopped(ctx context.Context, iid string) (db.ListAddonPredecessorsRow, error) {
	rows, err := x.q.ListAddonPredecessors(ctx, db.ListAddonPredecessorsParams{Since: math.MaxInt64})
	if err != nil {
		return db.ListAddonPredecessorsRow{}, fmt.Errorf("v3migrate: the addons that stopped: %w", err)
	}
	i := slices.IndexFunc(rows, func(r db.ListAddonPredecessorsRow) bool { return r.Iid == iid })
	if i < 0 {
		return db.ListAddonPredecessorsRow{}, v3auth.ErrNotFound
	}
	return rows[i], nil
}

// find fills out with the best of entries for the addon was: one its data may go to, and of its name.
func (x *Successors) find(ctx context.Context, was db.ListAddonPredecessorsRow, entries []v3index.Entry, out Successor) (Successor, error) {
	entries = slices.DeleteFunc(slices.Clone(entries), func(e v3index.Entry) bool {
		return e.Place != out.Place || !related(was, e.Ref, out.Kind) || e.Decision.Refusal() != nil
	})
	slices.SortStableFunc(entries, func(a, b v3index.Entry) int { return cmp.Compare(unlike(a, was), unlike(b, was)) })
	entries = entries[:min(len(entries), successorDocs)]
	docs, err := x.docs(ctx, out.Kind, entries)
	if err != nil {
		return Successor{}, err
	}
	for _, e := range entries {
		v := v3trust.Verified{Kind: e.Kind, SourceID: e.SourceID, Ref: e.Ref}
		if doc := docs[e.Ref]; doc != nil {
			v.PublisherFP, v.RepoID, v.OwnerID = addontrust.Fingerprint(doc.Key), doc.RepoID, doc.OwnerID
		}
		if out.Kind == v3auth.SourceRegistry && (was.RepoID == 0 || v.RepoID != was.RepoID) {
			continue // the name alone is the same, or nobody knows
		}
		proof, reason := v3install.Prove(was, v)
		if out.State == SuccessorAvailable && (proof == v3consent.ProofNone || out.Proof != v3consent.ProofNone) {
			continue
		}
		out.State, out.Ref, out.Version, out.Proof, out.Reason = SuccessorAvailable, e.Ref, e.Version, proof, reason
	}
	return out, nil
}

// docs are the docs of entries by ref, read for the registry alone: it tells an addon by its repository.
func (x *Successors) docs(ctx context.Context, kind v3auth.SourceKind, entries []v3index.Entry) (map[string]*v3trust.Document, error) {
	if kind != v3auth.SourceRegistry || len(entries) == 0 {
		return nil, nil
	}
	refs := make([]string, len(entries))
	for i, e := range entries {
		refs[i] = e.Ref
	}
	indexes, err := x.index.Snapshot(ctx, refs...)
	if err != nil {
		return nil, err
	}
	for _, index := range indexes {
		if index.Root != nil && index.Root.Origin.Kind == kind {
			return index.Docs, nil
		}
	}
	return nil, nil
}

// related: ref may be the addon was under v3. The registry may have it by another name, in the namespace
// of its owner.
func related(was db.ListAddonPredecessorsRow, ref string, kind v3auth.SourceKind) bool {
	ns, name, _ := strings.Cut(ref, "/")
	owner, _, _ := strings.Cut(was.Ref, "/")
	return name == was.Iid || kind == v3auth.SourceRegistry && ns == owner
}

// unlike orders the entries of the very name before the others.
func unlike(e v3index.Entry, was db.ListAddonPredecessorsRow) int {
	if _, name, _ := strings.Cut(e.Ref, "/"); name == was.Iid {
		return 0
	}
	return 1
}
