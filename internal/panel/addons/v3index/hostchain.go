package v3index

import (
	"context"
	"fmt"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
)

// HostChain is what the host of addons v3 checks a version by before it starts it.
type HostChain struct {
	// URL is the address of the index of a source and Key the key pinned for it, as the documents write
	// one; both "" for the catalog and the registry, whose keys the host has.
	URL, Key string
	// Documents are those of the chain of the version's own place and, after them, those of the catalog
	// and the registry as far as they have a say on it: what they revoke, and whose the namespace is.
	Documents []Document
}

// HostChain is the chain of ref in one place, as the panel goes by it now: by the indexes at hand, the ones
// the version was approved by or newer, and no index is waited for. A doc the panel has not read yet is
// read within ctx. What the catalog or the registry cannot tell is left out; the error is of the place
// itself.
func (x *Index) HostChain(ctx context.Context, at Place, ref string) (HostChain, error) {
	places, err := x.places(ctx)
	if err != nil {
		return HostChain{}, err
	}
	p, err := placeAt(places, at)
	if err != nil {
		return HostChain{}, err
	}
	x.recall(p)
	c := p.atHand()
	if c == nil {
		return HostChain{}, fmt.Errorf("%w: no index of the %s is at hand", ErrNotKept, at.Kind)
	}
	if _, listed := c.root.Entry(ref); !listed {
		return HostChain{}, fmt.Errorf("%w: %s", v3trust.ErrNotListed, ref)
	}
	doc, err := x.document(ctx, p, c, ref)
	if err != nil {
		return HostChain{}, err
	}
	var h HostChain
	if p.isSource() {
		h.URL, h.Key = p.root, p.keyText()
	}
	if h.Documents, err = x.bodies(append(c.roots(p), docsOf(doc)...)); err != nil {
		return HostChain{}, err
	}
	for _, other := range []*place{x.catalog, x.registry} {
		if other != p && (other == x.catalog || p.isSource()) {
			h.Documents = append(h.Documents, x.saying(ctx, other, ref)...)
		}
	}
	return h, nil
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
	for _, ref := range refs[:min(len(refs), pinTries)] {
		if doc, err := x.document(ctx, p, c, ref); err == nil {
			documents = append(documents, docsOf(doc)...)
			break
		}
	}
	whole, err := x.bodies(documents)
	if err != nil {
		x.log.Warn("addons: the host is not told what an index of protocol 3 says", "place", p.record, "ref", ref, "err", err)
		return nil
	}
	return whole
}
