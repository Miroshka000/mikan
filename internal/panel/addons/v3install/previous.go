package v3install

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/store/db"
)

// protocolV3 is what an installation of addons v3 speaks (addon_installs.protocol).
const protocolV3 = 3

// predecessor is an installation whose data a new one may get.
type predecessor struct {
	v3consent.Previous
	// own: it is the pair's of the version, whose row is the only one there can be.
	own bool
	// scanned: its KV has no credentials of the panel (§16.6). Nothing of v3 reads it before.
	scanned bool
}

// previous are the installations whose data a new installation of v may get, the one of the same name
// first, read through q: whose they are is judged anew in the transaction that installs. One that has
// nothing to do with v is not there; one that has only the name is, with the reason it gives nothing.
func (s *Service) previous(ctx context.Context, q *db.Queries, v v3trust.Verified) ([]predecessor, error) {
	rows, err := q.ListAddonPredecessors(ctx, db.ListAddonPredecessorsParams{Ref: v.Ref, PublisherFp: v.PublisherFP, Since: s.d.Now().Add(-v3store.RemovedKeep).Unix()})
	if err != nil {
		return nil, fmt.Errorf("v3install: whose data %s may get: %w", v.Ref, err)
	}
	var found []predecessor
	for _, row := range rows {
		p, err := s.predecessor(row, v)
		if err != nil {
			return nil, err
		}
		switch {
		case p.own && !p.Removed: // the version takes its row or none, so no other can be its
			return []predecessor{p}, nil
		case p.Proof != v3consent.ProofNone || row.Ref == v.Ref || row.Iid == nameOf(v.Ref):
			found = append(found, p)
		}
	}
	slices.SortStableFunc(found, func(a, b predecessor) int { return cmp.Compare(rank(a, v), rank(b, v)) })
	return found, nil
}

// rank puts what the admin most likely means first: the data he may give, those of the very name before
// the others.
func rank(p predecessor, v v3trust.Verified) int {
	switch {
	case p.Proof == v3consent.ProofNone:
		return 2
	case p.IID != nameOf(v.Ref):
		return 1
	}
	return 0
}

func (s *Service) predecessor(row db.ListAddonPredecessorsRow, v v3trust.Verified) (predecessor, error) {
	p := predecessor{own: ofPair(row, v) || ofCatalogV2(row, v), scanned: row.Scanned, Previous: v3consent.Previous{IID: row.Iid, Ref: row.Ref, Version: row.Version,
		Protocol: int(row.Protocol), Removed: row.Removed}}
	p.Proof, p.Reason = Prove(row, v)
	// A signed one gets the data of its removed installation back without a word (§9.4).
	p.Decide = p.own && (!row.Removed || v.PublisherFP == "")
	if s.d.Explain == nil || row.Protocol == protocolV3 {
		return p, nil
	}
	rights, err := addons.DecodePermissions(row.Rights)
	if err != nil {
		// What it could do in v2 is told for reference alone: the version gets what the admin approves now.
		s.d.Log.Warn("the rights an addon had in v2 cannot be read", "addon", row.Iid)
		return p, nil
	}
	p.Rights = s.d.Explain(rights)
	return p, nil
}

// Prove tells what shows that the data of the installation row are of the author of v, ProofNone with the
// reason when nothing does (§2.6, §16.7). The name of a repository is no proof: it is anybody's once its
// owner has renamed it.
func Prove(row db.ListAddonPredecessorsRow, v v3trust.Verified) (v3consent.Proof, v3consent.PreviousReason) {
	switch kind := v3auth.SourceKind(row.SourceKind); {
	case ofPair(row, v) && v.PublisherFP != "":
		return v3consent.ProofPublisherKey, ""
	case kind != v.Kind || row.SourceID != v.SourceID:
		return v3consent.ProofNone, v3consent.ReasonOriginOther
	case kind == v3auth.SourceRegistry:
		return proveRepo(row, v)
	case kind == v3auth.SourceThirdParty && row.Protocol != protocolV3:
		return proveSource(row, v)
	case ofCatalogV2(row, v):
		return v3consent.ProofCatalog, ""
	case kind == v3auth.SourceCatalog:
		return v3consent.ProofNone, v3consent.ReasonUnproven
	}
	return v3consent.ProofAdmin, ""
}

// proveRepo holds both to one repository of one owner. A number that is not known proves nothing.
func proveRepo(row db.ListAddonPredecessorsRow, v v3trust.Verified) (v3consent.Proof, v3consent.PreviousReason) {
	switch {
	case row.RepoID == 0 || v.RepoID == 0:
		return v3consent.ProofNone, v3consent.ReasonRepoUnknown
	case row.RepoID != v.RepoID:
		return v3consent.ProofNone, v3consent.ReasonRepoOther
	case row.OwnerID == 0 || v.OwnerID == 0:
		return v3consent.ProofNone, v3consent.ReasonOwnerUnknown
	case row.OwnerID != v.OwnerID:
		return v3consent.ProofNone, v3consent.ReasonOwnerOther
	}
	return v3consent.ProofRegistry, ""
}

// proveSource holds an addon of v2 to the key its source had then, by which it is kept, and to its id.
func proveSource(row db.ListAddonPredecessorsRow, v v3trust.Verified) (v3consent.Proof, v3consent.PreviousReason) {
	key, err := addontrust.ParsePublisherKey(row.SourceKey)
	switch {
	case row.PublisherFp == "":
		return v3consent.ProofNone, v3consent.ReasonSourceUnsigned
	case err != nil || addontrust.Fingerprint(key) != row.PublisherFp:
		return v3consent.ProofNone, v3consent.ReasonSourceKeyOther
	case row.Iid != nameOf(v.Ref):
		return v3consent.ProofNone, v3consent.ReasonOriginOther
	}
	return v3consent.ProofSourceKey, ""
}

func ofPair(row db.ListAddonPredecessorsRow, v v3trust.Verified) bool {
	return row.Ref == v.Ref && row.PublisherFp == v.PublisherFP
}

// ofCatalogV2: row is the addon of protocol 1 or 2 that v is of in mikan's catalog. An official addon has one
// iid, by which its provider and the payments know it, so v takes its place.
func ofCatalogV2(row db.ListAddonPredecessorsRow, v v3trust.Verified) bool {
	return row.Protocol != protocolV3 && row.Ref == v.Ref && v.Kind == v3auth.SourceCatalog && row.SourceKind == string(v3auth.SourceCatalog)
}

func nameOf(ref string) string {
	_, name, _ := strings.Cut(ref, "/")
	return name
}

// measure tells how much each of previous keeps, for a window: an approval goes by whose the data are
// alone, and an addon that runs writes its own meanwhile.
func (s *Service) measure(ctx context.Context, q *db.Queries, previous []v3consent.Previous) error {
	if len(previous) == 0 {
		return nil
	}
	iids := make([]string, len(previous))
	for i, p := range previous {
		iids[i] = p.IID
	}
	sizes, err := q.ListAddonKeptSizes(ctx, iids)
	if err != nil {
		return fmt.Errorf("v3install: how much is kept of %d installations: %w", len(iids), err)
	}
	for _, size := range sizes {
		i := slices.Index(iids, size.Iid)
		previous[i].KVBytes, previous[i].GrantKeys = size.KvBytes, size.GrantKeys
	}
	return nil
}
