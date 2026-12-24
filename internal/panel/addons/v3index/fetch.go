package v3index

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/release"
)

// ErrAbsent: the place publishes no index of protocol 3, and the panel has never had one of it: the
// catalog before its first release of v3, a source of protocol 2.
var ErrAbsent = errors.New("v3index: no index of protocol 3")

// torn says whether err is how a release that changed between two requests looks: documents that do
// not go together, or a file that is not there. The chain is worth another try from its root then.
// Neither an older document nor a wrong time gets better by one.
func torn(err error) bool {
	var paused *pausedError
	if errors.As(err, &paused) || errors.Is(err, ErrAbsent) {
		return false
	}
	return errors.Is(err, addons.ErrSourceNotFound) || errors.Is(err, v3trust.ErrSignature) || errors.Is(err, v3trust.ErrHash) ||
		errors.Is(err, v3trust.ErrOtherRoot)
}

// get reads the documents of p. One that is not there is addons.ErrSourceNotFound: by a 404, and
// from a source also as hosts of files say it, by a 403 or a page of theirs in its place.
func (x *Index) get(p *place) release.Getter {
	return func(ctx context.Context, url string, limit int64) ([]byte, error) {
		b, status, err := x.net.SourceGet(ctx, url, limit)
		missing := status == http.StatusNotFound
		if p.isSource() {
			missing = missing || status == http.StatusForbidden || status == http.StatusGone || err == nil && addons.LooksLikePage(b)
		}
		if missing {
			return nil, fmt.Errorf("%w: %s", addons.ErrSourceNotFound, url)
		}
		return b, err
	}
}

// bounded is ctx for one read: it ends after readTimeout and with the panel.
func (x *Index) bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, x.readTimeout)
	stop := context.AfterFunc(x.life, cancel)
	return ctx, func() { stop(); cancel() }
}

// guard makes an error of a panic while the documents of p are read. They are a stranger's, and the
// panel reads the same ones again at each start: a mistake in a parser would keep it down.
func (x *Index) guard(p *place, err *error) {
	r := recover()
	if r == nil {
		return
	}
	x.log.Error("addons: a document of protocol 3 broke its reader", "url", p.root, "panic", r, "stack", string(debug.Stack()))
	*err = fmt.Errorf("%w: a document of %s broke its reader: %v", addons.ErrSourceBadAnswer, p.root, r)
}

// current is the chain of p: the one at hand while it is fresh, else read anew. A read that fails
// leaves the one at hand; the error is why there is none at all.
func (x *Index) current(ctx context.Context, p *place) (*chain, error) {
	x.recall(p)
	return p.cache.Get(ctx, x.now(), x.load(p))
}

// refresh reads the chain of p now and says how it went.
func (x *Index) refresh(ctx context.Context, p *place) error {
	x.recall(p)
	return p.cache.Refresh(ctx, x.now(), x.load(p))
}

// under runs read under the chain c of p, and when the documents it finds do not go with c, once
// more under a chain read anew from the root.
func (x *Index) under(ctx context.Context, p *place, c *chain, read func(*chain) error) error {
	err := read(c)
	if !torn(err) || x.refresh(ctx, p) != nil {
		return err
	}
	next := p.atHand()
	next.docs.retry()
	return read(next)
}

// load is one read of the chain of p with all that comes of it: what is kept, and what the row
// of a source says of it.
func (x *Index) load(p *place) func(context.Context) (*chain, error) {
	return func(ctx context.Context) (*chain, error) {
		c, err := x.readTwice(ctx, p)
		if x.life.Err() != nil {
			return nil, x.life.Err() // the panel stops: that is no fault of the place
		}
		if err == nil && !x.keep(p, c) {
			err = errOvertaken
		}
		var changed *addons.KeyChangedError
		switch {
		case errors.As(err, &changed):
			x.keepNewKey(p, changed.Key)
		case errors.Is(err, ErrAbsent):
			x.keepNewKey(p, "") // the index it was the key of is gone, and nothing was ever taken from there
		}
		if err != nil && !errors.Is(err, ErrAbsent) && p.record != "" { // of an address looked at once the admin is told (Probe)
			x.log.Warn("addons: an index of protocol 3 was not read", "url", p.root, "err", err)
		}
		if p.isSource() {
			// A read that took all its time leaves none for the row that is to say so.
			ctx, done := x.bounded(ctx)
			defer done()
			x.recordSource(ctx, p, c, err)
		}
		return c, err
	}
}

// readTwice reads the chain of p, and once more when what it finds looks torn.
func (x *Index) readTwice(ctx context.Context, p *place) (*chain, error) {
	ctx, done := x.bounded(ctx)
	defer done()
	c, err := x.readChain(ctx, p)
	if torn(err) {
		c, err = x.readChain(ctx, p)
	}
	return c, err
}

// readChain reads the root of p and, of the catalog, its freshness. Both are newer than those the
// panel has seen, or the very same.
func (x *Index) readChain(ctx context.Context, p *place) (read *chain, err error) {
	defer x.guard(p, &err)
	seen, now := p.recorded(), x.now()
	c := &chain{}
	err = release.FetchSigned(ctx, x.getRoot(p, seen), p.root, v3trust.SignatureSuffix, documentMax, func(b []byte, sig string) (err error) {
		if c.root, err = v3trust.VerifyRoot(p.origin, b, []byte(sig), seen.Root.seen(), now); err != nil {
			return otherSigner(p, b, []byte(sig), now, err)
		}
		c.kept.Root = signed(c.root.Seen(), sig)
		x.keepDocument(c.root.SHA256, b)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p.Kind == v3auth.SourceCatalog {
		if err := x.readTimestamp(ctx, p, c, seen, now); err != nil {
			return nil, err
		}
	}
	c.docs = newLibrary()
	if have := p.atHand(); have != nil && have.root.SHA256 == c.root.SHA256 {
		c.docs = have.docs
	}
	return c, nil
}

func (x *Index) readTimestamp(ctx context.Context, p *place, c *chain, seen record, now time.Time) error {
	return release.FetchSigned(ctx, x.get(p), p.beside(v3trust.TimestampFile), v3trust.SignatureSuffix, documentMax, func(b []byte, sig string) (err error) {
		if c.stamp, err = v3trust.VerifyTimestamp(c.root, b, []byte(sig), seen.Timestamp.seen(), now); err != nil {
			return err
		}
		kept := signed(c.stamp.Seen(), sig)
		c.kept.Timestamp = &kept
		x.keepDocument(c.stamp.SHA256, b)
		return nil
	})
}

// getRoot is get for the root of p: that one a place has never had is no fault of it.
func (x *Index) getRoot(p *place, seen record) release.Getter {
	get := x.get(p)
	// One it has had is known by the record, and when the disk has lost that, by a seq the build or
	// the database keeps and by the key pinned for the source.
	never := seen.Root.SHA256 == "" && p.origin.SeqFloor == 0 && p.row.KeyV3 == ""
	return func(ctx context.Context, url string, limit int64) ([]byte, error) {
		b, err := get(ctx, url, limit)
		if url == p.root && never && errors.Is(err, addons.ErrSourceNotFound) {
			err = fmt.Errorf("%w: %w", ErrAbsent, err)
		}
		return b, err
	}
}

// reader reads a document another one names by its sha256. verify is its check, that of the sha256 too.
type reader func(file, sha256 string, verify func(b []byte) error) error

// kept is the reader of the disk alone: ErrNotKept for a document it does not have or has spoilt.
func (x *Index) kept(file, sha256 string, verify func(b []byte) error) error {
	b, have := x.disk.document(sha256)
	if have {
		// Whatever else is wrong is the document's own.
		if err := verify(b); !errors.Is(err, v3trust.ErrHash) {
			return err
		}
	}
	return fmt.Errorf("%w: %s", ErrNotKept, file)
}

// held is the reader of the disk and, for what it does not have, of the files next to the root of p. What
// passes is kept.
func (x *Index) held(ctx context.Context, p *place) reader {
	return func(file, sha256 string, verify func(b []byte) error) error {
		if err := x.kept(file, sha256, verify); !errors.Is(err, ErrNotKept) {
			return err
		}
		b, err := x.get(p)(ctx, p.beside(file), documentMax)
		if err != nil {
			return err
		}
		if err := verify(b); err != nil {
			return err
		}
		x.keepDocument(sha256, b)
		return nil
	}
}

// signed is a signed document as the record keeps it, sig its .sig file.
func signed(seen v3trust.Seen, sig string) signedDocument {
	// Its check has let through nothing past the signature but these.
	return signedDocument{Key: seen.Key, Seq: seen.Seq, SHA256: seen.SHA256, Sig: strings.TrimRight(sig, " \t\r\n")}
}
