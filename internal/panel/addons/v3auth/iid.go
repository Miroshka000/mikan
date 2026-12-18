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
// addon:<id> and the addresses of providers' webhooks carry them, so only getmikan/* takes
// them as an iid.
var officialIIDs = []string{"telegram", "cardlink", "cryptobot", "platega", "rollypay", "tribute", "yookassa"}

// The grammar of a ref (§2.1): a publisher's namespace, like a name of GitHub, and the name.
var (
	refNamespace = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,38}$`)
	refName      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,31}$`)
)

// lowerBase32 is the alphabet of the suffix: base32 without padding in lower case, which the
// host's grammar takes.
var lowerBase32 = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

// IIDCandidates are the iids an installation of the pair (ref, publisherFP) may take, in the
// order it takes them (§2.2): its name, unless only getmikan/* takes that name, then the name
// with a suffix of the pair growing from 4 characters to 30. Another key of the same ref is
// another pair with suffixes of its own (T9). Which of them is free the installation's
// transaction decides. false: ref is no <namespace>/<name> of §2.1.
func IIDCandidates(ref, publisherFP string) ([]string, bool) {
	name, ok := nameOfRef(ref)
	if !ok {
		return nil, false
	}
	sum := sha256.Sum256([]byte(ref + "|" + publisherFP))
	suffix := lowerBase32.EncodeToString(sum[:])
	candidates := make([]string, 0, maxIIDSuffix-minIIDSuffix+2)
	if !ReservedIID(ref, name) {
		candidates = append(candidates, name)
	}
	for k := minIIDSuffix; k <= maxIIDSuffix; k++ {
		candidates = append(candidates, name[:min(len(name), maxIIDLength-1-k)]+"-"+suffix[:k])
	}
	return candidates, true
}

// ReservedIID: iid is a name only getmikan/* takes, and ref is not of getmikan.
func ReservedIID(ref, iid string) bool {
	ns, _, _ := strings.Cut(ref, "/")
	return ns != officialNS && slices.Contains(officialIIDs, iid)
}

// nameOfRef is the name of <namespace>/<name>.
func nameOfRef(ref string) (string, bool) {
	ns, name, ok := strings.Cut(ref, "/")
	if !ok || !refNamespace.MatchString(ns) || !refName.MatchString(name) {
		return "", false
	}
	return name, true
}
