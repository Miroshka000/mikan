// Package v3trusttest makes what a catalog, the registry of community addons or a source
// publishes (spec §2.4), signed with test keys: the fixtures of testdata/addons-v3/chains and
// whatever the tests of the loader, the scanner and the install need at a time of their own. The
// same Release gives the same bytes every time.
package v3trusttest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
)

// madeKeys are the keys Key has made, by name: a test makes a release thousands of times.
var madeKeys sync.Map

// Key is the test key of a name: anybody can make it, and nothing outside of tests trusts it.
func Key(name string) ed25519.PrivateKey {
	if key, made := madeKeys.Load(name); made {
		return key.(ed25519.PrivateKey)
	}
	seed := sha256.Sum256([]byte("mikan addons v3 test key: " + name))
	key := ed25519.NewKeyFromSeed(seed[:])
	madeKeys.Store(name, key)
	return key
}

// Public is the public half of key.
func Public(key ed25519.PrivateKey) ed25519.PublicKey { return key.Public().(ed25519.PublicKey) }

// Fingerprint is the fingerprint of key.
func Fingerprint(key ed25519.PrivateKey) string { return addontrust.Fingerprint(Public(key)) }

// KeyText is key as a document writes it.
func KeyText(key ed25519.PrivateKey) string {
	der, _ := hex.DecodeString("302a300506032b6570032100") // a constant
	return "ed25519:" + base64.StdEncoding.EncodeToString(append(der, Public(key)...))
}

// Doc is a document before it is written out: a test may change any field of it (Release.Edit).
type Doc = map[string]any

// Release is what one origin publishes together.
type Release struct {
	Kind v3auth.SourceKind
	// SourceID is the source's, for Origin.
	SourceID int64
	// Key signs the root.
	Key     ed25519.PrivateKey
	Seq     int64
	Expires time.Time
	// Timestamp is the catalog's freshness; its zero value publishes none.
	Timestamp Timestamp
	// Publisher is the key of getmikan the panel pins, of the catalog alone.
	Publisher   ed25519.PrivateKey
	Addons      []Addon
	RevokedKeys []Revoked // What is a fingerprint
	RevokedRefs []Revoked // What is a ref
	// Edit changes a document before it is hashed and signed: kind is its name in trust.yaml, id
	// the ref of an addon's doc, <ref>@<version> of a manifest, the namespace of a publisher's
	// doc, <ns>@<i> of its rotation i, and "" of a root and its freshness.
	Edit func(kind, id string, doc Doc)
}

// Timestamp is the freshness of a catalog.
type Timestamp struct {
	Key     ed25519.PrivateKey
	Seq     int64 // when it was signed, unix seconds
	Expires time.Time
}

// Addon is an addon of a release.
type Addon struct {
	Ref string
	// IID is the catalog's; Tier is what the registry writes, community unless set.
	IID, Tier string
	// Keys are the publisher's keys, oldest first: each signs the rotation to the next, and the
	// last is the current one.
	Keys []ed25519.PrivateKey
	// Versions come oldest first; the last is the summary's.
	Versions []Version
	MinSafe  string
	Revoked  []Revoked // What is a version
}

// Version is a version of an addon.
type Version struct {
	Version string
	// Signer signs its manifest, the publisher's current key unless set.
	Signer ed25519.PrivateKey
	// Payment makes it a payment provider.
	Payment bool
}

// Revoked is a revocation of a key, a ref or a version.
type Revoked struct {
	What, Reason string
	At           time.Time
}

// rootContexts are the contexts the roots are signed in.
var rootContexts = map[v3auth.SourceKind]addontrust.Context{
	v3auth.SourceCatalog: addontrust.ContextCatalogIndex, v3auth.SourceRegistry: addontrust.ContextCommunityIndex,
	v3auth.SourceThirdParty: addontrust.ContextSourceIndex,
}

var rootNames = map[v3auth.SourceKind]string{
	v3auth.SourceCatalog: "catalog_index", v3auth.SourceRegistry: "community_index", v3auth.SourceThirdParty: "source_index",
}

// The files of a release besides those its documents name.
const (
	RootFile      = "index.v3.json"
	TimestampFile = "timestamp.v3.json"
)

// Origin is the release as the panel knows it: by the public halves of its keys.
func (r Release) Origin() v3trust.Origin {
	o := v3trust.Origin{Kind: r.Kind, SourceID: r.SourceID, Key: Public(r.Key)}
	if r.Publisher != nil {
		o.Publisher = Public(r.Publisher)
	}
	return o
}

// Files are the files of the release by name, each signed one with its .sig.
func (r Release) Files() map[string][]byte {
	files := map[string][]byte{}
	addons := make([]Doc, 0, len(r.Addons))
	for _, a := range r.Addons {
		addons = append(addons, r.addon(files, a))
	}
	root := Doc{"format": 3, "seq": r.Seq, "expires": Time(r.Expires), "addons": addons}
	switch r.Kind {
	case v3auth.SourceCatalog:
		root["timestamp_keys"] = []string{KeyText(r.freshnessKey())}
	case v3auth.SourceThirdParty:
		root["key"] = KeyText(r.Key)
	}
	addRevoked(root, "revoked_keys", "fp", r.RevokedKeys)
	addRevoked(root, "revoked_refs", "ref", r.RevokedRefs)
	body := r.write(rootNames[r.Kind], "", root)
	put(files, RootFile, body, rootContexts[r.Kind], r.Key)
	if r.Timestamp.Key != nil {
		stamp := Doc{"format": 3, "seq": r.Timestamp.Seq, "expires": Time(r.Timestamp.Expires), "index_seq": r.Seq, "index_sha256": SHA256(body)}
		put(files, TimestampFile, r.write("catalog_timestamp", "", stamp), addontrust.ContextCatalogTimestamp, r.Timestamp.Key)
	}
	return files
}

// freshnessKey is the key the root names for its timestamp: a root wants one, published or not.
func (r Release) freshnessKey() ed25519.PrivateKey {
	if r.Timestamp.Key != nil {
		return r.Timestamp.Key
	}
	return Key("catalog freshness")
}

// addon writes the files of an addon and gives its entry of the root.
func (r Release) addon(files map[string][]byte, a Addon) Doc {
	ns, name, _ := strings.Cut(a.Ref, "/")
	current := a.Keys[len(a.Keys)-1]
	publisher := Doc{"ns": ns, "key": KeyText(current)}
	if len(a.Keys) > 1 {
		file := "publisher." + ns + ".json"
		files[file] = r.write("publisher_doc", ns, r.publisher(a, ns))
		publisher["doc"], publisher["doc_sha256"] = file, SHA256(files[file])
	}
	versions := make([]Doc, 0, len(a.Versions))
	for _, v := range a.Versions {
		versions = append(versions, r.version(files, a, v))
	}
	doc := Doc{"format": 3, "ref": a.Ref, "publisher": publisher, "versions": versions}
	if a.MinSafe != "" {
		doc["min_safe_version"] = a.MinSafe
	}
	addRevoked(doc, "revoked", "version", a.Revoked)
	if r.Kind == v3auth.SourceRegistry {
		doc["repo"], doc["repo_id"], doc["owner_id"] = "github.com/"+a.Ref, 812345678, 91234567
	}
	file := "addon." + ns + "." + name + ".json"
	files[file] = r.write("addon_doc", a.Ref, doc)

	latest := a.Versions[len(a.Versions)-1].Version
	entry := Doc{"ref": a.Ref, "doc": file, "doc_sha256": SHA256(files[file]),
		"summary": Doc{"name": Doc{"ru": "Аддон " + name, "en": "Addon " + name}, "description": Doc{"en": "For the tests"}, "version": latest}}
	switch r.Kind {
	case v3auth.SourceCatalog:
		entry["iid"], entry["tier"] = a.IID, "official"
	case v3auth.SourceRegistry:
		entry["tier"] = "community"
		if a.Tier != "" {
			entry["tier"] = a.Tier
		}
	}
	return entry
}

// publisher is the doc of a's publisher with the rotations between its keys.
func (r Release) publisher(a Addon, ns string) Doc {
	rotations := make([]Doc, 0, len(a.Keys)-1)
	for i, old := range a.Keys[:len(a.Keys)-1] {
		body := r.write("publisher_rotate", fmt.Sprintf("%s@%d", ns, i), Doc{"format": 3, "ns": ns, "old_fp": Fingerprint(old),
			"new_key": KeyText(a.Keys[i+1]), "seq": i + 1, "at": Time(published.AddDate(0, i, 0))})
		rotations = append(rotations, Doc{"doc": base64.StdEncoding.EncodeToString(body), "sig": SigText(addontrust.ContextPublisherRotate, old, body)})
	}
	return Doc{"format": 3, "ns": ns, "key": KeyText(a.Keys[len(a.Keys)-1]), "rotations": rotations}
}

// version writes the manifest of a version and gives its line of the addon's doc.
func (r Release) version(files map[string][]byte, a Addon, v Version) Doc {
	signer := v.Signer
	if signer == nil {
		signer = a.Keys[len(a.Keys)-1]
	}
	m := Manifest(a.Ref, v.Version, signer)
	if v.Payment {
		m["contributes"] = Doc{"payment": Doc{"currencies": []string{"RUB"}, "api_hosts": []string{"api.pay.example"}, "checkout_hosts": []string{"pay.example"}}}
	}
	body := r.write("manifest", a.Ref+"@"+v.Version, m)
	sha := SHA256(body)
	put(files, v3trust.ManifestFile(sha), body, addontrust.ContextManifest, signer)
	return Doc{"version": v.Version, "manifest_sha256": sha, "manifest_sig": SigText(addontrust.ContextManifest, signer, body),
		"digest": Digest(a.Ref, v.Version), "published_at": Time(published),
		"source": Doc{"repo": "github.com/" + a.Ref, "commit": SHA256([]byte(a.Ref + v.Version))[:40]}}
}

// published is when the versions and the first rotation of every release are from, each next
// rotation a month later: the panel takes none from ahead of its clock, so a test's now is after.
var published = time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

// Manifest is a small manifest of ref signed by key: a container and nothing more.
func Manifest(ref, version string, key ed25519.PrivateKey) Doc {
	ns, name, _ := strings.Cut(ref, "/")
	return Doc{"manifest": 3, "ref": ref, "version": version, "name": Doc{"en": "Addon " + name}, "description": Doc{"en": "For the tests"},
		"publisher": Doc{"ns": ns, "key": KeyText(key)}, "engines": Doc{"addon-api": ">=3.0 <4"},
		"runtime": Doc{"type": "container", "image": "ghcr.io/" + ref, "digest": Digest(ref, version)}}
}

// Digest is the digest of the image of a version.
func Digest(ref, version string) string {
	return "sha256:" + SHA256([]byte("image of "+ref+" "+version))
}

// write is a document as a file, after Edit.
func (r Release) write(kind, id string, doc Doc) []byte {
	if r.Edit != nil {
		r.Edit(kind, id, doc)
	}
	return Write(doc)
}

// Write is doc as a file: its keys sorted, so one doc has one form. It panics on what JSON
// cannot hold.
func Write(doc Doc) []byte {
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		panic(err)
	}
	return append(b, '\n')
}

// put adds a file with the .sig next to it.
func put(files map[string][]byte, name string, body []byte, ctx addontrust.Context, key ed25519.PrivateKey) {
	files[name] = body
	files[name+v3trust.SignatureSuffix] = []byte(SigText(ctx, key, body) + "\n")
}

// madeSigs are the signatures SigText has made, by the hash of what goes into them: of a release
// a test changes one document in, the others are signed once. A fuzzer never asks for the same
// ones again, so past madeSigsMax they start over.
var (
	madeSigs      sync.Map
	madeSigsCount atomic.Int32
)

const madeSigsMax = 4096

// SigText is the signature of body in ctx by key, as a field of a document has it. It panics on
// a context that is none of the contract's.
func SigText(ctx addontrust.Context, key ed25519.PrivateKey, body []byte) string {
	h := sha256.New()
	h.Write(key)
	h.Write([]byte(ctx))
	h.Write(body)
	of := [sha256.Size]byte(h.Sum(nil))
	if sig, made := madeSigs.Load(of); made {
		return sig.(string)
	}
	sig, err := addontrust.Sign(ctx, key, body)
	if err != nil {
		panic(err)
	}
	if madeSigsCount.Add(1) > madeSigsMax {
		madeSigs.Clear()
		madeSigsCount.Store(0)
	}
	text := base64.StdEncoding.EncodeToString(sig)
	madeSigs.Store(of, text)
	return text
}

func addRevoked(doc Doc, field, what string, revoked []Revoked) {
	if len(revoked) == 0 {
		return
	}
	list := make([]Doc, len(revoked))
	for i, r := range revoked {
		at := r.At
		if at.IsZero() {
			at = published
		}
		list[i] = Doc{what: r.What, "reason": r.Reason, "at": Time(at)}
	}
	doc[field] = list
}

// Time is t as the documents write it.
func Time(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// SHA256 is the hex sha256 of b.
func SHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Index verifies the whole release at now as the panel's loader does and fails t if any of it is
// not taken: the root, the catalog's freshness when there is one, each addon's doc and its
// publisher's.
func (r Release) Index(t testing.TB, now time.Time) *v3trust.Index {
	t.Helper()
	files := r.Files()
	root, err := v3trust.VerifyRoot(r.Origin(), files[RootFile], files[RootFile+v3trust.SignatureSuffix], v3trust.Seen{}, now)
	if err != nil {
		t.Fatal(err)
	}
	x := &v3trust.Index{Root: root, Docs: map[string]*v3trust.Document{}}
	if r.Timestamp.Key != nil {
		x.Timestamp, err = v3trust.VerifyTimestamp(root, files[TimestampFile], files[TimestampFile+v3trust.SignatureSuffix], v3trust.Seen{}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range root.Entries {
		doc, err := v3trust.VerifyDocument(root, e.Ref, files[e.Doc])
		if err == nil && doc.PublisherDoc != "" {
			doc, err = v3trust.VerifyPublisher(doc, files[doc.PublisherDoc], now)
		}
		if err != nil {
			t.Fatal(err)
		}
		x.Docs[e.Ref] = doc
	}
	return x
}
