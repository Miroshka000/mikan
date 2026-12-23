package v3auth

import (
	"crypto/sha256"
	"encoding/base32"
	"regexp"
	"slices"
	"strings"
)

// An iid keeps the host's grammar of ids, [a-z0-9][a-z0-9-]{0,31} (§2.2). When the name of
// the ref is taken it gives way to a suffix of base32 characters of sha256(ref|publisher_fp):
// name[:31-k]-<k characters>, k from minIIDSuffix up while the name keeps a character of its
// own.
const (
	maxIIDLength = 32
	minIIDSuffix = 4
	maxIIDSuffix = maxIIDLength - 2
)

// officialNS is the namespace of the official addons: the catalog's alone (§2.1).
const officialNS = "getmikan"

// officialIIDs are the ids the official addons of v1 and v2 ran under (§2.2): payments
// addon:<id> and the addresses of providers' webhooks carry them, so only the catalog's
// getmikan/* takes them as an iid.
var officialIIDs = []string{"telegram", "cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"}

// pathIIDs are what the admin's API has in the place of an iid (GET /api/v1/addon-installs/builds):
// the card of an installation of that name could not be asked for.
var pathIIDs = []string{"builds"}

// The grammar of a ref (§2.1): a publisher's namespace, like a name of GitHub, and the name.
var (
	refNamespace = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}$`)
	refName      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
)

// lowerBase32 is the alphabet of the suffix: base32 without padding in lower case, which the
// host's grammar takes.
var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// IIDCandidates are the iids an installation of the pair (ref, publisherFP) from source may
// take, in the order it takes them (§2.2): its name, unless only the catalog's getmikan/* takes
// that name or the API has it for its own, then the name with a suffix of the pair growing from 4 characters to 30. Another
// key of the same ref is another pair with suffixes of its own (T9). Which of them is free the
// installation's transaction decides. false: ref is no <namespace>/<name> of §2.1.
func IIDCandidates(ref, publisherFP string, source SourceKind) ([]string, bool) {
	name, ok := nameOfRef(ref)
	if !ok {
		return nil, false
	}
	sum := sha256.Sum256([]byte(ref + "|" + publisherFP))
	suffix := lowerBase32.EncodeToString(sum[:])
	candidates := make([]string, 0, maxIIDSuffix-minIIDSuffix+2)
	if !ReservedIID(ref, source, name) && !slices.Contains(pathIIDs, name) {
		candidates = append(candidates, name)
	}
	for k := minIIDSuffix; k <= maxIIDSuffix; k++ {
		candidates = append(candidates, name[:min(len(name), maxIIDLength-1-k)]+"-"+suffix[:k])
	}
	return candidates, true
}

// ReservedIID: iid is a name only the catalog's getmikan/* takes, and an installation of ref
// from source is not one of them. The namespace alone does not make one: getmikan/* comes from
// the catalog alone (§2.1), so the name of one from anywhere else is no official addon's.
func ReservedIID(ref string, source SourceKind, iid string) bool {
	return slices.Contains(officialIIDs, iid) && !OfficialRef(ref, source)
}

// OfficialRef: an installation of ref from source is an official addon's, getmikan/* of the
// catalog (§2.1, §2.4).
func OfficialRef(ref string, source SourceKind) bool {
	return OfficialNamespace(ref) && source == SourceCatalog
}

// OfficialNamespace: ref is of getmikan, which only the catalog has (§2.1).
func OfficialNamespace(ref string) bool {
	ns, _, _ := strings.Cut(ref, "/")
	return ns == officialNS
}

// nameOfRef is the name of <namespace>/<name>.
func nameOfRef(ref string) (string, bool) {
	ns, name, ok := strings.Cut(ref, "/")
	if !ok || !refNamespace.MatchString(ns) || !refName.MatchString(name) {
		return "", false
	}
	return name, true
}
