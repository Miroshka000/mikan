package v3index

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
)

// HostChain is what the host of addons v3 checks a version by before it starts it.
type HostChain struct {
	// URL is the address of the index of a source and Key the key pinned for it, as the documents write
	// one; both "" for the catalog and the registry, whose keys the host has.
	URL, Key string
	// Documents are those of the chain of the version's own place and, after them, those of the catalog
	// and the registry as far as they have a say on it: what they revoke, and whose the namespace is. Of an
	// addon that is gone from the root of its place there is no doc: the root says that it is revoked.
	Documents []Document
	// Err is why documents of the version's own place are missing. The others are there all the same: a
	// revocation in one of them holds.
	Err error
}

// Listing is an addon in the place it was installed from.
type Listing struct {
	Place
	Ref string
}

// HostChains are the chains of the addons of, in their order, as the panel goes by them now: by the indexes
// at hand, the ones the versions were approved by or newer, and no index is waited for. A doc the panel
// has not read yet is read from the disk, or else within ctx: a place that is slow or down holds up the chains
// of no other. What the catalog or the registry cannot tell of an addon of another place is left out.
// The error is of the table of the sources; that of one chain is its own (Err).
func (x *Index) HostChains(ctx context.Context, of []Listing) ([]HostChain, error) {
	places, err := x.places(ctx)
	if err != nil {
		return nil, err
	}
	chains := make([]HostChain, len(of))
	each(len(of), func(i int) { chains[i] = x.hostChain(ctx, places, of[i]) })
	return chains, nil
}

func (x *Index) hostChain(ctx context.Context, places []*place, l Listing) HostChain {
	var h HostChain
	p, err := placeAt(places, l.Place)
	if err == nil {
		h.Documents, err = x.own(ctx, p, l.Ref)
		if p.isSource() {
			h.URL, h.Key = p.root, p.keyText()
		}
	}
	h.Err = err
	switch l.Kind {
	case v3auth.SourceRegistry:
		h.Documents = append(h.Documents, x.saying(ctx, x.catalog, l.Ref)...)
	case v3auth.SourceThirdParty:
		h.Documents = append(h.Documents, x.saying(ctx, x.catalog, l.Ref)...)
		h.Documents = append(h.Documents, x.saying(ctx, x.registry, l.Ref)...)
	}
	return h
}

// own are the documents of p, the place ref was installed from: its root and freshness, and the docs of ref
// while the root lists it, that of the addon without its publisher's when only the latter was not read. The
// error is why some of them are missing.
func (x *Index) own(ctx context.Context, p *place, ref string) ([]Document, error) {
	x.recall(p)
	c := p.atHand()
	if c == nil {
		return nil, fmt.Errorf("%w: no index of the %s is at hand", ErrNotKept, p.Kind)
	}
	roots, err := x.bodies(c.roots(p))
	if err != nil {
		return nil, err
	}
	if _, listed := c.root.Entry(ref); !listed {
		return roots, nil
	}
	doc, missing := x.document(ctx, p, c, ref)
	docs, err := x.bodies(docsRead(doc, missing))
	return append(roots, docs...), errors.Join(missing, err)
}

// docsRead are the documents of doc, nil for one that was not read, as Index.document gave it with err: an
// error beside a doc is of its publisher's, and what the doc itself revokes holds without that.
func docsRead(doc *v3trust.Document, err error) []Document {
	if doc == nil {
		return nil
	}
	docs := docsOf(doc)
	if err != nil {
		return docs[:1]
	}
	return docs
}

// saying are the documents by which p, the catalog or the registry, has a say on ref of another place: its
// root and freshness, the docs of ref and of the addon that tells whose the namespace is. None when it
// has no index at hand. The host refuses a version it misses a doc for, as the panel does (Verdict).
func (x *Index) saying(ctx context.Context, p *place, ref string) []Document {
	x.recall(p)
	c := p.atHand()
	if c == nil {
		return nil
	}
	documents := c.roots(p)
	refs := []string{ref}
	if _, listed := c.root.Entry(ref); !listed {
		refs = nil
		if p.Kind == v3auth.SourceRegistry {
			// Any addon of the namespace tells whose it is; the doc of ref, where there is one, tells it itself.
			for _, e := range c.root.Namespace(namespaceOf(ref)) {
				refs = append(refs, e.Ref)
			}
		}
	}
	// The first that can be read whole is enough. One without its publisher's serves only when there is no other.
	var witness []Document
	for _, ref := range refs[:min(len(refs), pinTries)] {
		doc, missing := x.document(ctx, p, c, ref)
		if docs := docsRead(doc, missing); len(witness) == 0 || missing == nil {
			witness = docs
		}
		if missing == nil {
			break
		}
	}
	whole, err := x.bodies(slices.Concat(documents, witness))
	if err != nil {
		x.log.Warn("addons: the host is not told what an index of protocol 3 says", "place", p.record, "ref", ref, "err", err)
		return nil
	}
	return whole
}
