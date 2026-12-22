package v3trust

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// ErrNotListed: the root has no such addon, or the addon's doc no such version. That an addon
// installed from the root is gone from it, and so revoked, says Verdict.
var ErrNotListed = errors.New("v3trust: not listed")

// Document is the verified doc of an addon (§2.4): its versions and what is revoked of it. It is
// read by many at once and never changes.
type Document struct {
	Root  *Root
	Entry Entry
	// Key is the publisher's key now.
	Key ed25519.PublicKey
	// PublisherDoc is the file of the publisher's doc next to the root and PublisherSHA256 its hex
	// sha256, both "" for a key that never changed. VerifyPublisher reads it; until then a check
	// that needs the publisher's former keys is ErrIncomplete.
	PublisherDoc, PublisherSHA256 string
	Versions                      []Version
	// MinSafeVersion is the oldest version that may run, "" for any.
	MinSafeVersion string
	// Revoked are the versions the doc revokes.
	Revoked map[string]Revocation
	// Repo, RepoID and OwnerID are the author's repository on GitHub, of the registry's docs alone.
	Repo            string
	RepoID, OwnerID int64

	rotations []rotation
	whole     bool // the publisher's doc is read, or there is none
}

// Version is a version a doc lists.
type Version struct {
	Version string
	// ManifestSHA256 is the hex sha256 of its manifest, which names the manifest's file
	// (ManifestFile).
	ManifestSHA256 string
	// Digest is the digest of its image.
	Digest      string
	PublishedAt time.Time
	// Source is where it was built from, nil when the doc does not say.
	Source *manifest.Source

	sig string // manifest_sig
}

// VerifyDocument reads the doc of ref from b, its bytes: the entry of ref in root holds it by its
// sha256. A ref root has no entry of is ErrNotListed, and one in a reserved namespace is refused
// with ns_reserved (§2.1).
func VerifyDocument(root *Root, ref string, b []byte) (*Document, error) {
	k := kindAddonDoc
	entry, ok := root.Entry(ref)
	if !ok {
		return nil, fmt.Errorf("%w: %s in root %d of the %s", ErrNotListed, ref, root.Seq, root.Origin.Kind)
	}
	if err := CheckNamespace(ref, root.Origin.Kind); err != nil {
		return nil, err
	}
	if sha := hexSHA256(b); sha != entry.DocSHA256 {
		return nil, k.fault(ErrHash, "sha256 %s, the root has %s for %s", sha, entry.DocSHA256, ref)
	}
	var form addonForm
	if err := k.decode(b, &form); err != nil {
		return nil, err
	}
	if err := k.malformed(form.check(entry, root.Origin.Kind)); err != nil {
		return nil, err
	}
	return form.document(root, entry), nil
}

// document is the form check has passed as the panel keeps it.
func (f addonForm) document(root *Root, entry Entry) *Document {
	d := &Document{Root: root, Entry: entry, Key: keyOf(f.Publisher.Key), PublisherDoc: orEmpty(f.Publisher.Doc),
		PublisherSHA256: orEmpty(f.Publisher.DocSHA256), Versions: make([]Version, len(f.Versions)), MinSafeVersion: orEmpty(f.MinSafe),
		Revoked: map[string]Revocation{}, Repo: orEmpty(f.Repo), whole: f.Publisher.Doc == nil}
	if f.RepoID != nil {
		d.RepoID = *f.RepoID
	}
	if f.OwnerID != nil {
		d.OwnerID = *f.OwnerID
	}
	for i, v := range f.Versions {
		d.Versions[i] = Version{Version: v.Version, ManifestSHA256: v.ManifestSHA256, Digest: v.Digest,
			PublishedAt: timeOf(v.PublishedAt), Source: v.Source.source(), sig: v.ManifestSig}
	}
	for _, r := range f.Revoked {
		addRevocation(d.Revoked, r.Version, r.Reason, r.At)
	}
	return d
}

// rotation is a change of a publisher's key (§2.6): the key with the fingerprint oldFP signed
// body, the document that names the next key.
type rotation struct {
	oldFP     string
	next      ed25519.PublicKey
	body, sig []byte
}

// VerifyPublisher reads the doc of doc's publisher from b, its bytes, and gives doc with the
// publisher's keys: the doc of the addon holds it by its sha256. Its rotations go from the first
// key to the one the addon's doc names, each signed by the key before it, with a growing seq and
// no key twice. Of the first key the chain has the fingerprint alone, so its own signature is
// checked once somebody brings the key (VerifyRotation, Link).
//
// The author makes the rotations, and what is wrong with them is his: doc goes on as it is when they
// are refused, and stays among the docs of its index (Index.Docs).
func VerifyPublisher(doc *Document, b []byte, now time.Time) (*Document, error) {
	k := kindPublisherDoc
	if sha := hexSHA256(b); sha != doc.PublisherSHA256 {
		return nil, k.fault(ErrHash, "sha256 %s, the doc of %s has %q", sha, doc.Entry.Ref, doc.PublisherSHA256)
	}
	var form publisherForm
	if err := k.decode(b, &form); err != nil {
		return nil, err
	}
	if err := k.malformed(form.check(doc)); err != nil {
		return nil, err
	}
	rotations, err := readRotations(form.Rotations, namespaceOf(doc.Entry.Ref), now)
	if err != nil {
		return nil, err
	}
	if n := len(rotations); n > 0 && !rotations[n-1].next.Equal(doc.Key) {
		return nil, k.fault(ErrMalformed, "the last rotation leads to another key than the doc's")
	}
	known := *doc
	known.rotations, known.whole = rotations, true
	return &known, nil
}

// readRotations reads a chain of rotations of the publisher ns, oldest first.
func readRotations(forms []rotationForm, ns string, now time.Time) ([]rotation, error) {
	k := kindPublisherRotate
	rotations := make([]rotation, 0, len(forms))
	met := map[string]bool{} // keys of the chain, by fingerprint
	var seq int64
	for i, f := range forms {
		r, doc, err := readRotation(f, now)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			met[r.oldFP] = true
		}
		nextFP := addontrust.Fingerprint(r.next)
		switch {
		case doc.NS != ns:
			return nil, k.fault(ErrMalformed, "rotation %d is of %s, not of %s", i, doc.NS, ns)
		case doc.Seq <= seq:
			return nil, k.fault(ErrMalformed, "rotation %d has seq %d after %d", i, doc.Seq, seq)
		case i > 0 && r.oldFP != addontrust.Fingerprint(rotations[i-1].next):
			return nil, k.fault(ErrMalformed, "rotation %d goes from %s, which is not the key before it", i, r.oldFP)
		case met[nextFP]:
			return nil, k.fault(ErrMalformed, "rotation %d goes back to %s", i, nextFP)
		case i > 0:
			if err := addontrust.Verify(k.context, rotations[i-1].next, r.body, r.sig); err != nil {
				return nil, k.fault(ErrSignature, "rotation %d: %v", i, err)
			}
		}
		met[nextFP], seq = true, doc.Seq
		rotations = append(rotations, r)
	}
	return rotations, nil
}

// readRotation reads one rotation of a publisher's doc, without its signature.
func readRotation(f rotationForm, now time.Time) (rotation, rotateForm, error) {
	k := kindPublisherRotate
	var doc rotateForm
	body, err := decodeBase64(f.Doc)
	if err != nil {
		return rotation{}, doc, k.fault(ErrMalformed, "%v", err)
	}
	sig, err := addontrust.ParseSig(f.Sig)
	if err != nil {
		return rotation{}, doc, k.fault(ErrSignature, "%v", err)
	}
	if err := k.decode(body, &doc); err != nil {
		return rotation{}, doc, err
	}
	if err := k.malformed(doc.check()); err != nil {
		return rotation{}, doc, err
	}
	if err := k.checkNotAhead(timeOf(doc.At), now); err != nil {
		return rotation{}, doc, err
	}
	return rotation{oldFP: doc.OldFP, next: keyOf(doc.NewKey), body: body, sig: sig}, doc, nil
}
