package v3trust

import (
	"slices"
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// Build is a build of an installation as the documents judge it: one that runs, one approved for
// an update, or one the admin is about to install.
type Build struct {
	// Kind and SourceID are where the installation comes from.
	Kind     v3auth.SourceKind
	SourceID int64
	Ref      string
	Version  string
	// SignerFP is the fingerprint of the key that signed its manifest, "" for an unsigned one:
	// addon_manifests.publisher_fp, not the installation's, whose key may have changed since.
	SignerFP string
}

// Decision is what the documents say against a build. The zero Decision is nothing.
type Decision struct {
	// Reason is why the build must not run: key_revoked, revoked or outdated.
	Reason v3auth.SuspendReason
	// By is whose document says so.
	By v3auth.SourceKind
	// Note is the reason the document gives, and At when: "" and zero for an addon that is gone
	// from its root without a word, and for outdated.
	Note string
	At   time.Time
	// MinSafeVersion is the oldest version that may run, for outdated.
	MinSafeVersion string
}

// Verdict says what indexes speak against b, a build of an installation, at now (§2.7, В5, В6): the
// scanner suspends by it what runs. What is about to be installed goes by InstallVerdict. An index
// has a say by its origin: the catalog's on every build, the registry's on those from the registry
// and from sources, a source's on its own alone. It speaks by revoked_keys, revoked_refs and the
// doc of the addon it has at hand (revoked, min_safe_version); that an addon is gone from a root
// counts against the builds that came from that root alone. Of several reasons the one hardest to
// lift counts: a revoked key, then a revocation, then a version below min_safe_version.
//
// Only an index in force speaks (Index.CheckFresh). One out of date, one Unread, a nil one, or a
// document that was not verified says nothing: it neither revokes nor clears.
//
// The error is ErrIncomplete: an index in force lists the addon, and its doc is not at hand
// (Index.Docs), so what it may say of the version is not known. The Decision beside it is what is
// known, and the scanner goes by it.
func Verdict(b Build, now time.Time, indexes ...*Index) (Decision, error) {
	inForce := slices.DeleteFunc(ruling(b, indexes), func(x *Index) bool { return x.CheckFresh(now) != nil })
	return weigh(b, inForce)
}

// InstallVerdict says what indexes speak against an install of b, an update or a rollback to it, at
// now (§2.7, Р34): Decision.Refusal is the answer to it. It goes by the rules of Verdict but one: an
// index out of date speaks as well. What it revoked stays revoked until a newer one takes it back,
// or a week without a new freshness would open again whatever the catalog has closed.
//
// The error says that more may speak against b than the Decision has. With no refusal in the
// Decision it is the answer itself, as new installs and updates are closed then (§2.4):
// ErrIncomplete when the index b came from has not been given or a doc of its addon is not at hand,
// otherwise catalog_stale when an index that has a say is out of date or Unread, b's own named before
// another's. The admin's own addon has no index of its own, so there it can be the catalog's alone.
// The catalog or the registry that is not among indexes has published nothing yet: whoever could not
// read it gives it as Unread.
func InstallVerdict(b Build, now time.Time, indexes ...*Index) (Decision, error) {
	speak := ruling(b, indexes)
	d, err := weigh(b, speak)
	switch {
	case err != nil:
		return d, err
	case b.Kind != v3auth.SourceLocal && !slices.ContainsFunc(speak, func(x *Index) bool { return x.origin().owns(b) }):
		return d, rootKinds[b.Kind].fault(ErrIncomplete, "the index %s comes from has not been given", b.Ref)
	}
	return d, checkInForce(b, speak, now)
}

// ruling are those of indexes that have a say on b (В6), in force, out of date or Unread.
func ruling(b Build, indexes []*Index) []*Index {
	var speak []*Index
	for _, x := range indexes {
		if o := x.origin(); o != nil && o.rules(b) {
			speak = append(speak, x)
		}
	}
	return speak
}

// weigh is the reason hardest to lift of those speak give against b, with ErrIncomplete beside it
// when one of them cannot tell.
func weigh(b Build, speak []*Index) (Decision, error) {
	var worst Decision
	var incomplete error
	for _, x := range speak {
		d, err := x.judge(b)
		if err != nil {
			incomplete = err
		}
		if weight(d.Reason) > weight(worst.Reason) {
			d.By = x.origin().Kind
			worst = d
		}
	}
	return worst, incomplete
}

// checkInForce refuses with catalog_stale while one of speak, the indexes that have a say on b, is
// out of date at now or Unread. It names the one b came from before another: whoever may do without
// another's never does without b's own.
func checkInForce(b Build, speak []*Index, now time.Time) error {
	var stale error
	for _, x := range speak {
		if err := x.CheckFresh(now); err != nil && (stale == nil || x.origin().owns(b)) {
			stale = err
		}
	}
	return stale
}

// revokedBy says of the fingerprint of a key whether one of speak revokes it, in force or out of
// date: a key that is revoked hands its place to no other (§2.6), and what one takes by it is not
// given back once the index is in force again.
func revokedBy(speak []*Index) func(fp string) bool {
	return func(fp string) bool {
		return slices.ContainsFunc(speak, func(x *Index) bool {
			if x.Root == nil {
				return false
			}
			_, revoked := x.Root.RevokedKeys[fp]
			return revoked
		})
	}
}

// rules says whether the documents of o have a say on b (В6).
func (o Origin) rules(b Build) bool {
	switch o.Kind {
	case v3auth.SourceCatalog:
		return true
	case v3auth.SourceRegistry:
		return b.Kind == v3auth.SourceRegistry || b.Kind == v3auth.SourceThirdParty
	case v3auth.SourceThirdParty:
		return o.owns(b)
	}
	return false
}

// owns says whether b was installed from o.
func (o Origin) owns(b Build) bool { return o.Kind == b.Kind && o.SourceID == b.SourceID }

// judge is what the documents of one index say against b, the weightiest first.
func (x *Index) judge(b Build) (Decision, error) {
	if x.Root == nil {
		return Decision{}, nil
	}
	if r, revoked := x.Root.RevokedKeys[b.SignerFP]; revoked {
		return Decision{Reason: v3auth.SuspendKeyRevoked, Note: r.Reason, At: r.At}, nil
	}
	if r, revoked := x.Root.RevokedRefs[b.Ref]; revoked {
		return Decision{Reason: v3auth.SuspendRevoked, Note: r.Reason, At: r.At}, nil
	}
	if _, listed := x.Root.Entry(b.Ref); !listed {
		if x.Root.Origin.owns(b) {
			return Decision{Reason: v3auth.SuspendRevoked}, nil
		}
		return Decision{}, nil
	}
	doc := x.doc(b.Ref)
	if doc == nil {
		return Decision{}, kindAddonDoc.fault(ErrIncomplete, "the %s lists %s, and its doc is not at hand", x.Root.Origin.Kind, b.Ref)
	}
	if r, revoked := doc.Revoked[b.Version]; revoked {
		return Decision{Reason: v3auth.SuspendRevoked, Note: r.Reason, At: r.At}, nil
	}
	if doc.Unsafe(b.Version) {
		return Decision{Reason: v3auth.SuspendOutdated, MinSafeVersion: doc.MinSafeVersion}, nil
	}
	return Decision{}, nil
}

// NewestFirst are the versions of the addon, which its publisher may write down in any order.
func (d *Document) NewestFirst() []Version {
	return slices.SortedStableFunc(slices.Values(d.Versions), func(a, b Version) int { return compareVersions(b.Version, a.Version) })
}

// Unsafe says whether version is below the oldest one of the addon that may run.
func (d *Document) Unsafe(version string) bool {
	return d.MinSafeVersion != "" && compareVersions(version, d.MinSafeVersion) < 0
}

// weight orders the reasons by how hard they are to lift (v3auth.SuspendReason).
func weight(r v3auth.SuspendReason) int {
	switch r {
	case v3auth.SuspendKeyRevoked:
		return 3
	case v3auth.SuspendRevoked:
		return 2
	case v3auth.SuspendOutdated:
		return 1
	}
	return 0
}

// Refusal is the answer to an install, an update or a rollback to the build (Р34), nil when
// nothing speaks against it.
func (d Decision) Refusal() error {
	switch d.Reason {
	case v3auth.SuspendKeyRevoked:
		return refuse(CodePublisherRevoked, "", "the %s revoked the key that signed it: %q", d.By, d.Note)
	case v3auth.SuspendRevoked:
		return refuse(CodeAddonRevoked, "", "the %s revoked it: %q", d.By, d.Note)
	case v3auth.SuspendOutdated:
		return refuse(CodeVersionUnsafe, d.MinSafeVersion, "the %s lets no version below %s run", d.By, d.MinSafeVersion)
	}
	return nil
}
