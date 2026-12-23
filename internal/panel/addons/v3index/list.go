package v3index

import (
	"context"
	"errors"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
)

// Entry is an addon a place offers, by the summary in its root: the docs of a whole list are not
// read for it.
type Entry struct {
	Place
	// Tier follows from the place alone.
	Tier addonauth.Tier
	Ref  string
	// IID is the iid of an official addon, "" for any other.
	IID string
	// Name and Description are the publisher's words of the latest version, Version, cleaned to
	// stand among the panel's own. They are plain text still.
	Name, Description manifest.Text
	Version           string
	// Doc is the addon's doc with its versions and publisher, nil while nobody has asked for it
	// (Snapshot, Lookup).
	Doc *v3trust.Document
	// Decision is what the indexes speak against an install of the latest version, as far as they are
	// at hand: the zero one for nothing.
	Decision v3trust.Decision
}

// The most characters of a summary the panel shows.
const (
	nameMax        = 120
	descriptionMax = 500
)

// Why an entry of a source is left out of the list, besides the codes of errors.yaml.
const (
	// skipUnchecked: the registry has the namespace, and whether to the same key is not known yet.
	skipUnchecked = "unchecked"
	skipTooMany   = "too_many"
)

// pinTries is how many docs of a namespace are tried for its key.
const pinTries = 3

// contestedMax is how many entries of a source in namespaces of the registry are looked at: each
// takes two docs to read.
const contestedMax = 16

// List is what the places offer now, the catalog first, then the registry and the sources by their
// id, with how fresh each index is. An index out of date is listed, with its state; nothing of it
// can be installed. The page waits for an index that has never been read a few seconds at most. The
// error is of the database, or that the caller left.
func (x *Index) List(ctx context.Context) ([]Entry, Freshness, error) {
	places, err := x.places(ctx)
	if err != nil {
		return nil, Freshness{}, err
	}
	wait, cancel := context.WithTimeout(ctx, x.pageWait)
	defer cancel()
	x.await(wait, places...)
	offered := make([][]Entry, len(places))
	each(len(places), func(i int) {
		switch c := places[i].atHand(); {
		case c == nil:
		case places[i].isSource():
			offered[i] = x.sourceState(wait, places[i]).Entries
		default:
			offered[i] = entries(places[i], c)
		}
	})
	if ctx.Err() != nil {
		return nil, Freshness{}, ctx.Err()
	}
	now := x.now()
	f, indexes := Freshness{Now: now}, []*v3trust.Index{}
	for _, p := range places {
		f.Places = append(f.Places, x.freshness(p, now))
		if c := p.atHand(); c != nil {
			indexes = append(indexes, c.index())
		}
	}
	var all []Entry
	for _, list := range offered {
		for _, e := range list {
			// The error is of what is not known, as of an addon whose doc nobody has read: what is known
			// counts.
			e.Decision, _ = v3trust.InstallVerdict(e.build(), now, indexes...)
			all = append(all, e)
		}
	}
	return all, f, nil
}

// build is the latest version as InstallVerdict judges it. The key that signed it is in its manifest,
// which a list does not read: the publisher's key now stands in for it.
func (e Entry) build() v3trust.Build {
	b := v3trust.Build{Kind: e.Kind, SourceID: e.SourceID, Ref: e.Ref, Version: e.Version}
	if e.Doc != nil {
		b.SignerFP = addontrust.Fingerprint(e.Doc.Key)
	}
	return b
}

// entries are the addons of a root of mikan's own, without those in a namespace that is no
// author's: whoever listed one there made a mistake, and the others are none the worse for it.
func entries(p *place, c *chain) []Entry {
	list := make([]Entry, 0, len(c.root.Entries))
	for _, e := range c.root.Entries {
		if v3trust.CheckNamespace(e.Ref, p.Kind) == nil {
			list = append(list, entry(p, e, c.docs.at(e.Ref)))
		}
	}
	return list
}

func entry(p *place, e v3trust.Entry, doc *v3trust.Document) Entry {
	return Entry{Place: p.Place, Tier: v3trust.TierOf(p.Kind), Ref: e.Ref, IID: e.IID, Version: e.Version, Doc: doc,
		Name: spec.CleanText(manifest.Text(e.Name), nameMax), Description: spec.CleanText(manifest.Text(e.Description), descriptionMax)}
}

// sourceEntries are the addons a source offers, addons.MaxSourceEntries of them at most, and those
// left out: in a namespace that is no author's, or that the registry has given to another key
// (§2.1). One whose namespace the registry has is offered once the keys have been compared.
func (x *Index) sourceEntries(ctx context.Context, p *place, c *chain) (offered []Entry, skipped []addons.SourceSkip) {
	contested := 0
	registry := x.registry.atHand()
	for _, e := range c.root.Entries {
		if len(offered) == addons.MaxSourceEntries || len(skipped) == addons.MaxSourceEntries {
			return offered, append(skipped, addons.SourceSkip{ID: e.Ref, Reason: skipTooMany})
		}
		reason := refusalCode(v3trust.CheckNamespace(e.Ref, p.Kind))
		if ns := namespaceOf(e.Ref); reason == "" && registry != nil && len(registry.root.Namespace(ns)) > 0 {
			if contested++; contested > contestedMax {
				reason = skipUnchecked
			} else {
				reason = refusalCode(x.checkPublisher(ctx, p, c, registry, e.Ref))
			}
		}
		if reason != "" {
			skipped = append(skipped, addons.SourceSkip{ID: e.Ref, Reason: reason})
			continue
		}
		offered = append(offered, entry(p, e, c.docs.at(e.Ref)))
	}
	return offered, skipped
}

// refusalCode is why an entry is left out, "" for no error: the code of a refusal, else that it
// could not be told.
func refusalCode(err error) string {
	var refused *spec.InstallError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &refused):
		return refused.Code
	}
	return skipUnchecked
}

// checkPublisher compares the publisher of ref, by the doc of the source, with the one the
// registry has given the namespace to. The doc of the source may lie; what it lists as the
// publisher's does not verify then, and Lookup checks the very key that signed a version.
func (x *Index) checkPublisher(ctx context.Context, p *place, c, registry *chain, ref string) error {
	doc, err := x.document(ctx, p, c, ref)
	if err != nil {
		return err
	}
	v := v3trust.Verified{Kind: v3auth.SourceThirdParty, SourceID: p.SourceID, Ref: ref, Signer: doc.Key, PublisherFP: addontrust.Fingerprint(doc.Key), Doc: doc}
	return x.checkPin(ctx, v, registry)
}

// checkPin holds a version of a source to the key the registry has given its namespace to, nil for
// a registry that has published nothing yet. A key the catalog revokes hands its place to no other, so
// the catalog counts as far as it is at hand; that it is Unread InstallVerdict says.
func (x *Index) checkPin(ctx context.Context, v v3trust.Verified, registry *chain) error {
	if registry == nil {
		return nil
	}
	// Any addon of the namespace tells its key. The first that can be read is enough, and when none
	// can, CheckPin says that it does not know.
	_ = x.under(ctx, x.registry, registry, func(at *chain) (err error) {
		registry = at
		listed := registry.root.Namespace(namespaceOf(v.Ref))
		for _, e := range listed[:min(len(listed), pinTries)] {
			if _, err = x.document(ctx, x.registry, registry, e.Ref); err == nil {
				return nil
			}
		}
		return err
	})
	var catalog *v3trust.Index
	if c := x.catalog.atHand(); c != nil {
		catalog = c.index()
	}
	return v3trust.CheckPin(v, registry.index(), catalog)
}
