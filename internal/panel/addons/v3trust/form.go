package v3trust

import (
	"crypto/ed25519"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/v3auth"
)

// The documents as the schemas of spec/addons/trust have them. kind.decode has refused a field
// the type has no place for and a value of another type; check refuses the rest of what the
// schema does. A pointer is a field that may be left out or that some roots alone have, and
// tells an empty value from none. A field every document of the kind has is tagged required, so
// an entry without it is refused where it stands: a list of empty ones would otherwise be read
// whole, at a hundred bytes of memory for every three of the document. The test of spec/addons
// holds the forms to the schemas.

// The counts and lengths of the schemas.
const (
	seqMax         = 1<<53 - 1 // what every language reads exactly
	freshKeysMax   = 4
	reasonTextMax  = 500
	languagesMax   = 32
	summaryTextMax = 2000
	versionMax     = 64
	scopeMax       = 64
	repoMax        = 256
	rotationsMax   = 64
	rotationDocMax = 5464 // base64 of the 4 KiB a rotation may have
)

// rootForm is index.v3.json of any origin: catalog_index, community_index and source_index.
type rootForm struct {
	Format        int              `json:"format" strict:"required"`
	Seq           int64            `json:"seq" strict:"required"`
	Expires       string           `json:"expires" strict:"required"`
	Key           *string          `json:"key"`            // a source's alone
	TimestampKeys []string         `json:"timestamp_keys"` // the catalog's alone
	Addons        []entryForm      `json:"addons" strict:"required"`
	RevokedKeys   []revokedKeyForm `json:"revoked_keys"`
	RevokedRefs   []revokedRefForm `json:"revoked_refs"`
}

type entryForm struct {
	Ref       string      `json:"ref" strict:"required"`
	IID       *string     `json:"iid"`  // the catalog's alone
	Tier      *string     `json:"tier"` // of the catalog and the registry
	Doc       string      `json:"doc" strict:"required"`
	DocSHA256 string      `json:"doc_sha256" strict:"required"`
	Summary   summaryForm `json:"summary" strict:"required"`
}

type summaryForm struct {
	Name        map[string]string `json:"name" strict:"required"`
	Description map[string]string `json:"description" strict:"required"`
	Version     string            `json:"version" strict:"required"`
}

type revokedKeyForm struct {
	FP     string `json:"fp" strict:"required"`
	Reason string `json:"reason" strict:"required"`
	At     string `json:"at" strict:"required"`
}

type revokedRefForm struct {
	Ref    string `json:"ref" strict:"required"`
	Reason string `json:"reason" strict:"required"`
	At     string `json:"at" strict:"required"`
}

type revokedVersionForm struct {
	Version string `json:"version" strict:"required"`
	Reason  string `json:"reason" strict:"required"`
	At      string `json:"at" strict:"required"`
}

// timestampForm is timestamp.v3.json.
type timestampForm struct {
	Format      int    `json:"format" strict:"required"`
	Seq         int64  `json:"seq" strict:"required"`
	Expires     string `json:"expires" strict:"required"`
	IndexSeq    int64  `json:"index_seq" strict:"required"`
	IndexSHA256 string `json:"index_sha256" strict:"required"`
}

// addonForm is addon.<ns>.<name>.json.
type addonForm struct {
	Format    int                  `json:"format" strict:"required"`
	Ref       string               `json:"ref" strict:"required"`
	Publisher publisherRef         `json:"publisher" strict:"required"`
	Versions  []versionForm        `json:"versions" strict:"required"`
	MinSafe   *string              `json:"min_safe_version"`
	Revoked   []revokedVersionForm `json:"revoked"`
	// AutoInstall is the grant of the official bot, the catalog's alone. The panel goes by its
	// own ceiling in the build (§16.3) and only holds the field to its schema. It is read once the
	// origin may have it: its scopes are of two types, and a list of those takes far more memory
	// than its bytes.
	AutoInstall *json.RawMessage `json:"auto_install"`
	Repo        *string          `json:"repo"` // the last three are the registry's alone
	RepoID      *int64           `json:"repo_id"`
	OwnerID     *int64           `json:"owner_id"`
}

type publisherRef struct {
	NS        string  `json:"ns" strict:"required"`
	Key       string  `json:"key" strict:"required"`
	Doc       *string `json:"doc"`
	DocSHA256 *string `json:"doc_sha256"`
}

type versionForm struct {
	Version        string      `json:"version" strict:"required"`
	ManifestSHA256 string      `json:"manifest_sha256" strict:"required"`
	ManifestSig    string      `json:"manifest_sig" strict:"required"`
	Digest         string      `json:"digest" strict:"required"`
	PublishedAt    string      `json:"published_at" strict:"required"`
	Source         *sourceForm `json:"source"`
}

type sourceForm struct {
	Repo   string `json:"repo" strict:"required"`
	Commit string `json:"commit" strict:"required"`
}

type autoInstallForm struct {
	Scopes []any `json:"scopes" strict:"required"`
}

// publisherForm is publisher.<ns>.json.
type publisherForm struct {
	Format    int            `json:"format" strict:"required"`
	NS        string         `json:"ns" strict:"required"`
	Key       string         `json:"key" strict:"required"`
	Rotations []rotationForm `json:"rotations" strict:"required"`
	OwnerID   *int64         `json:"owner_id"` // the registry's alone
}

type rotationForm struct {
	Doc string `json:"doc" strict:"required"`
	Sig string `json:"sig" strict:"required"`
}

// rotateForm is mikan.publisher.rotate.json, which rotationForm.Doc holds.
type rotateForm struct {
	Format int    `json:"format" strict:"required"`
	NS     string `json:"ns" strict:"required"`
	OldFP  string `json:"old_fp" strict:"required"`
	NewKey string `json:"new_key" strict:"required"`
	Seq    int64  `json:"seq" strict:"required"`
	At     string `json:"at" strict:"required"`
}

func matches(at, value string, form *regexp.Regexp) *flaw {
	if form.MatchString(value) {
		return nil
	}
	return &flaw{at: at, reason: "want " + form.String()}
}

func need(ok bool, at, reason string) *flaw {
	if ok {
		return nil
	}
	return &flaw{at: at, reason: reason}
}

// only refuses a field a document of this origin does not have, as its schema does.
func only(has, allowed bool, at string) *flaw {
	return need(!has || allowed, at, "unknown field")
}

func checkSeq(at string, seq int64) *flaw {
	return need(seq >= 1 && seq <= seqMax, at, "want 1 or more, up to 2^53-1")
}

// checkTime wants a time every reader takes: its form, and a day the calendar has.
func checkTime(at, value string) *flaw {
	if f := matches(at, value, formTime); f != nil {
		return f
	}
	_, err := time.Parse(time.RFC3339, value)
	return need(err == nil, at, "the calendar has no such time")
}

// timeOf reads a time checkTime has passed.
func timeOf(value string) time.Time {
	t, _ := time.Parse(time.RFC3339, value) // checked
	return t
}

func checkVersion(at, value string) *flaw {
	return firstFlaw(matches(at, value, formVersion), need(len(value) <= versionMax, at, "want at most 64 characters"))
}

// ValidRef says whether ref has the form of an addon's, <ns>/<name>.
func ValidRef(ref string) bool { return formRef.MatchString(ref) }

// ValidVersion says whether version has the form of an addon's of protocol 3.
func ValidVersion(version string) bool { return checkVersion("", version) == nil }

func checkText(at, text string, limit int) *flaw {
	n := utf8.RuneCountInString(text)
	return need(n >= 1 && n <= limit, at, "want 1 to "+strconv.Itoa(limit)+" characters")
}

func checkKey(at, key string) *flaw {
	if _, err := addontrust.ParsePublisherKey(key); err != nil {
		return &flaw{at: at, reason: err.Error()}
	}
	return nil
}

// keyOf reads a key checkKey has passed.
func keyOf(key string) ed25519.PublicKey {
	pub, _ := addontrust.ParsePublisherKey(key) // checked
	return pub
}

// checkEach is the first flaw of the items of a list at the pointer at.
func checkEach[T any](at string, items []T, check func(T) *flaw) *flaw {
	for i, item := range items {
		if f := check(item); f != nil {
			return f.under(at + "/" + strconv.Itoa(i))
		}
	}
	return nil
}

func (f rootForm) check(origin v3auth.SourceKind) *flaw {
	catalog := origin == v3auth.SourceCatalog
	return firstFlaw(
		checkSeq("/seq", f.Seq),
		checkTime("/expires", f.Expires),
		only(f.Key != nil, origin == v3auth.SourceThirdParty, "/key"),
		need(f.Key == nil || checkKey("", orEmpty(f.Key)) == nil, "/key", "want ed25519: and the base64 of a key's SubjectPublicKeyInfo"),
		only(f.TimestampKeys != nil, catalog, "/timestamp_keys"),
		need(!catalog || len(f.TimestampKeys) >= 1 && len(f.TimestampKeys) <= freshKeysMax, "/timestamp_keys", "want 1 to 4 keys"),
		checkEach("/timestamp_keys", f.TimestampKeys, func(key string) *flaw { return checkKey("", key) }),
		need(!repeats(f.TimestampKeys, func(key string) string { return key }), "/timestamp_keys", "a key repeats"),
		checkEach("/addons", f.Addons, func(e entryForm) *flaw { return e.check(origin) }),
		need(!repeats(f.Addons, func(e entryForm) string { return e.Ref }), "/addons", "a ref repeats"),
		need(!catalog || !repeats(f.Addons, func(e entryForm) string { return orEmpty(e.IID) }), "/addons", "an iid repeats"),
		checkEach("/revoked_keys", f.RevokedKeys, func(r revokedKeyForm) *flaw {
			return firstFlaw(matches("/fp", r.FP, formFingerprint), checkRevocation(r.Reason, r.At))
		}),
		checkEach("/revoked_refs", f.RevokedRefs, func(r revokedRefForm) *flaw {
			return firstFlaw(matches("/ref", r.Ref, formRef), checkRevocation(r.Reason, r.At))
		}),
	)
}

// checkOwnKey holds a root that names the key it is signed with to that key.
func (f rootForm) checkOwnKey(signer ed25519.PublicKey) *flaw {
	return need(f.Key == nil || keyOf(*f.Key).Equal(signer), "/key", "not the key that signed the document")
}

// repeats says whether two items have one key: no reader may pick one of the two.
func repeats[T any](items []T, key func(T) string) bool {
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if seen[key(item)] {
			return true
		}
		seen[key(item)] = true
	}
	return false
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func checkRevocation(reason, at string) *flaw {
	return firstFlaw(checkText("/reason", reason, reasonTextMax), checkTime("/at", at))
}

func (e entryForm) check(origin v3auth.SourceKind) *flaw {
	catalog := origin == v3auth.SourceCatalog
	return firstFlaw(
		matches("/ref", e.Ref, formRef),
		need(!catalog || v3auth.OfficialNamespace(e.Ref), "/ref", "the catalog holds the addons of getmikan alone"),
		only(e.IID != nil, catalog, "/iid"),
		need(!catalog || e.IID != nil && formIID.MatchString(*e.IID), "/iid", "want "+formIID.String()),
		e.checkTier(origin),
		need(e.Doc == kindAddonDoc.fileOf(e.Ref), "/doc", "want "+kindAddonDoc.file+" of the ref"),
		matches("/doc_sha256", e.DocSHA256, formHex),
		e.Summary.check().under("/summary"),
	)
}

// The tiers a root may write beside an entry. The panel takes the tier from the origin (TierOf).
const (
	tierOfficial  = "official"
	tierVerified  = "verified"
	tierCommunity = "community"
)

func (e entryForm) checkTier(origin v3auth.SourceKind) *flaw {
	tier := orEmpty(e.Tier)
	switch origin {
	case v3auth.SourceCatalog:
		return need(tier == tierOfficial, "/tier", "want official")
	case v3auth.SourceRegistry:
		return need(tier == tierCommunity || tier == tierVerified, "/tier", "want community or verified")
	}
	return only(e.Tier != nil, false, "/tier")
}

func (s summaryForm) check() *flaw {
	return firstFlaw(checkI18n("/name", s.Name), checkI18n("/description", s.Description), checkVersion("/version", s.Version))
}

// checkI18n wants a text by language, in Russian or English at least.
func checkI18n(at string, text map[string]string) *flaw {
	if f := need(len(text) <= languagesMax, at, "want at most 32 languages"); f != nil {
		return f
	}
	for _, lang := range slices.Sorted(maps.Keys(text)) {
		if f := firstFlaw(matches("", lang, formLang), checkText("", text[lang], summaryTextMax)); f != nil {
			return f.under(at + "/" + lang)
		}
	}
	return need(text["ru"] != "" || text["en"] != "", at, "want ru or en")
}

func (f timestampForm) check() *flaw {
	return firstFlaw(checkSeq("/seq", f.Seq), checkTime("/expires", f.Expires),
		checkSeq("/index_seq", f.IndexSeq), matches("/index_sha256", f.IndexSHA256, formHex))
}

func (f addonForm) check(entry Entry, origin v3auth.SourceKind) *flaw {
	catalog, registry := origin == v3auth.SourceCatalog, origin == v3auth.SourceRegistry
	return firstFlaw(
		need(f.Ref == entry.Ref, "/ref", "not the ref of its entry"),
		f.Publisher.check(entry.Ref).under("/publisher"),
		need(len(f.Versions) >= 1, "/versions", "want at least one version"),
		checkEach("/versions", f.Versions, func(v versionForm) *flaw { return v.check(entry.verified) }),
		need(!repeats(f.Versions, func(v versionForm) string { return v.Version }), "/versions", "a version repeats"),
		f.checkMinSafe(),
		checkEach("/revoked", f.Revoked, func(r revokedVersionForm) *flaw {
			return firstFlaw(checkVersion("/version", r.Version), checkRevocation(r.Reason, r.At))
		}),
		checkAutoInstall(f.AutoInstall, catalog).under("/auto_install"),
		only(f.Repo != nil, registry, "/repo"),
		need(f.Repo == nil || validRepo(*f.Repo), "/repo", "want "+formRepo.String()),
		checkGitHubID("/repo_id", f.RepoID, registry),
		checkGitHubID("/owner_id", f.OwnerID, registry),
	)
}

func (f addonForm) checkMinSafe() *flaw {
	if f.MinSafe == nil {
		return nil
	}
	return checkVersion("/min_safe_version", *f.MinSafe)
}

// checkGitHubID wants a numeric id of GitHub, which the registry's documents alone have.
func checkGitHubID(at string, id *int64, allowed bool) *flaw {
	if id == nil {
		return nil
	}
	return firstFlaw(only(true, allowed, at), checkSeq(at, *id))
}

func validRepo(repo string) bool { return len(repo) <= repoMax && formRepo.MatchString(repo) }

// check holds the publisher of the doc of ref to its namespace, and its two fields that name the
// publisher's doc to each other.
func (p publisherRef) check(ref string) *flaw {
	return firstFlaw(
		need(p.NS == namespaceOf(ref), "/ns", "not the namespace of the ref"),
		checkKey("/key", p.Key),
		need((p.Doc == nil) == (p.DocSHA256 == nil), "/doc", "doc and doc_sha256 come together"),
		need(p.Doc == nil || *p.Doc == kindPublisherDoc.fileOf(ref), "/doc", "want "+kindPublisherDoc.file+" of the namespace"),
		need(p.DocSHA256 == nil || formHex.MatchString(*p.DocSHA256), "/doc_sha256", "want "+formHex.String()),
	)
}

func (v versionForm) check(verified bool) *flaw {
	_, sigErr := addontrust.ParseSig(v.ManifestSig)
	return firstFlaw(
		checkVersion("/version", v.Version),
		matches("/manifest_sha256", v.ManifestSHA256, formHex),
		need(sigErr == nil, "/manifest_sig", "want base64 of 64 bytes"),
		matches("/digest", v.Digest, formDigest),
		checkTime("/published_at", v.PublishedAt),
		need(!verified || v.Source != nil, "/source", "a verified addon names the source of its build"),
		v.Source.check().under("/source"),
	)
}

func (s *sourceForm) check() *flaw {
	if s == nil {
		return nil
	}
	return firstFlaw(need(validRepo(s.Repo), "/repo", "want "+formRepo.String()), matches("/commit", s.Commit, formCommit))
}

// source is the source as the manifest writes it.
func (s *sourceForm) source() *manifest.Source {
	if s == nil {
		return nil
	}
	return &manifest.Source{Repo: s.Repo, Commit: s.Commit}
}

// autoObjects and autoFields are what a scope of auto_install may say besides its name.
var (
	autoObjects = []string{"subject", "contacts", "own", "segment", "all", "event"}
	autoFields  = []string{"pii", "credential"}
)

// checkAutoInstall holds auto_install to its schema: a list of scopes, each a name or an object
// with it.
func checkAutoInstall(raw *json.RawMessage, allowed bool) *flaw {
	if raw == nil || !allowed {
		return only(raw != nil, allowed, "")
	}
	var form autoInstallForm
	if err := addontrust.DecodeStrict(*raw, len(*raw), &form); err != nil {
		return &flaw{reason: err.Error()}
	}
	return firstFlaw(need(len(form.Scopes) >= 1, "/scopes", "want at least one scope"), checkEach("/scopes", form.Scopes, checkAutoScope))
}

func checkAutoScope(scope any) *flaw {
	fields, isObject := scope.(map[string]any)
	if !isObject {
		return need(isScope(scope), "", "want a scope")
	}
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		value, ok := fields[name], false
		switch name {
		case "scope":
			ok = isScope(value)
		case "objects":
			ok = isOneOf(value, autoObjects)
		case "fields":
			list, isList := value.([]any)
			ok = isList && !slices.ContainsFunc(list, func(v any) bool { return !isOneOf(v, autoFields) }) &&
				!repeats(list, func(v any) string { s, _ := v.(string); return s })
		}
		if !ok {
			return &flaw{at: "/" + name, reason: "an unknown field or value"}
		}
	}
	return need(fields["scope"] != nil, "/scope", "the field is required")
}

func isScope(v any) bool {
	s, isString := v.(string)
	return isString && len(s) <= scopeMax && formScope.MatchString(s)
}

func isOneOf(v any, values []string) bool {
	s, isString := v.(string)
	return isString && slices.Contains(values, s)
}

func (f publisherForm) check(doc *Document) *flaw {
	return firstFlaw(
		need(f.NS == namespaceOf(doc.Entry.Ref), "/ns", "not the namespace of the addon"),
		checkKey("/key", f.Key),
		need(doc.Key.Equal(keyOf(f.Key)), "/key", "not the key of the addon's doc"),
		need(len(f.Rotations) <= rotationsMax, "/rotations", "want at most 64 rotations"),
		checkGitHubID("/owner_id", f.OwnerID, doc.Root.Origin.Kind == v3auth.SourceRegistry),
	)
}

func (f rotateForm) check() *flaw {
	return firstFlaw(matches("/ns", f.NS, formNS), matches("/old_fp", f.OldFP, formFingerprint),
		checkKey("/new_key", f.NewKey), checkSeq("/seq", f.Seq), checkTime("/at", f.At))
}
