package addons

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"mikan/internal/panel/store/db"
	"mikan/internal/release"
)

// Third-party addon sources. An admin adds the address of an author's file (one entry), an
// author's catalog, or a GitHub repository; its entries then install as the official ones do,
// as unofficial addons. The panel fetches what an unknown server names, so the fetch is
// narrow: https to public addresses, a short body, redirects only where they are expected.

// What one source file may be, and how long what was fetched stays fresh.
const (
	SourceLimit   = 1 << 20 // bytes of the file; the signature is one line
	SourceTimeout = 10 * time.Second
	// MaxSources and MaxSourceEntries bound what an admin (or a source) can pile up.
	MaxSources       = 16
	MaxSourceEntries = 64
	sourceFresh      = 10 * time.Minute
	sourceFailedFor  = time.Minute // after a failed fetch; doubled on each one in a row, up to the fresh time
	// A GitHub shorthand costs a request of the unauthenticated API (60 an hour from one
	// address) each time: sixteen of them stay under it only if they are read rarely.
	githubFresh = 30 * time.Minute
	// A page asking for a source never waits longer than this for a fetch it did not ask to be
	// redone: the fetch goes on, and the next ask finds it.
	sourceWait = 3 * time.Second
	// OfficialBotID is the id the panel hands the bot slot to by itself (app/botaddon.go): no
	// source can offer an addon under it.
	OfficialBotID = "telegram"
	// OfficialBotRef is its ref in v3, where the panel installs it by itself too (app/botaddon_v3.go).
	OfficialBotRef = "getmikan/" + OfficialBotID
)

// Codes of what a source did wrong; the API and the stored error column carry them as they
// are, the UI turns them into words.
var (
	ErrSourceURL         = errors.New("source_url_invalid")
	ErrSourceAddress     = errors.New("source_address_refused") // not a public address
	ErrSourceRedirect    = errors.New("source_redirect_refused")
	ErrSourceTooLarge    = errors.New("source_too_large")
	ErrSourceUnreachable = errors.New("source_unreachable")
	ErrSourceNotFound    = errors.New("source_not_found")
	ErrSourceBadAnswer   = errors.New("source_bad_answer")
	ErrSourceSignature   = errors.New("source_signature_invalid")
	ErrSourceKeyNeeded   = errors.New("source_key_needed")  // signed, but neither the admin nor the file names the key
	ErrSourceKeyChanged  = errors.New("source_key_changed") // another key than the pinned one, or none
	ErrSourceEmpty       = errors.New("source_empty")       // nothing in it this panel can install
)

var sourceErrors = []error{ErrSourceURL, ErrSourceAddress, ErrSourceRedirect, ErrSourceTooLarge, ErrSourceUnreachable, ErrSourceNotFound,
	ErrSourceBadAnswer, ErrSourceSignature, ErrSourceKeyNeeded, ErrSourceKeyChanged, ErrSourceEmpty}

// SourceCode is the code of a failed fetch: one of the errors above, source_unreachable for
// anything else (the network, a timeout).
func SourceCode(err error) string {
	for _, e := range sourceErrors {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrSourceUnreachable.Error()
}

// KeyChangedError is ErrSourceKeyChanged with the key the file is signed with now (empty when
// it is not signed at all): the admin may accept a new key, never a missing one.
type KeyChangedError struct{ Key string }

func (e *KeyChangedError) Error() string { return ErrSourceKeyChanged.Error() }
func (e *KeyChangedError) Is(t error) bool {
	return t == ErrSourceKeyChanged
}

// Fingerprint of a source's public key (base64) as the admin compares it: the first 16 bytes
// of its SHA-256 in groups of four hex digits. "" for what is no key.
func Fingerprint(key string) string {
	pub, ok := ParseSourceKey(key)
	if !ok {
		return ""
	}
	sum := sha256.Sum256(pub)
	h := hex.EncodeToString(sum[:16])
	var groups []string
	for i := 0; i < len(h); i += 4 {
		groups = append(groups, h[i:i+4])
	}
	return strings.Join(groups, ":")
}

// ParseSourceKey reads an ed25519 public key as protocol 2 writes one, the base64 of its 32 bytes.
func ParseSourceKey(key string) (ed25519.PublicKey, bool) {
	pub, err := release.Key(strings.TrimSpace(key))
	return pub, err == nil
}

// The formats of a source (addon_sources.format): 3 once the panel has pinned the key of its
// index of protocol 3.
const (
	FormatV2 = 2
	FormatV3 = 3
)

// ReadsV2 says whether this package reads the source: its file of protocol 2. One that was added
// by its index of protocol 3 has no such file, and v3index reads it alone; one that signed its
// file of protocol 2 with a key goes on offering its addons of both protocols.
func ReadsV2(s db.AddonSource) bool { return s.Format != FormatV3 || s.Key != "" }

// SourcePin says which key a fetch must find. Key is the pinned one ("" for a source that
// was not signed); Accept is the fingerprint the admin looked at and takes as the new key.
// Unsigned is a source the admin already holds without a key: a signature that shows up on it
// is a new key like any other, taken only with Accept (a source being added has no such pin,
// and pins what it is signed with).
type SourcePin struct {
	Key      string
	Accept   string
	Unsigned bool
}

// SourceSkip is an entry of a source the panel left out, and why.
type SourceSkip struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// SourceDoc is what one fetch of a source gave. Key is the key the file was signed with.
type SourceDoc struct {
	Title   string
	Key     string
	Entries []Entry
	Skipped []SourceSkip
}

// FetchSource reads a source and checks it against pin. The file and its signature are two
// requests: a release published between them leaves a pair that does not match, asked for once
// more.
func (m *Manager) FetchSource(ctx context.Context, rawURL string, pin SourcePin) (SourceDoc, error) {
	n := m.srcNet()
	canonical, gh, err := n.parseURL(rawURL)
	if err != nil {
		return SourceDoc{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*SourceTimeout)
	defer cancel()
	var doc SourceDoc
	for attempt := 0; attempt < 2; attempt++ {
		doc, err = m.fetchSourceOnce(ctx, n, canonical, gh, pin)
		if !errors.Is(err, ErrSourceSignature) {
			break
		}
	}
	if err != nil {
		return SourceDoc{}, err
	}
	// The pinned key is the trust anchor. A source held without one that begins to sign is
	// not pinned behind the admin's back either: nobody compared that key with the author, and
	// the warning of an unsigned source would be gone for it.
	accepted := doc.Key != "" && pin.Accept != "" && pin.Accept == Fingerprint(doc.Key)
	if (pin.Key != "" || pin.Unsigned) && doc.Key != pin.Key && !accepted {
		return SourceDoc{}, &KeyChangedError{Key: doc.Key}
	}
	if len(doc.Entries) == 0 {
		// The doc comes with the error: what was left out says why.
		return doc, fmt.Errorf("%w: %d left out", ErrSourceEmpty, len(doc.Skipped))
	}
	return doc, nil
}

func (m *Manager) fetchSourceOnce(ctx context.Context, n *sourceNet, canonical string, gh *ghRepo, pin SourcePin) (SourceDoc, error) {
	file, sigURL, title := canonical, canonical+".sig", hostTitle(canonical)
	if gh != nil {
		var err error
		if file, sigURL, err = n.githubFiles(ctx, *gh); err != nil {
			return SourceDoc{}, err
		}
		title = gh.title()
	}
	data, status, err := n.get(ctx, file, SourceLimit, "")
	if err != nil {
		return SourceDoc{}, err
	}
	if status == http.StatusNotFound {
		return SourceDoc{}, ErrSourceNotFound
	}
	var sig []byte
	if sigURL != "" {
		sig, status, err = n.get(ctx, sigURL, 4096, "")
		switch {
		// Object stores answer 403 for a key that is not there. For a pinned source no
		// signature is source_key_changed all the same.
		case err != nil && (status == http.StatusForbidden || status == http.StatusGone), err == nil && status == http.StatusNotFound:
			sig = nil
		case err != nil:
			return SourceDoc{}, err
		case sig == nil:
			sig = []byte{}
		case pin.Key == "" && LooksLikePage(sig):
			// A static host's fallback page, taken for the signature of a file that has none.
			sig = nil
		}
	}
	return m.parseSourceDoc(data, sig, title, pin.Key)
}

// LooksLikePage: what came for a file or its signature is a web page (HTML), which some hosts
// answer every path with, and no such file is there.
func LooksLikePage(b []byte) bool {
	return strings.HasPrefix(strings.TrimSpace(string(b)), "<")
}

// hostTitle is the name of a source that gave none: its host.
func hostTitle(canonical string) string {
	u, err := url.Parse(canonical)
	if err != nil {
		return canonical
	}
	return u.Hostname()
}
