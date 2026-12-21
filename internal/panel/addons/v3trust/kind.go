package v3trust

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
)

const day = 24 * time.Hour

// formatV3 is the format of every document but the manifest. A new shape comes with a new format
// in a new file (trust.yaml, strict_json), so another number here is no document of this panel's.
const formatV3 = json.Number("3")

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

// verify checks sig, the .sig file next to b, by any of keys.
func (k kind) verify(b, sig []byte, keys ...ed25519.PublicKey) error {
	if len(b) > k.maxBytes {
		return k.fault(ErrMalformed, "%d bytes, over the limit of %d", len(b), k.maxBytes)
	}
	raw, err := addontrust.ParseSigFile(sig)
	if err != nil {
		return k.fault(ErrSignature, "%v", err)
	}
	err = errors.New("no key to check it with")
	for _, key := range keys {
		if err = addontrust.Verify(k.context, key, b, raw); err == nil {
			return nil
		}
	}
	return k.fault(ErrSignature, "%v", err)
}

// decode reads b into form, whose fields are those of the document's schema. The format is read
// first, so a document of another one is told as that and not by the fields it has besides. No
// field of these documents is null: a pointer of form is nil for a field left out alone.
func (k kind) decode(b []byte, form any) error {
	var doc map[string]any
	if err := addontrust.DecodeStrict(b, k.maxBytes, &doc); err != nil {
		return k.fault(ErrMalformed, "%v", err)
	}
	if doc["format"] != formatV3 {
		return k.fault(ErrFormat, "this panel reads format %s alone", formatV3)
	}
	if at, found := nullIn(doc); found {
		return k.fault(ErrMalformed, "at %q: null is no value here", at)
	}
	if err := addontrust.DecodeStrict(b, k.maxBytes, form); err != nil {
		return k.fault(ErrMalformed, "%v", err)
	}
	return nil
}

// nullIn is the JSON pointer of a null in v, if there is one.
func nullIn(v any) (string, bool) {
	switch v := v.(type) {
	case nil:
		return "", true
	case map[string]any:
		for key, item := range v {
			if at, found := nullIn(item); found {
				return "/" + key + at, true
			}
		}
	case []any:
		for i, item := range v {
			if at, found := nullIn(item); found {
				return "/" + strconv.Itoa(i) + at, true
			}
		}
	}
	return "", false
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

// Seen is the newest document of a kind the panel has verified from one place, by its seq and
// the hex sha256 of its bytes. The panel keeps it across restarts. The zero Seen has seen none.
type Seen struct {
	Seq    int64
	SHA256 string
}

// check refuses a document older than the one seen, or another one under its number.
func (s Seen) check(k kind, seq int64, sha string) error {
	switch {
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
	// ErrRolledBack: older than the newest one seen, or another document under the same seq.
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

// The codes of a Refusal, all of errors.yaml.
const (
	CodeManifestInvalid   = "manifest_invalid"
	CodeManifestSignature = "manifest_signature"
	CodePublisherMismatch = "publisher_mismatch"
	CodePublisherRevoked  = "publisher_revoked"
	CodeAddonRevoked      = "addon_revoked"
	CodeVersionUnsafe     = "version_unsafe"
	CodeCatalogStale      = "catalog_stale"
	CodeNSReserved        = "ns_reserved"
	CodeTierDenied        = "tier_denied"
)

// Refusal is why the panel does not install a version.
type Refusal struct {
	// Code is a code of errors.yaml.
	Code string
	// Value is errors[0].value, what the code says it is: the JSON pointer of the field under
	// manifest_invalid, the namespace under ns_reserved, the document out of date under
	// catalog_stale.
	Value string
	// Reason says what is wrong, for the log and the addon's author.
	Reason string
}

func (e *Refusal) Error() string {
	if e.Value == "" {
		return "v3trust: " + e.Code + ": " + e.Reason
	}
	return "v3trust: " + e.Code + " " + strconv.Quote(e.Value) + ": " + e.Reason
}

func refuse(code, value, format string, args ...any) error {
	return &Refusal{Code: code, Value: value, Reason: clip(fmt.Sprintf(format, args...))}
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
