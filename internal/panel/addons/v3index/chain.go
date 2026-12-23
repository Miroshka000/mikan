package v3index

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3trust"
)

// chain is what a place published, verified together: its root and, of the catalog, the
// freshness of this very root. It never changes but for the docs of addons, which are read when
// they are asked for.
type chain struct {
	root  *v3trust.Root
	stamp *v3trust.Timestamp // the catalog's alone
	// kept is the record the disk goes by.
	kept record
	docs *library
}

// id tells one chain from another.
func (c *chain) id() string {
	if c.kept.Timestamp == nil {
		return c.kept.Root.SHA256
	}
	return c.kept.Root.SHA256 + c.kept.Timestamp.SHA256
}

// index is the chain as v3trust judges by it, with every doc that has been read.
func (c *chain) index() *v3trust.Index {
	return &v3trust.Index{Root: c.root, Timestamp: c.stamp, Docs: c.docs.all()}
}

// name adds to documents the sha256 of those p goes by: of its record, and of every document the
// chain at hand names as far as it has been read.
func (p *place) name(documents map[string]bool) {
	seen := p.recorded()
	documents[seen.Root.SHA256] = true
	documents[seen.Timestamp.orNone().SHA256] = true
	c := p.atHand()
	if c == nil {
		return
	}
	for _, e := range c.root.Entries {
		documents[e.DocSHA256] = true
	}
	for _, doc := range c.docs.all() {
		documents[doc.PublisherSHA256] = true
		for _, v := range doc.Versions {
			documents[v.ManifestSHA256] = true
		}
	}
}

// library are the docs of addons read under one root, by ref. The chains of one root share it: a
// new freshness changes no doc.
type library struct {
	flight singleflight.Group

	mu     sync.Mutex
	read   map[string]*v3trust.Document
	failed map[string]failure
}

// failure is why a doc, or that of its publisher, could not be read, and when.
type failure struct {
	err error
	at  time.Time
}

func newLibrary() *library {
	return &library{read: map[string]*v3trust.Document{}, failed: map[string]failure{}}
}

func (l *library) all() map[string]*v3trust.Document {
	l.mu.Lock()
	defer l.mu.Unlock()
	return maps.Clone(l.read)
}

// at is the doc of ref when it has been read, else nil.
func (l *library) at(ref string) *v3trust.Document {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.read[ref]
}

// known is the doc of ref read before, or why it could not be read less than RetryAfter ago; both
// nil when it is to be read. The two come together when it is the publisher's that was not read.
func (l *library) known(ref string, now time.Time) (*v3trust.Document, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, failed := l.failed[ref]
	switch {
	case !failed:
		return l.read[ref], nil
	case addons.Within(RetryAfter, f.at, now):
		return l.read[ref], &pausedError{f.err}
	}
	return nil, nil
}

// put keeps what a read of ref came to. A doc it had stays when the read brought none.
func (l *library) put(ref string, doc *v3trust.Document, err error, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failed, ref)
	if err != nil {
		l.failed[ref] = failure{err, now}
	}
	if doc != nil {
		l.read[ref] = doc
	}
}

// retry lets the docs that could not be read be read again at once.
func (l *library) retry() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ref, f := range l.failed {
		l.failed[ref] = failure{err: f.err}
	}
}

// pausedError is a failure of a moment ago given again: the network is left alone for a while,
// so the pages that ask for the doc do not wait on it each time.
type pausedError struct{ err error }

func (e *pausedError) Error() string { return e.err.Error() }
func (e *pausedError) Unwrap() error { return e.err }

// document is the doc of ref under the root of c with its publisher's keys, read once for all who
// ask at a time and kept while the root is this one. A doc comes with an error when its publisher's
// was not read: what the author did wrong there takes back nothing the place revoked (readDocument).
// Once ctx is done nobody waits for the network, and the doc is what the disk has of it, with the error
// of ctx unless that is all.
func (x *Index) document(ctx context.Context, p *place, c *chain, ref string) (*v3trust.Document, error) {
	if doc, err := c.docs.known(ref, x.now()); doc != nil || err != nil {
		return doc, err
	}
	if ctx.Err() != nil {
		return x.keptDocument(ctx, p, c, ref)
	}
	read := c.docs.flight.DoChan(ref, func() (any, error) {
		// It is read for everybody who waits: that the one who came first leaves stops nothing.
		ctx, done := x.bounded(context.WithoutCancel(ctx))
		defer done()
		doc, err := x.readDocument(p, c.root, ref, x.held(ctx, p))
		c.docs.put(ref, doc, err, x.now())
		return c.docs.at(ref), err
	})
	select {
	case r := <-read:
		doc, _ := r.Val.(*v3trust.Document)
		return doc, r.Err
	case <-ctx.Done():
		return x.keptDocument(ctx, p, c, ref)
	}
}

// keptDocument is what the disk has of the doc of ref after ctx is done. Only a whole one is kept with c:
// the rest is still to be read from the network.
func (x *Index) keptDocument(ctx context.Context, p *place, c *chain, ref string) (*v3trust.Document, error) {
	doc, err := x.readDocument(p, c.root, ref, x.kept)
	if err != nil {
		return doc, ctx.Err()
	}
	c.docs.put(ref, doc, nil, x.now())
	return doc, nil
}

// documentsAtOnce is how many docs of one place are read at a time: each may be a mebibyte that takes
// many times that to parse, and a source is a stranger's.
const documentsAtOnce = 2

// documents reads the docs of those of refs the chain lists. One that cannot be read holds up no
// other: the error tells of all of them.
func (x *Index) documents(ctx context.Context, p *place, c *chain, refs []string) error {
	errs := make([]error, len(refs))
	var reads errgroup.Group
	reads.SetLimit(documentsAtOnce)
	for i, ref := range refs {
		if _, listed := c.root.Entry(ref); listed {
			reads.Go(func() error { _, errs[i] = x.document(ctx, p, c, ref); return nil })
		}
	}
	_ = reads.Wait() // errs has them all
	return errors.Join(errs...)
}

// readDocument reads the doc of ref and, when its key has changed before, the doc of its publisher, each
// by read: held or kept. The author writes the latter: when it is refused or not there, the doc is given
// as it is with the error, and what it revokes holds.
func (x *Index) readDocument(p *place, root *v3trust.Root, ref string, read reader) (doc *v3trust.Document, err error) {
	defer x.guard(p, &err)
	if err := v3trust.CheckNamespace(ref, root.Origin.Kind); err != nil {
		return nil, err
	}
	entry, _ := root.Entry(ref)
	err = read(entry.Doc, entry.DocSHA256, func(b []byte) (err error) {
		doc, err = v3trust.VerifyDocument(root, ref, b)
		return err
	})
	if err != nil || doc.PublisherDoc == "" {
		return doc, err
	}
	err = read(doc.PublisherDoc, doc.PublisherSHA256, func(b []byte) (err error) {
		whole, err := v3trust.VerifyPublisher(doc, b, x.now())
		if err == nil {
			doc = whole
		}
		return err
	})
	return doc, err
}

// version reads the manifest of a version doc lists and verifies it by doc.
func (x *Index) version(ctx context.Context, p *place, doc *v3trust.Document, version string) (v v3trust.Verified, err error) {
	defer x.guard(p, &err)
	i := slices.IndexFunc(doc.Versions, func(v v3trust.Version) bool { return v.Version == version })
	if i < 0 {
		// Link says that the doc lists no such version.
		return v3trust.Link(doc, version, nil)
	}
	ctx, done := x.bounded(ctx)
	defer done()
	sha := doc.Versions[i].ManifestSHA256
	err = x.held(ctx, p)(v3trust.ManifestFile(sha), sha, func(b []byte) (err error) {
		v, err = v3trust.Link(doc, version, b)
		return err
	})
	return v, err
}
