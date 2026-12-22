package v3trust

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
)

// VerifyRotation follows doc's publisher from the key from to its key now (§2.6) and gives the
// fingerprints of from and of each key after it, the current one last: each signed the change to
// the next, and none that did is revoked at now by indexes (Verdict's). A key that is no key of
// the publisher is refused with publisher_mismatch: its owner has not signed the change, so to
// an installation of that key this is another publisher (T9). A revoked key on the way is
// publisher_revoked. The index doc is of must be among indexes and in force: a document out of
// date changes no key.
//
// from is a key the panel itself has taken before, never one a document alone tells of: what the
// chain says of a key before from is what that key says itself, and whoever holds the registry's
// key could put his own in front. The installation's own key is one: its publisher_fp moves to
// the last of the fingerprints. Which versions it takes says ChainFPs.
func VerifyRotation(doc *Document, from ed25519.PublicKey, now time.Time, indexes ...*Index) ([]string, error) {
	if err := checkOwnIndex(doc, now, indexes); err != nil {
		return nil, err
	}
	speak := inForce(doc.build(), now, indexes)
	return doc.successors(from, func(fp string) bool {
		return slices.ContainsFunc(speak, func(x *Index) bool { _, revoked := x.Root.RevokedKeys[fp]; return revoked })
	})
}

// ChainFPs are the fingerprints by which an installation takes the version v (v3auth.Approval):
// installed, the fingerprint it belongs to (addon_installs.publisher_fp), and v's signer are both
// among them, as the older of the two led to the newer by the chain of v's publisher. A signer
// after installed is an update. One before it is a rollback to a version from before a rotation
// (§2.6), and it is taken only when the panel has approved a manifest of the ref by that key
// before: held are the keys of those manifests (publisher.key of addon_manifests), which also
// give the key of installed when the chain has its fingerprint alone. Whatever else signed v is
// another publisher's to this installation: publisher_mismatch.
func ChainFPs(v Verified, installed string, held []ed25519.PublicKey, now time.Time, indexes ...*Index) ([]string, error) {
	if v.PublisherFP == installed {
		return []string{installed}, nil
	}
	mismatch := refuse(spec.CodePublisherMismatch, "", "%q signed the version, the installation belongs to %q", v.PublisherFP, installed)
	if v.Doc == nil {
		return nil, mismatch
	}
	heldKey := func(fp string) ed25519.PublicKey {
		i := slices.IndexFunc(held, func(key ed25519.PublicKey) bool {
			return len(key) == ed25519.PublicKeySize && addontrust.Fingerprint(key) == fp
		})
		if i < 0 {
			return nil
		}
		return held[i]
	}
	older, newer := v.Doc.KeyOf(installed), v.PublisherFP
	if older == nil {
		older = heldKey(installed)
	}
	if key := heldKey(v.PublisherFP); key != nil && v.Doc.isBefore(v.PublisherFP, installed) {
		older, newer = key, installed
	}
	if older == nil {
		return nil, mismatch
	}
	fps, err := VerifyRotation(v.Doc, older, now, indexes...)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(fps, newer) {
		return nil, mismatch
	}
	return fps, nil
}

// isBefore says whether the chain has the key of the fingerprint a before that of b.
func (d *Document) isBefore(a, b string) bool {
	at := func(fp string) int {
		return slices.IndexFunc(d.rotations, func(r rotation) bool { return r.oldFP == fp })
	}
	i, j := at(a), at(b)
	return i >= 0 && (j < 0 || i < j)
}

// build is any build of the doc's addon, as far as whose documents have a say on it goes.
func (d *Document) build() Build {
	return Build{Kind: d.Root.Origin.Kind, SourceID: d.Root.Origin.SourceID, Ref: d.Entry.Ref}
}

// checkOwnIndex wants the index doc is of among indexes and in force at now.
func checkOwnIndex(doc *Document, now time.Time, indexes []*Index) error {
	own := slices.IndexFunc(indexes, func(x *Index) bool {
		return x != nil && x.Root != nil && x.Root.SHA256 == doc.Root.SHA256 && x.Root.Origin.owns(doc.build())
	})
	if own < 0 {
		return doc.Root.Origin.kind().fault(ErrIncomplete, "the index of %s has not been given", doc.Entry.Ref)
	}
	return indexes[own].CheckFresh(now)
}

// successors are the fingerprints of key and of the keys after it, the publisher's current one
// last: each rotation between them is signed by the key before it, which revoked does not name.
func (d *Document) successors(key ed25519.PublicKey, revoked func(fp string) bool) ([]string, error) {
	if len(key) != ed25519.PublicKeySize {
		return nil, refuse(spec.CodePublisherMismatch, "", "no key to start from")
	}
	fps := []string{addontrust.Fingerprint(key)}
	if d.Key.Equal(key) {
		return fps, nil
	}
	first, err := d.rotationOf(key)
	if err != nil {
		return nil, err
	}
	for _, r := range d.rotations[first:] {
		if revoked(r.oldFP) {
			return nil, refuse(CodePublisherRevoked, "", "%s is revoked and hands its place to no key", r.oldFP)
		}
		fps = append(fps, addontrust.Fingerprint(r.next))
	}
	return fps, nil
}

// rotationOf is the place in the chain of the rotation key signed: key is a former key of the
// publisher. VerifyPublisher has checked every signature by the keys the chain itself names, so
// what is left here is the first one's, by the key the caller brings.
func (d *Document) rotationOf(key ed25519.PublicKey) (int, error) {
	if !d.whole {
		return 0, kindPublisherDoc.fault(ErrIncomplete, "%s of %s has not been read", d.PublisherDoc, d.Entry.Ref)
	}
	fp := addontrust.Fingerprint(key)
	i := slices.IndexFunc(d.rotations, func(r rotation) bool { return r.oldFP == fp })
	if i < 0 {
		return 0, refuse(spec.CodePublisherMismatch, "", "%s is no key of the publisher of %s", fp, d.Entry.Ref)
	}
	r := d.rotations[i]
	if err := addontrust.Verify(kindPublisherRotate.context, key, r.body, r.sig); err != nil {
		return 0, refuse(spec.CodePublisherMismatch, "", "%s has not signed its rotation: %v", fp, err)
	}
	return i, nil
}

// KeyOf is the publisher's key with the fingerprint fp, of those the chain names: the current one
// and each a rotation led to. nil for any other: of the first key the chain has the fingerprint
// alone, and its owner's manifests have the key.
func (d *Document) KeyOf(fp string) ed25519.PublicKey {
	if addontrust.Fingerprint(d.Key) == fp {
		return d.Key
	}
	for _, r := range d.rotations {
		if addontrust.Fingerprint(r.next) == fp {
			return r.next
		}
	}
	return nil
}

// decodeBase64 reads the base64 of a document's field, which has one form: Go's decoder skips
// line breaks.
func decodeBase64(s string) ([]byte, error) {
	if len(s) > rotationDocMax || strings.ContainsAny(s, "\r\n") {
		return nil, errors.New("want the base64 of 4 KiB at most, on one line")
	}
	return base64.StdEncoding.Strict().DecodeString(s)
}
