package v3trust

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
)

const day = 24 * time.Hour

// RootFile is the file of a root, whatever its origin, and TimestampFile that of the catalog's
// freshness next to it. The names of the other files the documents tell themselves.
var RootFile, TimestampFile = kindCatalogIndex.file, kindCatalogTimestamp.file

// The names of the documents of a chain in trust.yaml besides its root's (Origin.Document), as a
// DocumentError and want.json of the host have them.
var TimestampDocument, AddonDocument, PublisherDocument = kindCatalogTimestamp.name, kindAddonDoc.name, kindPublisherDoc.name

// formatV3 is the format of every document but the manifest. A new shape comes with a new format
// in a new file (trust.yaml, strict_json), so another number here is no document of this panel's.
const formatV3 = "3"

// kind is a kind of document of trust v3, as trust.yaml has it.
type kind struct {
	name     string // in trust.yaml
	file     string // in a release, with <ns>, <name> and <sha256> to fill in
	maxBytes int
	context  addontrust.Context // of its signature, "" when a hash above it holds the document
	term     time.Duration      // how far expires may lie from now, 0 without one
}

// fileOf is the file of the document in a release for the ref or the namespace of a publisher.
func (k kind) fileOf(ref string) string {
	ns, name, _ := strings.Cut(ref, "/")
	return strings.NewReplacer("<ns>", ns, "<name>", name).Replace(k.file)
}

// verify checks sig, the .sig file next to b, by any of keys, and gives the fingerprint of the key
// that signed.
func (k kind) verify(b, sig []byte, keys ...ed25519.PublicKey) (string, error) {
	raw, err := addontrust.ParseSigFile(sig)
	if err != nil {
		return "", k.fault(ErrSignature, "%v", err)
	}
	err = errors.New("no key to check it with")
	for _, key := range keys {
		if err = addontrust.Verify(k.context, key, b, raw); err == nil {
			return addontrust.Fingerprint(key), nil
		}
	}
	return "", k.fault(ErrSignature, "%v", err)
}

// decode reads b into form, whose fields are those of the document's schema. The format is read
// first, so a document of another one is told as that and not by the fields it has besides. No
// field of these documents is null: a pointer of form is nil for a field left out alone.
func (k kind) decode(b []byte, form any) error {
	var fields map[string]json.RawMessage
	if err := addontrust.DecodeStrict(b, k.maxBytes, &fields); err != nil {
		return k.fault(ErrMalformed, "%v", err)
	}
	if string(fields["format"]) != formatV3 {
		return k.fault(ErrFormat, "this panel reads format %s alone", formatV3)
	}
	if hasNull(b) {
		return k.fault(ErrMalformed, "a null stands in it, and no field of it takes one")
	}
	if err := addontrust.DecodeStrict(b, k.maxBytes, form); err != nil {
		return k.fault(ErrMalformed, "%v", err)
	}
	return nil
}

// hasNull says whether b, which is JSON, has a null in it: of the words that stand outside of
// strings no other has an n.
func hasNull(b []byte) bool {
	inString := false
	for i := 0; i < len(b); i++ {
		switch {
		case b[i] == '"':
			inString = !inString
		case inString && b[i] == '\\':
			i++ // what it escapes, a quote too
		case !inString && b[i] == 'n':
			return true
		}
	}
	return false
}

// malformed is the fault of a document that breaks its schema or a rule of the contract, nil for
// none.
func (k kind) malformed(f *flaw) error {
	if f == nil {
		return nil
	}
	return k.fault(ErrMalformed, "at %q: %s", f.at, f.reason)
}

// checkTerm refuses a document that names an end further ahead than its kind may: a signature
// that would hold for years is a mistake or a leaked key's.
func (k kind) checkTerm(expires, now time.Time) error {
	if expires.After(now.Add(k.term + clockSkew)) {
		return k.fault(ErrTerm, "expires at %s, over %d days from now, %s", expires.Format(time.RFC3339), k.term/day, now.UTC().Format(time.RFC3339))
	}
	return nil
}

// checkNotAhead refuses a document of a time ahead of now.
func (k kind) checkNotAhead(at, now time.Time) error {
	if at.After(now.Add(clockSkew)) {
		return k.fault(ErrTerm, "it is of %s, which is ahead of now, %s", at.UTC().Format(time.RFC3339), now.UTC().Format(time.RFC3339))
	}
	return nil
}

// Seen is the newest document of a kind the panel has verified from one place, by its seq and
// the hex sha256 of its bytes. The panel keeps it across restarts. The zero Seen has seen none.
//
// Key is the fingerprint of the key that signed it, and what another key signs counts anew.
// Whoever gets hold of a key can sign the highest number there is: were it to count for the key
// that takes the place of his, nothing newer would ever come and no revocation reach the panel.
// "" counts for any key.
type Seen struct {
	Key    string
	Seq    int64
	SHA256 string
}

// check refuses a document older than the one seen of its signer, or another one under its number.
func (s Seen) check(k kind, signer string, seq int64, sha string) error {
	switch {
	case s.Key != "" && s.Key != signer:
		return nil
	case seq < s.Seq:
		return k.fault(ErrRolledBack, "seq %d after %d", seq, s.Seq)
	case seq == s.Seq && sha != s.SHA256:
		return k.fault(ErrRolledBack, "seq %d came before with other bytes", seq)
	}
	return nil
}

// The kinds of faults of a document, which tell whoever loads the chain what to do about them.
var (
	// ErrSignature: no key the panel holds signed the bytes in the context of the document.
	ErrSignature = errors.New("the signature does not hold")
	// ErrFormat: a format this panel does not read.
	ErrFormat = errors.New("an unknown format")
	// ErrMalformed: not strict JSON, or it breaks its schema or a rule of the contract.
	ErrMalformed = errors.New("malformed")
	// ErrRolledBack: older than the newest one seen or than the root the build knows, or another
	// document under the same seq.
	ErrRolledBack = errors.New("older than the one seen before")
	// ErrTerm: it ends further ahead than its kind may, or lies in the future: a wrong clock of
	// the server looks the same.
	ErrTerm = errors.New("a time out of its bounds")
	// ErrHash: the bytes are not those the document above names. A release that changed between
	// two requests looks the same, so the chain is worth another try from its root.
	ErrHash = errors.New("not the document the one above it names")
	// ErrOtherRoot: the freshness of another root, for the same reason.
	ErrOtherRoot = errors.New("the freshness of another root")
	// ErrIncomplete: a document the check needs has not been given.
	ErrIncomplete = errors.New("a document of the chain is missing")
)

// DocumentError is a document of a chain the panel does not take. Nothing changes by it: what
// the panel verified before stays as it was.
type DocumentError struct {
	// Document is the kind of document by its name in trust.yaml, such as catalog_timestamp.
	Document string
	// Err is one of the kinds of faults above.
	Err error
	// Reason says what is wrong, for the log.
	Reason string
}

func (e *DocumentError) Error() string {
	return "v3trust: " + e.Document + ": " + e.Err.Error() + ": " + e.Reason
}

func (e *DocumentError) Unwrap() error { return e.Err }

func (k kind) fault(err error, format string, args ...any) error {
	return &DocumentError{Document: k.name, Err: err, Reason: clip(fmt.Sprintf(format, args...))}
}

// The codes of errors.yaml an install is refused with here, besides those of addons/spec and of
// package manifest.
const (
	CodePublisherRevoked = "publisher_revoked"
	CodeAddonRevoked     = "addon_revoked"
	CodeVersionUnsafe    = "version_unsafe"
	CodeCatalogStale     = "catalog_stale" // its value is the document out of date, by its name in trust.yaml
)

// refuse is why the panel does not install a version, as the check of its manifest says it.
func refuse(code, value, format string, args ...any) error {
	return &spec.InstallError{Code: code, Value: value, Reason: clip(fmt.Sprintf(format, args...))}
}

// refusedWith says whether err refuses an install with code.
func refusedWith(err error, code string) bool {
	var refused *spec.InstallError
	return errors.As(err, &refused) && refused.Code == code
}

// reasonMax bounds a reason: it may quote a key of the document, which may be as long as the
// document.
const reasonMax = 500

func clip(s string) string {
	if len(s) <= reasonMax {
		return s
	}
	return strings.ToValidUTF8(s[:reasonMax], "") + "…"
}

// flaw is the first rule of its schema or of the contract a document breaks: the JSON pointer of
// the value and what is wrong with it.
type flaw struct{ at, reason string }

// under is f in the value at the pointer prefix.
func (f *flaw) under(prefix string) *flaw {
	if f == nil {
		return nil
	}
	return &flaw{at: prefix + f.at, reason: f.reason}
}

// firstFlaw is the first of flaws there is.
func firstFlaw(flaws ...*flaw) *flaw {
	if i := slices.IndexFunc(flaws, func(f *flaw) bool { return f != nil }); i >= 0 {
		return flaws[i]
	}
	return nil
}
