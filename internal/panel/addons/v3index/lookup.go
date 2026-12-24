package v3index

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/secure"
)

// Found is a version of an addon whose chain holds down to its manifest.
type Found struct {
	v3trust.Verified
	// Indexes are the indexes as they stood when it was found, with the docs of this addon: what
	// v3trust.InstallVerdict, ChainFPs and VerifyRotation judge it by. One the panel has none of is
	// among them as Unread. They need no network, so an install judges by them within its transaction
	// too.
	Indexes []*v3trust.Index
}

// Lookup finds the version of ref, the latest one for "", in the first place of from that lists
// it; without from in the catalog, then the registry, then the sources by their id. A namespace of
// mikan's own is looked for in the catalog alone.
//
// The error is
//   - v3trust.ErrNotListed: no place has such an addon or such a version;
//   - a *spec.InstallError: catalog_stale with the document that is out of date, or that cannot be
//     read at all, when the version would come from there, and what v3trust refuses the version
//     with;
//   - for a source what is wrong with it, by SourceCode; for a doc or a manifest of any place that
//     it could not be read, after the whole chain was read once more.
//
// That a version is revoked is not looked at: v3trust.InstallVerdict says so by Found.Indexes.
func (x *Index) Lookup(ctx context.Context, ref, version string, from ...Place) (Found, error) {
	places, err := x.lookupPlaces(ctx, ref, from)
	if err != nil {
		return Found{}, err
	}
	// Slow servers are waited for all at once: those of the catalog and the registry, which speak of
	// every version, and those of the sources when it comes to them.
	x.await(ctx, x.catalog, x.registry)
	missing := fmt.Errorf("%w: %s %s", v3trust.ErrNotListed, ref, version)
	unsure := false
	for i, p := range places {
		if p.isSource() && (i == 0 || !places[i-1].isSource()) {
			x.await(ctx, places[i:]...)
		}
		found, err := x.lookIn(ctx, p, ref, version)
		var cannotTell *unsureError
		switch {
		case err == nil:
			return found, nil
		case errors.As(err, &cannotTell):
			// Another place may have it. If none has, this is why.
			if !unsure {
				missing, unsure = cannotTell.err, true
			}
		case !errors.Is(err, v3trust.ErrNotListed) && !errors.Is(err, ErrAbsent):
			return Found{}, err
		}
	}
	if ctx.Err() != nil {
		return Found{}, ctx.Err()
	}
	return Found{}, missing
}

// lookupPlaces are those of the places from, of all without it, that ref may be listed in.
func (x *Index) lookupPlaces(ctx context.Context, ref string, from []Place) ([]*place, error) {
	places, err := x.places(ctx)
	official := v3auth.OfficialNamespace(ref)
	return slices.DeleteFunc(places, func(p *place) bool {
		return len(from) > 0 && !slices.Contains(from, p.Place) || official != (p.Kind == v3auth.SourceCatalog)
	}), err
}

// unsureError: whether the place has the version cannot be told, for err.
type unsureError struct{ err error }

func (e *unsureError) Error() string { return e.err.Error() }
func (e *unsureError) Unwrap() error { return e.err }

// lookIn finds the version in one place.
func (x *Index) lookIn(ctx context.Context, p *place, ref, version string) (Found, error) {
	c, err := x.current(ctx, p)
	if err == nil && p.isSource() {
		// What the source publishes now is signed by a key nobody has taken: nothing is installed
		// from it by what it published before.
		err = p.keyChanged()
	}
	if err != nil {
		return Found{}, unread(p, err)
	}
	var found Found
	err = x.under(ctx, p, c, func(c *chain) (err error) {
		found, err = x.lookUnder(ctx, p, c, ref, version)
		return err
	})
	return found, err
}

// unread is the refusal when there is no index of p at hand.
func unread(p *place, err error) error {
	switch {
	case errors.Is(err, ErrAbsent), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case p.isSource():
		return &unsureError{err}
	}
	return &unsureError{&spec.InstallError{Code: v3trust.CodeCatalogStale, Value: p.origin.Document(), Reason: "none has been read: " + err.Error()}}
}

// lookUnder finds the version under the chain c of p.
func (x *Index) lookUnder(ctx context.Context, p *place, c *chain, ref, version string) (Found, error) {
	fresh := c.index().CheckFresh(x.now())
	entry, listed := c.root.Entry(ref)
	switch {
	case !listed && fresh == nil:
		return Found{}, fmt.Errorf("%w: %s", v3trust.ErrNotListed, ref)
	case !listed:
		return Found{}, &unsureError{fresh} // it may be in the index that has not come
	case fresh != nil:
		return Found{}, fresh
	}
	doc, err := x.document(ctx, p, c, ref)
	if err != nil {
		return Found{}, err
	}
	if version == "" {
		version = entry.Version
	}
	v, err := x.version(ctx, p, doc, version)
	if err != nil {
		return Found{}, err
	}
	if p.isSource() {
		if err := x.checkSourceVersion(ctx, v); err != nil {
			return Found{}, err
		}
	}
	indexes := []*v3trust.Index{c.index()}
	for _, other := range []*place{x.catalog, x.registry} {
		if other == p {
			continue
		}
		if index := x.look(ctx, other, []string{ref}); index != nil {
			indexes = append(indexes, index)
		}
	}
	if ctx.Err() != nil {
		return Found{}, ctx.Err()
	}
	return Found{Verified: v, Indexes: indexes}, nil
}

// checkSourceVersion holds a version of a source to the registry's key of its namespace. While the
// registry cannot be read and never could, whose the namespace is cannot be told: nothing of it
// is installed then. A registry that has published nothing yet holds none.
func (x *Index) checkSourceVersion(ctx context.Context, v v3trust.Verified) error {
	registry, err := x.current(ctx, x.registry)
	if err != nil && !errors.Is(err, ErrAbsent) {
		var why *unsureError
		if err = unread(x.registry, err); errors.As(err, &why) {
			return why.err
		}
		return err
	}
	return x.checkPin(ctx, v, registry)
}

// Snapshot are the indexes of all places as they stand, those out of date too, each with the docs
// of those of refs it lists: what v3trust.Verdict, InstallVerdict and VerifyRotation go by. A place
// that has published none is left out, and one that could not be read is Unread: what it revoked is not
// known. So is a doc that cannot be read (v3trust.ErrIncomplete). The error is of the database, or that
// the caller left.
func (x *Index) Snapshot(ctx context.Context, refs ...string) ([]*v3trust.Index, error) {
	places, err := x.places(ctx)
	if err != nil {
		return nil, err
	}
	indexes := make([]*v3trust.Index, len(places))
	each(len(places), func(i int) { indexes[i] = x.look(ctx, places[i], refs) })
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return slices.DeleteFunc(indexes, func(index *v3trust.Index) bool { return index == nil }), nil
}

// AtHand are the indexes of all places as the panel has them, each with the docs that have been read: a
// Snapshot that waits for no network. A place nothing is known of yet is Unread, as one that could not be
// read. The error is of the database.
func (x *Index) AtHand(ctx context.Context) ([]*v3trust.Index, error) {
	places, err := x.places(ctx)
	if err != nil {
		return nil, err
	}
	var indexes []*v3trust.Index
	for _, p := range places {
		x.recall(p)
		if c := p.atHand(); c != nil {
			indexes = append(indexes, c.index())
		} else if _, err := p.cache.Last(); !errors.Is(err, ErrAbsent) {
			indexes = append(indexes, v3trust.Unread(p.origin))
		}
	}
	return indexes, nil
}

// Newer is the catalog as the panel has it, with the doc of ref, when it is a later one than root: what it has
// revoked since. nil otherwise. The network is asked for a doc that has changed since alone, and one that is
// not to be had is left out.
func (x *Index) Newer(ctx context.Context, root *v3trust.Root, ref string) *v3trust.Index {
	p := x.catalog
	x.recall(p)
	c := p.atHand()
	if c == nil || c.root.Seq <= root.Seq {
		return nil
	}
	x.warnUnread(ctx, p, x.documents(ctx, p, c, []string{ref}))
	return c.index()
}

// warnUnread says once that docs of p were not read for err: not each time an old failure is given again, nor
// when the caller of ctx has left.
func (x *Index) warnUnread(ctx context.Context, p *place, err error) {
	var paused *pausedError
	if err != nil && ctx.Err() == nil && !errors.As(err, &paused) {
		x.log.Warn("addons: docs of protocol 3 were not read", "url", p.root, "err", err)
	}
}

// Read reads the docs of those of refs each place lists, and its index too when that is out of date, for
// AtHand to give. It calls came as each place is done, so a slow one holds up no other, and returns after
// the last. The error is of the database.
func (x *Index) Read(ctx context.Context, came func(), refs ...string) error {
	places, err := x.places(ctx)
	if err != nil {
		return err
	}
	each(len(places), func(i int) {
		x.look(ctx, places[i], refs)
		came()
	})
	return nil
}

// look is the index of p with the docs of those of refs it lists: Unread when it could not be read, nil
// when p has published none. Whoever asks looks at ctx himself.
func (x *Index) look(ctx context.Context, p *place, refs []string) *v3trust.Index {
	c, err := x.current(ctx, p)
	if errors.Is(err, ErrAbsent) {
		return nil
	}
	if err != nil {
		return v3trust.Unread(p.origin)
	}
	x.warnUnread(ctx, p, x.under(ctx, p, c, func(at *chain) error {
		c = at
		return x.documents(ctx, p, at, refs)
	}))
	return c.index()
}

// Document is a document of a chain byte for byte, as want.json of the host names one (want_doc in
// spec/addons/host.yaml).
type Document struct {
	// Name is the kind of document in trust.yaml, such as addon_doc.
	Name string
	Body []byte
	// SHA256 is the hex sha256 of Body, and Sig its signature as base64, "" for a document that
	// another one holds by the sha256.
	SHA256, Sig string
}

// ErrNotKept: the disk does not have a document of the chain, or has spoilt it.
var ErrNotKept = errors.New("v3index: a document of the chain is not kept")

// placeAt is the place at among places.
func placeAt(places []*place, at Place) (*place, error) {
	i := slices.IndexFunc(places, func(p *place) bool { return p.Place == at })
	if i < 0 {
		return nil, fmt.Errorf("%w: no such place, %s %d", v3trust.ErrNotListed, at.Kind, at.SourceID)
	}
	return places[i], nil
}

// roots are the root of c, a chain of p, and the freshness of the catalog, without their bytes.
func (c *chain) roots(p *place) []Document {
	documents := []Document{{Name: p.origin.Document(), SHA256: c.kept.Root.SHA256, Sig: c.kept.Root.Sig}}
	if stamp := c.kept.Timestamp; stamp != nil {
		documents = append(documents, Document{Name: v3trust.TimestampDocument, SHA256: stamp.SHA256, Sig: stamp.Sig})
	}
	return documents
}

// docsOf are the doc of an addon and that of its publisher, without their bytes.
func docsOf(doc *v3trust.Document) []Document {
	documents := []Document{{Name: v3trust.AddonDocument, SHA256: doc.Entry.DocSHA256}}
	if doc.PublisherDoc != "" {
		documents = append(documents, Document{Name: v3trust.PublisherDocument, SHA256: doc.PublisherSHA256})
	}
	return documents
}

// bodies reads the bytes of documents from the disk.
func (x *Index) bodies(documents []Document) ([]Document, error) {
	for i, d := range documents {
		body, kept := x.disk.document(d.SHA256)
		if !kept || secure.SHA256Hex(string(body)) != d.SHA256 {
			return nil, fmt.Errorf("%w: %s %s", ErrNotKept, d.Name, d.SHA256)
		}
		documents[i].Body = body
	}
	return documents, nil
}

func namespaceOf(ref string) string {
	ns, _, _ := strings.Cut(ref, "/")
	return ns
}
