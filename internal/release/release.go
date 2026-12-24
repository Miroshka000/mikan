// Package release is the manifest every mikan release publishes next to its files: the
// version, the image digest in GitHub Packages, the installer checksums and what changed.
// The panel and the installer trust a manifest only with a valid signature from one of the
// release keys, whose public halves are ReleaseKeys.
package release

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ReleaseKeys are the public halves of the release keys a build trusts (raw Ed25519, base64):
// a manifest or the release index signed by any of them is the project's. Only the second
// release key is left, and it signs every release and the index. The first, which mikan
// 0.5.1.0 and older trust alone, is out: it also lay in the CI secrets of the marketplace's
// repositories, so whoever could read those could sign a release with it. A spare key is
// trusted ahead with one more line in each list of these keys (here, installer/src/release.rs
// and install.sh), well before the releases move to it, so that no panel or installer is left
// behind. The private half lives only in the RELEASE_SIGNING_KEY secret of the GitHub
// environment "release" and with the maintainer.
var ReleaseKeys = []string{
	"J4DbLqhnFdx8ncEiF4BQOW1aucukNCCgMhcZ18pCWFw=",
}

// CatalogKey and CommunityKey are the public halves of the keys of the marketplace's signed
// documents: the official catalog (getmikan/marketplace) and the registry of community addons
// (getmikan/marketplace-community). They sign in a context of their own (SignIn), and neither
// signs a release.
const (
	CatalogKey   = "Z4QfL07dI/IRReSe6Gr76UcxxPoy4i2GiClBv8RcNuo="
	CommunityKey = "BKCw8Uf/qo3xSrYL+jwWyEThn/PXxHh0FiJvLDowmdc="
)

// CatalogSeqFloor is the lowest seq of a root of the catalog of protocol 3 this build takes: that
// of the root the catalog had when the build was made. The panel keeps the newest root it has
// seen, and a new server has seen none: without the floor it would take an old root, signed all
// the same, with what has been revoked since. Each release of mikan raises it; it goes down only
// with a new CatalogKey, whose roots count anew. 0 until the catalog publishes its first root.
const CatalogSeqFloor = 0

// GetmikanKey is the public key of the publisher getmikan, which signs the manifests of the
// official addons of protocol 3 beside the catalog's own signature, in the form a manifest writes
// publisher.key (ed25519: and the base64 of its SubjectPublicKeyInfo): whoever takes the
// catalog's key lists no addon getmikan did not sign. It is the whole key and not a fingerprint:
// a later key takes its place by a rotation this one signs, which only the key itself can check.
// With an empty one no official addon of protocol 3 verifies (internal/panel/addons/v3trust).
const GetmikanKey = "ed25519:MCowBQYDK2VwAyEAC4KR8qc8Eo90f+gIXv+eAoTP6l2Ou+SQpNCCjdg48Es="

// TrustedKeys are ReleaseKeys decoded.
func TrustedKeys() []ed25519.PublicKey {
	out := make([]ed25519.PublicKey, 0, len(ReleaseKeys))
	for _, k := range ReleaseKeys {
		pub, err := Key(k)
		if err != nil {
			panic(err) // a constant of the build
		}
		out = append(out, pub)
	}
	return out
}

// MustKey is a public key of the build decoded; it panics on a bad one.
func MustKey(b64 string) ed25519.PublicKey {
	pub, err := Key(b64)
	if err != nil {
		panic(err)
	}
	return pub
}

// KeyFingerprint names the release keys a build trusts: the first 16 hex digits of the SHA-256
// of ReleaseKeys, one per line. The support desk compares it with the official one; a build
// that trusts another key, or one more, is not mikan's own.
func KeyFingerprint() string {
	sum := sha256.Sum256([]byte(strings.Join(ReleaseKeys, "\n")))
	return hex.EncodeToString(sum[:8])
}

// Repo is where releases are published.
const Repo = "Miroshka000/mikan"

// InstallCommand installs mikan from the latest release; run on the server.
const InstallCommand = "curl -fsSL https://github.com/" + Repo + "/releases/latest/download/install.sh | sudo bash"

// NodeJoinCommand installs a node of a panel of version (a release's, without the "v"). The
// installer asks for the join key the panel issued, so the key, which holds the node's
// private key, stays out of the process list and the shell's history. It is the installer
// of the panel's own release: the latest stable one may be older than a beta panel and need
// the key in the command. A development build gets the latest release's.
func NodeJoinCommand(version string) string {
	if !Valid(version) {
		return InstallCommand + " -s -- --join"
	}
	return "curl -fsSL https://github.com/" + Repo + "/releases/download/v" + version + "/install.sh | sudo bash -s -- --release " + version + " --join"
}

// SubCommand gives the wizard the bootstrap for the panel's release, including a beta.
// The wizard appends the relay domain after validating it as a DNS name.
func SubCommand(version, upstream, path string) string {
	version = strings.TrimPrefix(version, "v")
	if !Valid(version) || upstream == "" || path == "" {
		return ""
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	return "curl -fsSL https://github.com/" + Repo + "/releases/download/v" + version + "/install.sh | sudo bash -s -- --sub" +
		" --release " + quote(version) + " --upstream " + quote(upstream) + " --path " + quote(path)
}

// LatestURL is the manifest of the newest release; its signature is LatestURL + ".sig".
const LatestURL = "https://github.com/" + Repo + "/releases/latest/download/manifest.json"

type Manifest struct {
	Version      string            `json:"version"`
	MinInstaller string            `json:"min_installer,omitempty"`
	Published    time.Time         `json:"published"`
	Image        string            `json:"image" doc:"Образ в GitHub Packages, например ghcr.io/miroshka000/mikan"`
	Digest       string            `json:"digest" doc:"sha256 multi-arch образа"`
	Installer    map[string]Asset  `json:"installer" doc:"Установщик по архитектуре: x86_64, aarch64"`
	Notes        map[string]string `json:"notes" doc:"Что изменилось, markdown по языкам: en, ru"`
}

type Asset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// Ref is the image pinned to the released digest.
func (m Manifest) Ref() string { return m.Image + "@" + m.Digest }

var (
	ErrSignature = errors.New("release: bad signature")
	versionRe    = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:\.(\d+))?(?:-([0-9A-Za-z.-]+))?$`)
	digestRe     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	sha256Re     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Key decodes a raw Ed25519 public key in base64.
func Key(b64 string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errors.New("release: bad public key")
	}
	return raw, nil
}

// Sign returns the base64 signature of data.
func Sign(data []byte, key ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(key, data))
}

// Parse checks the signature over the manifest's exact bytes, by any of keys, then decodes and
// checks it.
func Parse(data []byte, sig string, keys ...ed25519.PublicKey) (Manifest, error) {
	var m Manifest
	if err := VerifyAny(data, sig, keys...); err != nil {
		return m, err
	}
	// Unknown fields are ignored: the signature already vouches for every byte, and a
	// manifest that gains a field must still be read by the panels already out there.
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("release: manifest: %w", err)
	}
	if versionParts(m.Version) == nil {
		return m, fmt.Errorf("release: version %q", m.Version)
	}
	if m.MinInstaller != "" && versionParts(m.MinInstaller) == nil {
		return m, fmt.Errorf("release: minimum installer version %q", m.MinInstaller)
	}
	if Newer(m.MinInstaller, m.Version) {
		return m, errors.New("release: minimum installer is newer than the release")
	}
	if !digestRe.MatchString(m.Digest) || !validImage(m.Image) {
		return m, fmt.Errorf("release: image %s@%s", m.Image, m.Digest)
	}
	for arch, a := range m.Installer {
		if !sha256Re.MatchString(a.SHA256) || !strings.HasPrefix(a.URL, "https://") {
			return m, fmt.Errorf("release: installer for %s", arch)
		}
	}
	return m, nil
}

// imagePrefix is the project's own namespace on GitHub Packages, the only place a release
// image comes from: ghcr.io/<owner of Repo in lowercase>/.
var imagePrefix = "ghcr.io/" + strings.ToLower(strings.SplitN(Repo, "/", 2)[0]) + "/"

// validImage checks the image as the installer does (installer/src/release.rs): the value
// goes into the host's .env and compose file, so it holds an image name's characters only.
func validImage(image string) bool {
	name, ok := strings.CutPrefix(image, imagePrefix)
	return ok && name != "" && !strings.Contains(name, "..") &&
		strings.Trim(name, "abcdefghijklmnopqrstuvwxyz0123456789._/-") == ""
}

// MaxVersionLen is the longest version a request names: real ones are a dozen characters,
// and what a node writes to its host's disk stays small.
const MaxVersionLen = 64

// Valid says whether v is a release version (1.2.3 or 1.2.3.4, a pre-release after a
// hyphen allowed): not "dev", not a tag with a "v", not an address.
func Valid(v string) bool { return len(v) <= MaxVersionLen && versionParts(v) != nil }

// AtLeast says whether version a is b or later. A version that is not a release is never.
func AtLeast(a, b string) bool { return Valid(a) && Valid(b) && !Newer(b, a) }

// FirstV3 is the lowest version whose panel and host run the addons of protocol 3 alone, a pre-release
// of it too: an update that crosses it moves those of protocols 1 and 2 (installer/src/transition.rs).
// It is a version and no switch of the build: what makes the move is in releases before it as well, and
// none of those is to begin it.
const FirstV3 = "3.0.0-0"

// IsV3 says whether version is a release from FirstV3 on. A version that is not a release is not.
func IsV3(version string) bool { return AtLeast(version, FirstV3) }

// Newer says whether version a is later than b. A pre-release (1.2.3-rc.1) comes before
// its release; "dev" and other unparsable versions are older than everything.
func Newer(a, b string) bool {
	return compare(a, b) > 0
}

func compare(a, b string) int {
	pa, pb := versionParts(a), versionParts(b)
	switch {
	case pa == nil && pb == nil:
		return 0
	case pa == nil:
		return -1
	case pb == nil:
		return 1
	}
	for i := 1; i <= 4; i++ {
		x, _ := strconv.ParseUint(pa[i], 10, 64)
		y, _ := strconv.ParseUint(pb[i], 10, 64)
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	switch {
	case pa[5] == pb[5]:
		return 0
	case pa[5] == "":
		return 1
	case pb[5] == "":
		return -1
	}
	return comparePrerelease(pa[5], pb[5])
}

func versionParts(v string) []string {
	p := versionRe.FindStringSubmatch(v)
	if p == nil {
		return nil
	}
	for i := 1; i <= 4; i++ {
		if p[i] != "" {
			if _, err := strconv.ParseUint(p[i], 10, 64); err != nil {
				return nil
			}
		}
	}
	if p[5] != "" {
		for _, s := range strings.Split(p[5], ".") {
			if s == "" {
				return nil
			}
		}
	}
	return p
}

func comparePrerelease(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] == y[i] {
			continue
		}
		numeric := func(s string) bool { return strings.Trim(s, "0123456789") == "" }
		xn, yn := numeric(x[i]), numeric(y[i])
		if xn != yn {
			if xn {
				return -1
			}
			return 1
		}
		if xn {
			xs, ys := strings.TrimLeft(x[i], "0"), strings.TrimLeft(y[i], "0")
			if len(xs) < len(ys) {
				return -1
			}
			if len(xs) > len(ys) {
				return 1
			}
			if c := strings.Compare(xs, ys); c != 0 {
				return c
			}
			continue
		}
		return strings.Compare(x[i], y[i])
	}
	if len(x) < len(y) {
		return -1
	}
	if len(x) > len(y) {
		return 1
	}
	return 0
}

// NotesFor is the notes of version: its own section, or for a pre-release without one
// (0.5.0.3-rc.1) the section of the release it leads to (0.5.0.3), so a beta needs no
// changelog entry of its own.
func NotesFor(changelog []byte, version string) map[string]string {
	notes := Notes(changelog, version)
	if base, _, pre := strings.Cut(version, "-"); pre && len(notes) == 0 {
		notes = Notes(changelog, base)
	}
	return notes
}

// Notes takes a version's section out of CHANGELOG.md:
//
//	## 0.3.9
//	### en
//	- …
//	### ru
//	- …
func Notes(changelog []byte, version string) map[string]string {
	notes := map[string]string{}
	var in bool
	var lang string
	var buf []string
	flush := func() {
		if lang != "" {
			if s := strings.TrimSpace(strings.Join(buf, "\n")); s != "" {
				notes[lang] = s
			}
		}
		buf = nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(changelog), "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "## "):
			if in {
				flush()
				return notes
			}
			in = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == version
		case in && strings.HasPrefix(line, "### "):
			flush()
			lang = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "### ")))
		case in:
			buf = append(buf, line)
		}
	}
	flush()
	return notes
}
