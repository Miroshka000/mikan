package v3trust

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
)

// Root is a verified root of the catalog or the registry, or the index of a source: the addons it
// lists and what it revokes. It is read by many at once and never changes.
type Root struct {
	Origin Origin
	Seq    int64
	// SHA256 is the hex sha256 of its bytes.
	SHA256  string
	Expires time.Time
	Entries []Entry
	// RevokedKeys are the keys of publishers it revokes, by fingerprint, and RevokedRefs whole
	// addons, by ref. What they hold for says Verdict.
	RevokedKeys, RevokedRefs map[string]Revocation

	byRef map[string]int
	// freshness are the keys of the catalog that may sign its timestamp.
	freshness []ed25519.PublicKey
}

// Entry is an addon a root lists.
type Entry struct {
	Ref string
	// IID is the iid of an official addon, "" for any other.
	IID string
	// Doc is the file of the addon's doc next to the root, and DocSHA256 its hex sha256.
	Doc, DocSHA256 string
	// Name, Description and Version are the latest version's, for a list of addons.
	Name, Description map[string]string
	Version           string

	// verified: the registry built it from sources (phase 4).
	verified bool
}

// Revocation is why and when a root or a doc revoked something. It holds as long as it is listed,
// whatever At says.
type Revocation struct {
	Reason string
	At     time.Time
}

// rootKinds are the kinds of documents roots are, by origin.
var rootKinds = map[v3auth.SourceKind]kind{
	v3auth.SourceCatalog: kindCatalogIndex, v3auth.SourceRegistry: kindCommunityIndex, v3auth.SourceThirdParty: kindSourceIndex,
}

func (o Origin) kind() kind { return rootKinds[o.Kind] }

// Document is the name of the root of o in trust.yaml, such as catalog_index.
func (o Origin) Document() string { return o.kind().name }

// VerifyRoot reads the root of o from b, its bytes, and sig, the .sig file next to it (§2.3,
// §2.4). It is refused unless o.Key signed it as this very kind of document, it is no older than
// seen nor below o.SeqFloor, and it ends no further ahead than its kind may. A root past its end
// is still a root: what it lists can be shown, and whether it is in force says Index.CheckFresh.
func VerifyRoot(o Origin, b, sig []byte, seen Seen, now time.Time) (*Root, error) {
	k, known := rootKinds[o.Kind]
	if !known {
		return nil, fmt.Errorf("v3trust: %q has no root", o.Kind)
	}
	signer, err := k.verify(b, sig, o.Key)
	if err != nil {
		return nil, err
	}
	var form rootForm
	if err := k.decode(b, &form); err != nil {
		return nil, err
	}
	if err := k.malformed(firstFlaw(form.check(o.Kind), form.checkOwnKey(o.Key))); err != nil {
		return nil, err
	}
	root := form.root(o, hexSHA256(b))
	if root.Seq < o.SeqFloor {
		return nil, k.fault(ErrRolledBack, "seq %d, and %d is the lowest this panel takes", root.Seq, o.SeqFloor)
	}
	if err := seen.check(k, signer, root.Seq, root.SHA256); err != nil {
		return nil, err
	}
	if err := k.checkTerm(root.Expires, now); err != nil {
		return nil, err
	}
	return root, nil
}

// SourceKey is the key the index of a source, b, names as the one it is signed with, nil when it
// names none: a panel that has the address of the source alone verifies the index by it and shows
// the admin its fingerprint. Nothing vouches for the key but the source itself: it is pinned when
// the admin adds the source, and another one later is taken by his word alone.
func SourceKey(b []byte) (ed25519.PublicKey, error) {
	k := kindSourceIndex
	var form rootForm
	if err := k.decode(b, &form); err != nil {
		return nil, err
	}
	if err := k.malformed(form.check(v3auth.SourceThirdParty)); err != nil {
		return nil, err
	}
	if form.Key == nil {
		return nil, nil
	}
	return keyOf(*form.Key), nil
}

// Seen is what the panel remembers of the root, for the next one to be no older.
func (r *Root) Seen() Seen {
	return Seen{Key: addontrust.Fingerprint(r.Origin.Key), Seq: r.Seq, SHA256: r.SHA256}
}

// Entry is the entry of ref.
func (r *Root) Entry(ref string) (Entry, bool) {
	i, ok := r.byRef[ref]
	if !ok {
		return Entry{}, false
	}
	return r.Entries[i], true
}

// root is the form check has passed as the panel keeps it.
func (f rootForm) root(o Origin, sha string) *Root {
	r := &Root{Origin: o, Seq: f.Seq, SHA256: sha, Expires: timeOf(f.Expires), Entries: make([]Entry, len(f.Addons)),
		byRef: make(map[string]int, len(f.Addons)), RevokedKeys: map[string]Revocation{}, RevokedRefs: map[string]Revocation{}}
	for _, key := range f.TimestampKeys {
		r.freshness = append(r.freshness, keyOf(key))
	}
	for i, e := range f.Addons {
		r.byRef[e.Ref] = i
		r.Entries[i] = Entry{Ref: e.Ref, IID: orEmpty(e.IID), Doc: e.Doc, DocSHA256: e.DocSHA256, Name: e.Summary.Name,
			Description: e.Summary.Description, Version: e.Summary.Version, verified: orEmpty(e.Tier) == tierVerified}
	}
	for _, k := range f.RevokedKeys {
		addRevocation(r.RevokedKeys, k.FP, k.Reason, k.At)
	}
	for _, a := range f.RevokedRefs {
		addRevocation(r.RevokedRefs, a.Ref, a.Reason, a.At)
	}
	return r
}

// addRevocation keeps the first revocation of what: a second one of the same takes nothing back.
func addRevocation(to map[string]Revocation, what, reason, at string) {
	if _, has := to[what]; !has {
		to[what] = Revocation{Reason: reason, At: timeOf(at)}
	}
}

func hexSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
