package v3trust

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
)

// Verified is a version of an addon whose chain holds down to its manifest. It says who vouches
// for the version, not that it may be installed: what is revoked says InstallVerdict, and what the
// manifest asks the check of the panel (§4.5).
type Verified struct {
	// Kind is where it comes from, and SourceID the source an admin added, 0 for any other.
	Kind     v3auth.SourceKind
	SourceID int64
	// Tier follows from Kind alone (TierOf).
	Tier addonauth.Tier
	// IID is the iid the catalog names for an official addon, "" for any other.
	IID          string
	Ref, Version string
	// Signer is the key that signed the manifest, its own publisher.key, and PublisherFP the
	// fingerprint of it, which the admin sees and an installation begins with; nil and "" for an
	// unsigned one of local. The publisher of Doc may have another key by now (Document.Key): how
	// the two stand to an installation says VerifyRotation.
	Signer      ed25519.PublicKey
	PublisherFP string
	// Digest is the digest the host runs the version by: of its image, or for a process of the
	// admin's own the sha256 of its manifest (Р13).
	Digest         string
	ManifestSHA256 string
	Manifest       *manifest.Manifest
	// Body and Sig are the manifest's bytes and the 64 bytes of its signature, nil without one:
	// what addon_manifests keeps.
	Body, Sig []byte
	// Source is where the version was built from: by the doc that lists it, else by its author.
	Source *manifest.Source
	// RepoID and OwnerID are GitHub's numbers of the author's repository and of its owner, by the
	// registry's doc: of any other origin, or a doc that does not say, 0.
	RepoID, OwnerID int64
	// Doc is the doc that lists it, nil for local.
	Doc *Document
}

// Build is the version as InstallVerdict judges it.
func (v Verified) Build() Build {
	return Build{Kind: v.Kind, SourceID: v.SourceID, Ref: v.Ref, Version: v.Version, SignerFP: v.PublisherFP}
}

// ManifestFile is the file of a manifest next to the root, by its hex sha256.
func ManifestFile(sha256 string) string {
	return strings.ReplaceAll(kindManifest.file, "<sha256>", sha256)
}

// Link checks the manifest of version by the doc that lists it (§2.4): body is the manifest's
// bytes, which the doc holds by their sha256 and with the signature of their author. The author
// is the key the manifest names itself: the publisher's current key, or a former one that signed
// its own rotation, as a version stays what it was when the key changes (§2.6). An official addon
// wants the key the build pins, or one it rotated to by a chain no key of which the catalog
// revoked: the catalog alone does not tell the author's key (В2). The manifest must be of the
// doc's ref, version and digest, and a payment provider comes from the catalog alone.
//
// Refused is whatever another key signed (publisher_mismatch), a signature that does not hold
// (manifest_signature) and a manifest at odds with its doc (manifest_invalid) or its tier
// (tier_denied).
func Link(doc *Document, version string, body []byte) (Verified, error) {
	i := slices.IndexFunc(doc.Versions, func(v Version) bool { return v.Version == version })
	if i < 0 {
		return Verified{}, fmt.Errorf("%w: %s of %s", ErrNotListed, version, doc.Entry.Ref)
	}
	listed := doc.Versions[i]
	sha := hexSHA256(body)
	if sha != listed.ManifestSHA256 {
		return Verified{}, kindManifest.fault(ErrHash, "sha256 %s, the doc has %s for %s", sha, listed.ManifestSHA256, version)
	}
	m, err := parseManifest(body)
	if err != nil {
		return Verified{}, err
	}
	signer, sig, err := checkAuthor(m, body, []byte(listed.sig))
	if err != nil {
		return Verified{}, err
	}
	if err := doc.checkSigner(signer); err != nil {
		return Verified{}, err
	}
	if err := checkListed(m, doc.Entry.Ref, listed); err != nil {
		return Verified{}, err
	}
	o := doc.Root.Origin
	if err := checkPayment(m, o.Kind); err != nil {
		return Verified{}, err
	}
	v := Verified{Kind: o.Kind, SourceID: o.SourceID, Tier: TierOf(o.Kind), IID: doc.Entry.IID, Ref: m.Ref, Version: m.Version,
		Signer: signer, PublisherFP: addontrust.Fingerprint(signer), Digest: listed.Digest, ManifestSHA256: sha, Manifest: m,
		Body: body, Sig: sig, Source: listed.Source, RepoID: doc.RepoID, OwnerID: doc.OwnerID, Doc: doc}
	if v.Source == nil {
		v.Source = m.Source
	}
	return v, nil
}

// LinkLocal checks a manifest the admin uploads himself (§2.5, Р32): body is its bytes and sig
// its .sig file, empty without one. Only local/<name> goes unsigned, and a signed one is checked
// as anybody's, by the key it names and in a namespace that is not reserved.
func LinkLocal(body, sig []byte) (Verified, error) {
	m, err := parseManifest(body)
	if err != nil {
		return Verified{}, err
	}
	if err := checkPayment(m, v3auth.SourceLocal); err != nil {
		return Verified{}, err
	}
	sha := hexSHA256(body)
	v := Verified{Kind: v3auth.SourceLocal, Tier: TierOf(v3auth.SourceLocal), Ref: m.Ref, Version: m.Version, Digest: buildDigest(m, sha),
		ManifestSHA256: sha, Manifest: m, Body: body, Source: m.Source}
	if m.Publisher == nil && len(sig) == 0 {
		return v, nil // Parse has let no other than local/<name> through
	}
	v.Signer, v.Sig, err = checkAuthor(m, body, sig)
	if err != nil {
		return Verified{}, err
	}
	if err := CheckNamespace(m.Ref, v3auth.SourceLocal); err != nil {
		return Verified{}, err
	}
	v.PublisherFP = addontrust.Fingerprint(v.Signer)
	return v, nil
}

// parseManifest reads a manifest and gives its refusal the code of the install's answer.
func parseManifest(body []byte) (*manifest.Manifest, error) {
	m, err := manifest.Parse(body)
	var e *manifest.Error
	if errors.As(err, &e) {
		return nil, spec.ParseRefusal(e)
	}
	return m, err
}

// checkAuthor checks the author's signature of a manifest, sig as a .sig file or a doc's field
// has it, by the key the manifest names, and gives the key and the signature's 64 bytes.
func checkAuthor(m *manifest.Manifest, body, sig []byte) (ed25519.PublicKey, []byte, error) {
	if m.Publisher == nil {
		return nil, nil, refuse(manifest.CodeSignature, "", "a signature beside a manifest that names no publisher.key")
	}
	key := keyOf(m.Publisher.Key)
	raw, err := addontrust.ParseSigFile(sig)
	if err == nil {
		err = addontrust.Verify(kindManifest.context, key, body, raw)
	}
	if err != nil {
		return nil, nil, refuse(manifest.CodeSignature, "", "%v", err)
	}
	return key, raw, nil
}

// checkSigner wants signer among the keys of doc's publisher (Link).
func (d *Document) checkSigner(signer ed25519.PublicKey) error {
	if d.Root.Origin.Kind == v3auth.SourceCatalog {
		return d.checkOfficialSigner(signer)
	}
	if d.Key.Equal(signer) {
		return nil
	}
	_, err := d.rotationOf(signer)
	return err
}

// checkOfficialSigner wants signer to be the key of getmikan the build pins, or one after it.
func (d *Document) checkOfficialSigner(signer ed25519.PublicKey) error {
	if pinned := d.Root.Origin.Publisher; len(pinned) > 0 && pinned.Equal(signer) {
		return nil
	}
	fps, err := d.officialKeys(revokedBy([]*Index{{Root: d.Root}}))
	if err != nil {
		return err
	}
	if fp := addontrust.Fingerprint(signer); !slices.Contains(fps, fp) {
		return refuse(spec.CodePublisherMismatch, "", "%s is not the key of getmikan this build pins, nor one after it", fp)
	}
	return nil
}

// checkListed holds a manifest to the line of the doc that lists it.
func checkListed(m *manifest.Manifest, ref string, listed Version) error {
	switch {
	case m.Ref != ref:
		return refuse(manifest.CodeInvalid, "/ref", "it is of %s, the doc of %s lists it", m.Ref, ref)
	case m.Version != listed.Version:
		return refuse(manifest.CodeInvalid, "/version", "it is of %s, the doc lists it as %s", m.Version, listed.Version)
	case m.Runtime.Type == manifest.RuntimeExternal:
		return refuse(manifest.CodeInvalid, "/runtime/type", "a process of the admin's own is not listed anywhere")
	case buildDigest(m, listed.ManifestSHA256) != listed.Digest:
		return refuse(manifest.CodeInvalid, "/runtime/digest", "the doc has %s for it", listed.Digest)
	}
	return nil
}

// checkPayment: a payment provider is official or nothing (§2.5), wherever it would come from.
func checkPayment(m *manifest.Manifest, origin v3auth.SourceKind) error {
	if m.Contributes.Payment == nil || origin == v3auth.SourceCatalog {
		return nil
	}
	return refuse(spec.CodeTierDenied, "contributes.payment", "payment providers come from the catalog alone")
}

// buildDigest is the digest of what the host runs: the image, the module, or for a process of
// the admin's own, which has neither, the manifest itself (Р13).
func buildDigest(m *manifest.Manifest, manifestSHA256 string) string {
	switch m.Runtime.Type {
	case manifest.RuntimeContainer:
		return m.Runtime.Digest
	case manifest.RuntimeWASM:
		return m.Runtime.Module
	}
	return "sha256:" + manifestSHA256
}

// CheckPin refuses a version of a source in a namespace the registry has given to another key
// (§2.1, В7) with publisher_mismatch. The key that signed the version must be the registry's for
// the namespace, a former one of its chain, or one the registry's key rotated to by the source's
// chain. A key on that way that the registry, the catalog or the source itself revokes is
// publisher_revoked: whoever took it signs a rotation to his own and lists it where the registry
// does not look.
//
// registry is the registry's index with the doc of an addon of the namespace (Root.Namespace) and
// of its publisher; nil when it has published none yet, and then nothing is pinned. While it is
// Unread, whose the namespace is cannot be told: catalog_stale. catalog is the catalog's, nil for
// none. A root of either that is out of date pins and revokes as well: it takes nothing from an
// installed addon. Whether the signer itself is revoked, and that the catalog is Unread, says
// InstallVerdict.
func CheckPin(v Verified, registry, catalog *Index) error {
	if v.Kind != v3auth.SourceThirdParty || registry.origin() == nil {
		return nil
	}
	if registry.Root == nil {
		return registry.CheckFresh(time.Time{})
	}
	ns := namespaceOf(v.Ref)
	entries := registry.Root.Namespace(ns)
	if len(entries) == 0 {
		return nil
	}
	for _, e := range entries {
		if pinned := registry.doc(e.Ref); pinned != nil {
			own := &Index{Root: v.Doc.Root}
			return checkPinned(v, pinned, revokedBy(ruling(v.Build(), []*Index{registry, catalog, own})))
		}
	}
	return kindAddonDoc.fault(ErrIncomplete, "the registry lists %s, and no doc of its addons has been given", ns)
}

func checkPinned(v Verified, pinned *Document, revoked func(fp string) bool) error {
	if pinned.Key.Equal(v.Signer) {
		return nil
	}
	_, former := pinned.rotationOf(v.Signer)
	if former == nil {
		return nil
	}
	// The source may know of a rotation the registry has not taken yet.
	later, ahead := v.Doc.successors(pinned.Key, revoked)
	switch {
	case ahead == nil && slices.Contains(later, v.PublisherFP):
		return nil
	case refusedWith(ahead, CodePublisherRevoked), errors.Is(ahead, ErrIncomplete):
		return ahead
	case errors.Is(former, ErrIncomplete):
		return former
	}
	return refuse(spec.CodePublisherMismatch, "", "the registry gives %s to %s, and %s signed this version",
		namespaceOf(v.Ref), addontrust.Fingerprint(pinned.Key), v.PublisherFP)
}

// Namespace are the entries of the root in the namespace ns, in the root's order.
func (r *Root) Namespace(ns string) []Entry {
	var entries []Entry
	for _, e := range r.Entries {
		if namespaceOf(e.Ref) == ns {
			entries = append(entries, e)
		}
	}
	return entries
}
