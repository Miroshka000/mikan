package v3trust

import (
	"time"

	"mikan/internal/panel/addons/v3auth"
)

// Timestamp is the verified freshness of a root of the catalog (§2.4): an online key signs it
// every day. Whoever takes that key can keep the catalog as it is, for as long as the root lasts,
// and no more: it names a root the catalog's key signed, and its seq does not run ahead of the
// clock, so the honest one of the next day is newer.
type Timestamp struct {
	Seq     int64  // when it was signed, unix seconds
	SHA256  string // hex, of its bytes
	Expires time.Time

	root   string // SHA256 of the root it is of
	signer string // the fingerprint of the key of the root that signed it
}

// VerifyTimestamp reads the freshness of root, a root of the catalog, from b, its bytes, and sig,
// the .sig file next to it: one of the keys root names signed it, it points at root by seq and
// sha256, it is no older than seen, its own seq is no time ahead of now and it ends no further
// ahead than seven days. That of another root is ErrOtherRoot: the catalog came out anew between
// two requests.
func VerifyTimestamp(root *Root, b, sig []byte, seen Seen, now time.Time) (*Timestamp, error) {
	k := kindCatalogTimestamp
	signer, err := k.verify(b, sig, root.freshness...)
	if err != nil {
		return nil, err
	}
	var form timestampForm
	if err := k.decode(b, &form); err != nil {
		return nil, err
	}
	if err := k.malformed(form.check()); err != nil {
		return nil, err
	}
	if form.IndexSeq != root.Seq || form.IndexSHA256 != root.SHA256 {
		return nil, k.fault(ErrOtherRoot, "it is of root %d, not of %d at hand", form.IndexSeq, root.Seq)
	}
	t := &Timestamp{Seq: form.Seq, SHA256: hexSHA256(b), Expires: timeOf(form.Expires), root: root.SHA256, signer: signer}
	if err := seen.check(k, signer, t.Seq, t.SHA256); err != nil {
		return nil, err
	}
	if err := k.checkNotAhead(time.Unix(t.Seq, 0), now); err != nil {
		return nil, err
	}
	if err := k.checkTerm(t.Expires, now); err != nil {
		return nil, err
	}
	return t, nil
}

// Seen is what the panel remembers of the freshness, for the next one to be no older.
func (t *Timestamp) Seen() Seen { return Seen{Key: t.signer, Seq: t.Seq, SHA256: t.SHA256} }

// Index is a root with what goes along with it: for the catalog its freshness, and the docs of
// its addons the panel has at hand. One without a root is that of a place the panel has none of,
// though the place has published it (Unread).
type Index struct {
	Root      *Root
	Timestamp *Timestamp // the catalog's alone
	// Docs are by ref. The doc of an addon whose publisher's VerifyPublisher refuses is one of them,
	// as VerifyDocument gave it: the root holds it, and without it the versions it revokes would run
	// on for a mistake of their author. Only what needs a former key of the publisher waits then
	// (ErrIncomplete).
	Docs map[string]*Document

	// unread is whose index it is when there is no root.
	unread *Origin
}

// Unread stands for the index of o where none is at hand and there may be one: it could not be
// read, or what was kept does not go with this build. It is never in force (CheckFresh), so it
// suspends nothing, and an install or another key of a publisher waits for the one that is not here:
// what that one revokes nobody knows. A place that has published no index yet has none to wait for,
// and nil or nothing stands for it.
func Unread(o Origin) *Index { return &Index{unread: &o} }

// origin is whose index x is, nil for nobody's.
func (x *Index) origin() *Origin {
	switch {
	case x == nil:
		return nil
	case x.Root != nil:
		return &x.Root.Origin
	}
	return x.unread
}

// CheckFresh refuses an index that is out of date at now with catalog_stale, naming the document
// that ended (§2.4). Nothing is installed or updated by such an index, and it suspends nothing:
// what is installed runs on. What it has revoked stays closed to an install (InstallVerdict). Of one
// that is Unread it names the root.
func (x *Index) CheckFresh(now time.Time) error {
	if x.Root == nil {
		return refuse(CodeCatalogStale, x.unread.kind().name, "none has been read")
	}
	if ended(x.Root.Expires, now) {
		return stale(x.Root.Origin.kind(), x.Root.Expires, now)
	}
	if x.Root.Origin.Kind != v3auth.SourceCatalog {
		return nil
	}
	stamp := x.stamp()
	switch {
	case stamp == nil:
		return refuse(CodeCatalogStale, kindCatalogTimestamp.name, "the root at hand has no freshness")
	case ended(stamp.Expires, now):
		return stale(kindCatalogTimestamp, stamp.Expires, now)
	}
	return nil
}

// ended says whether a document that expires at expires is out of date at now, by a clock that
// may be ahead of its signer's.
func ended(expires, now time.Time) bool { return now.After(expires.Add(clockSkew)) }

func stale(k kind, expires, now time.Time) error {
	return refuse(CodeCatalogStale, k.name, "it ended at %s, now is %s", expires.Format(time.RFC3339), now.UTC().Format(time.RFC3339))
}

// FreshUntil is when the index goes out of date by its documents, for the admin's page: the zero
// time for a root of the catalog without its freshness, and for one that is Unread.
func (x *Index) FreshUntil() time.Time {
	if x.Root == nil {
		return time.Time{}
	}
	if x.Root.Origin.Kind != v3auth.SourceCatalog {
		return x.Root.Expires
	}
	stamp := x.stamp()
	switch {
	case stamp == nil:
		return time.Time{}
	case stamp.Expires.Before(x.Root.Expires):
		return stamp.Expires
	}
	return x.Root.Expires
}

// stamp is the freshness of this very root, nil when the panel has none of it at hand.
func (x *Index) stamp() *Timestamp {
	if x.Timestamp == nil || x.Timestamp.root != x.Root.SHA256 {
		return nil
	}
	return x.Timestamp
}

// doc is the doc of ref verified under this very root, nil when the panel has none at hand.
func (x *Index) doc(ref string) *Document {
	d := x.Docs[ref]
	if d == nil || d.Root.SHA256 != x.Root.SHA256 || d.Entry.Ref != ref {
		return nil
	}
	return d
}
