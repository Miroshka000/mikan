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
	"mikan/internal/panel/addons/v3auth"
)

// Installed is an installation by the keys it has belonged to: whose rotations carry it along.
type Installed struct {
	// FP is the fingerprint of the key it belongs to now (addon_installs.publisher_fp).
	FP string
	// Key is the publisher.key of the manifest it runs by. The documents have the first key of a
	// chain by its fingerprint alone, and the signature under its rotation is checked by the key
	// itself. One whose fingerprint is not FP, or none, is no help and no harm.
	Key ed25519.PublicKey
	// Former are the fingerprints this very installation belonged to before, each kept as a rotation
	// moved it along: those VerifyRotation gives before the last. That the panel has held a manifest
	// of the ref by some key makes that key none of them: it may have been another installation, of
	// another publisher with the same name for his addon (T9).
	Former []string
}

// key is the key inst belongs to: as the chain of d has it, else as its own manifest does. nil when
// neither has it.
func (inst Installed) key(d *Document) ed25519.PublicKey {
	if key := d.KeyOf(inst.FP); key != nil {
		return key
	}
	if len(inst.Key) == ed25519.PublicKeySize && addontrust.Fingerprint(inst.Key) == inst.FP {
		return inst.Key
	}
	return nil
}

// VerifyRotation follows doc's publisher from the key inst belongs to, to his key now (§2.6) and
// gives the fingerprints of the two and of each key between them, the current one last: each signed
// the change to the next, and none that did is revoked by indexes. A key that is no key of the
// publisher is refused with publisher_mismatch: its owner has not signed the change, so to an
// installation of that key this is another publisher (T9). A revoked key on the way is
// publisher_revoked, whether the root that revokes it is in force or out of date (InstallVerdict).
//
// An official addon is getmikan's by definition, and which key getmikan signs with is the word of
// the build (§2.4). So an installation from the catalog goes over to the key the build pins, and on
// by the rotations of that one, from whatever key it belongs to: a release of mikan replaces a key
// that is lost or stolen, when no signature of it can be had or trusted.
//
// The index doc is of must be among indexes, and each of them that has a say on the addon in force
// (catalog_stale): the one that has not come, out of date or Unread, may be what revokes a key, and
// an installation that has moved on does not come back. Until then it stays with the key it has. The
// fingerprints move it to the last of them, and make the others its Former.
func VerifyRotation(doc *Document, inst Installed, now time.Time, indexes ...*Index) ([]string, error) {
	b, speak := doc.build(), ruling(doc.build(), indexes)
	ofDoc := func(x *Index) bool { return x.Root != nil && x.Root.SHA256 == doc.Root.SHA256 && x.Root.Origin.owns(b) }
	if !slices.ContainsFunc(speak, ofDoc) {
		return nil, doc.Root.Origin.kind().fault(ErrIncomplete, "the index of %s has not been given", doc.Entry.Ref)
	}
	fps, err := doc.follow(inst, revokedBy(speak))
	if err != nil {
		return nil, err
	}
	if err := checkInForce(b, speak, now); err != nil {
		return nil, err
	}
	return fps, nil
}

// ChainFPs are the fingerprints by which inst takes the version v (v3auth.Approval): inst.FP and v's
// signer are both among them, as the older of the two led to the newer by the chain of v's
// publisher (VerifyRotation). A signer after inst.FP is an update. One before it is a rollback to a
// version from before a rotation (§2.6), and it is taken only when inst belonged to that very key
// (Installed.Former). What the chain says of a key before inst.FP is what that key says itself: its
// owner signs that the author of another addon of the same name comes after him, or whoever holds the
// registry's key puts his own in front. Of an official addon Link has held the signer to the keys
// the build vouches for, and each of them is getmikan's. Whatever else signed v is another
// publisher's to this installation: publisher_mismatch.
func ChainFPs(v Verified, inst Installed, now time.Time, indexes ...*Index) ([]string, error) {
	if v.PublisherFP == inst.FP {
		return []string{inst.FP}, nil
	}
	mismatch := refuse(spec.CodePublisherMismatch, "", "%q signed the version, the installation belongs to %q", v.PublisherFP, inst.FP)
	if v.Doc == nil {
		return nil, mismatch
	}
	older, newer := inst, v.PublisherFP
	former := v.Kind == v3auth.SourceCatalog || slices.Contains(inst.Former, v.PublisherFP)
	if former && v.Doc.isBefore(v.PublisherFP, inst.FP) {
		older, newer = Installed{FP: v.PublisherFP, Key: v.Signer}, inst.FP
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

// isBefore says whether a and b are fingerprints of two keys of the chain, a's the earlier.
func (d *Document) isBefore(a, b string) bool {
	at := func(fp string) int {
		return slices.IndexFunc(d.rotations, func(r rotation) bool { return r.oldFP == fp })
	}
	i, j := at(a), at(b)
	return i >= 0 && (i < j || j < 0 && addontrust.Fingerprint(d.Key) == b)
}

// build is any build of the doc's addon, as far as whose documents have a say on it goes.
func (d *Document) build() Build {
	return Build{Kind: d.Root.Origin.Kind, SourceID: d.Root.Origin.SourceID, Ref: d.Entry.Ref}
}

// follow are the fingerprints from the key inst belongs to, to the publisher's current one: by the
// word of the build for an official addon, else by the rotations alone.
func (d *Document) follow(inst Installed, revoked func(fp string) bool) ([]string, error) {
	if d.Root.Origin.Kind != v3auth.SourceCatalog {
		return d.successors(inst.key(d), revoked)
	}
	fps, err := d.officialKeys(revoked)
	if err != nil {
		return nil, err
	}
	if i := slices.Index(fps, inst.FP); i >= 0 {
		return fps[i:], nil
	}
	return append([]string{inst.FP}, fps...), nil
}

// officialKeys are the fingerprints of the keys of getmikan the build vouches for: the one it pins
// and those after it by the chain, the current one last.
func (d *Document) officialKeys(revoked func(fp string) bool) ([]string, error) {
	pinned := d.Root.Origin.Publisher
	if len(pinned) == 0 {
		return nil, refuse(spec.CodePublisherMismatch, "", "this build of mikan pins no key of getmikan yet")
	}
	return d.successors(pinned, revoked)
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
