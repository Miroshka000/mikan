package v3trust

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

// VerifyRotation follows doc's publisher from the key from to its key now (§2.6) and gives the
// fingerprints of from and of each key after it, the current one last: each signed the change to
// the next, and none that did is revoked at now by indexes (Verdict's). A key that is no key of
// the publisher is refused with publisher_mismatch: its owner has not signed the change, so to
// an installation of that key this is another publisher (T9). A revoked key on the way is
// publisher_revoked. The index doc is of must be among indexes and in force: a document out of
// date changes no key.
//
// from is a key the panel itself has taken before, never one a document tells: for an update,
// and for moving publisher_fp to the current key, the installation's own (Document.KeyOf, or the
// publisher.key of its manifest); for a rollback to a version a former key signed, that key, once
// a manifest of the ref signed by it has been approved on this panel, and then the installation's
// key must be among the fingerprints. The chain says of a key before from no more than that key
// says itself: whoever holds the registry's key could put his own in front.
func VerifyRotation(doc *Document, from ed25519.PublicKey, now time.Time, indexes ...*Index) ([]string, error) {
	if err := checkOwnIndex(doc, now, indexes); err != nil {
		return nil, err
	}
	speak := inForce(doc.build(), now, indexes)
	return doc.successors(from, func(fp string) bool {
		return slices.ContainsFunc(speak, func(x *Index) bool { _, revoked := x.Root.RevokedKeys[fp]; return revoked })
	})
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
		return nil, refuse(CodePublisherMismatch, "", "no key to start from")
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
		return 0, refuse(CodePublisherMismatch, "", "%s is no key of the publisher of %s", fp, d.Entry.Ref)
	}
	r := d.rotations[i]
	if err := addontrust.Verify(kindPublisherRotate.context, key, r.body, r.sig); err != nil {
		return 0, refuse(CodePublisherMismatch, "", "%s has not signed its rotation: %v", fp, err)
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
