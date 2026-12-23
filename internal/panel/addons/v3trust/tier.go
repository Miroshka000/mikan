package v3trust

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/release"
)

// Origin is where a chain of trust comes from (§2.4) and the keys it hangs on.
type Origin struct {
	// Kind is the catalog, the registry or a source the admin added.
	Kind v3auth.SourceKind
	// SourceID is the source, 0 for the other two.
	SourceID int64
	// Key signs the root.
	Key ed25519.PublicKey
	// SeqFloor is the lowest seq of a root the panel takes, whatever it has seen: the build's for
	// the catalog (release.CatalogSeqFloor), and for a source the one its row keeps besides the
	// files of the data directory (addon_sources.seq). 0 for the registry.
	SeqFloor int64
	// Publisher is the key of getmikan the build pins (§2.4): it, or a key it rotated to, signs
	// the manifests of the catalog. nil: the build pins none, and no version of the catalog
	// verifies. The other origins tell their authors' keys themselves and have none.
	Publisher ed25519.PublicKey
}

// Catalog is the official catalog by the keys of the build and the root it knows.
func Catalog() Origin {
	return Origin{Kind: v3auth.SourceCatalog, Key: release.MustKey(release.CatalogKey), SeqFloor: release.CatalogSeqFloor,
		Publisher: pinnedPublisher(release.GetmikanKey)}
}

// Registry is the registry of community addons by the key of the build.
func Registry() Origin {
	return Origin{Kind: v3auth.SourceRegistry, Key: release.MustKey(release.CommunityKey)}
}

// Source is a source the admin added, by the key pinned then.
func Source(id int64, key ed25519.PublicKey) Origin {
	return Origin{Kind: v3auth.SourceThirdParty, SourceID: id, Key: key}
}

// KeyText is key as the documents, the pinned key of a source and want.json of the host write one:
// ed25519: and the base64 of its SubjectPublicKeyInfo. ParsePublisherKey of addontrust reads it.
func KeyText(key ed25519.PublicKey) string {
	der, err := x509.MarshalPKIXPublicKey(key)
	if err != nil {
		panic(err) // of an Ed25519 key it never fails
	}
	return "ed25519:" + base64.StdEncoding.EncodeToString(der)
}

// pinnedPublisher reads a publisher's key of the build, nil for the empty one. It panics on a bad
// one, as release.MustKey does.
func pinnedPublisher(key string) ed25519.PublicKey {
	if key == "" {
		return nil
	}
	pub, err := addontrust.ParsePublisherKey(key)
	if err != nil {
		panic(err)
	}
	return pub
}

// TierOf is the tier of an addon by where it came from, never by what a document says of it
// (§2.5, Р5). An entry the registry calls verified is community until phase 4 opens the tier.
func TierOf(origin v3auth.SourceKind) addonauth.Tier {
	switch origin {
	case v3auth.SourceCatalog:
		return addonauth.TierOfficial
	case v3auth.SourceLocal:
		return addonauth.TierLocal
	}
	return addonauth.TierCommunity
}

// CheckNamespace refuses a ref in a reserved namespace with ns_reserved, but the catalog's own. A
// root of the registry or a source may list one, and its other addons are none the worse: a list
// of addons leaves such an entry out, and VerifyDocument refuses it.
func CheckNamespace(ref string, origin v3auth.SourceKind) error {
	ns := namespaceOf(ref)
	if !spec.ReservedNamespace(ns, spec.Tier(TierOf(origin)), true) {
		return nil
	}
	return refuse(spec.CodeNSReserved, ns, "%s is no author's namespace", ns)
}

func namespaceOf(ref string) string {
	ns, _, _ := strings.Cut(ref, "/")
	return ns
}
