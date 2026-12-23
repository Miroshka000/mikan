package addonspec

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// The panel reads the documents of trust with internal/panel/addons/v3trust, the marketplace
// writes them by a validator of the schemas alone. These tests hold the package to the schemas as
// this package's own validator reads them.

// trustSample is a document of trust the panel reads out of a whole release: the test changes it
// before the release is hashed and signed, so nothing but the document itself is wrong.
type trustSample struct {
	kind, id string // of v3trusttest.Release.Edit; kind is the document's name in trust.yaml
	release  v3trusttest.Release
	// full adds to the document the fields its schema has and the release does not write.
	full func(doc v3trusttest.Doc)
}

// trustSamples are small releases that together have every field of every trust schema.
func trustSamples() map[string]trustSample {
	catalog, registry, source := v3trusttest.Catalog(v3trusttest.Now), v3trusttest.Registry(v3trusttest.Now), v3trusttest.Source(v3trusttest.Now)
	catalog.Addons = catalog.Addons[:1]
	catalog.Addons[0].Versions = catalog.Addons[0].Versions[2:]
	registry.Addons = registry.Addons[:1]
	registry.Addons[0].Versions = registry.Addons[0].Versions[2:]
	registry.Addons[0].MinSafe, registry.Addons[0].Revoked = "1.0.0", catalog.Addons[0].Revoked
	registry.RevokedKeys = catalog.RevokedKeys
	source.Addons = source.Addons[:1]
	source.RevokedKeys, source.RevokedRefs = catalog.RevokedKeys, registry.RevokedRefs
	autoInstall := func(doc v3trusttest.Doc) {
		doc["auto_install"] = v3trusttest.Doc{"scopes": []any{"bot:holder",
			v3trusttest.Doc{"scope": "users:read", "objects": "subject", "fields": []any{"pii"}}}}
	}
	ownerID := func(doc v3trusttest.Doc) { doc["owner_id"] = 91234567 }
	return map[string]trustSample{
		"catalog root":        {"catalog_index", "", catalog, nil},
		"registry root":       {"community_index", "", registry, nil},
		"source index":        {"source_index", "", source, nil},
		"freshness":           {"catalog_timestamp", "", catalog, nil},
		"doc of the catalog":  {"addon_doc", v3trusttest.Telegram, catalog, autoInstall},
		"doc of the registry": {"addon_doc", v3trusttest.Referrals, registry, nil},
		"publisher":           {"publisher_doc", "acme", registry, ownerID},
		"rotation":            {"publisher_rotate", "acme@0", registry, nil},
	}
}

// base is the document as the release writes it with everything its schema has.
func (s trustSample) base(t *testing.T) any {
	t.Helper()
	var base []byte
	s.with(func(doc v3trusttest.Doc) {
		if s.full != nil {
			s.full(doc)
		}
		base = v3trusttest.Write(doc)
	}).Files()
	return readDoc(t, base)
}

func (s trustSample) with(change func(doc v3trusttest.Doc)) v3trusttest.Release {
	r := s.release
	r.Edit = func(kind, id string, doc v3trusttest.Doc) {
		if kind == s.kind && id == s.id {
			change(doc)
		}
	}
	return r
}

// verify reads the whole release with the document replaced by doc.
func (s trustSample) verify(doc map[string]any) error {
	return verifyRelease(s.with(func(d v3trusttest.Doc) {
		clear(d)
		maps.Copy(d, doc)
	}))
}

// verifyRelease reads every document of trust of r as the panel does, up to the first it refuses.
func verifyRelease(r v3trusttest.Release) error {
	files, now := r.Files(), v3trusttest.Now
	root, err := v3trust.VerifyRoot(r.Origin(), files[v3trusttest.RootFile], files[v3trusttest.RootFile+v3trust.SignatureSuffix], v3trust.Seen{}, now)
	if err != nil {
		return err
	}
	if r.Timestamp.Key != nil {
		_, err := v3trust.VerifyTimestamp(root, files[v3trusttest.TimestampFile], files[v3trusttest.TimestampFile+v3trust.SignatureSuffix], v3trust.Seen{}, now)
		if err != nil {
			return err
		}
	}
	for _, e := range root.Entries {
		addon, err := v3trust.VerifyDocument(root, e.Ref, files[e.Doc])
		if err == nil && addon.PublisherDoc != "" {
			_, err = v3trust.VerifyPublisher(addon, files[addon.PublisherDoc], now)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// trustCodeRules are the rules of the documents no schema holds: how the panel's refusal by one
// reads, and the words the contract says it in, in the schema of the document refused or of
// another one. The marketplace and the registry write the documents by the contract alone, so a
// rule only the panel knew would take a document they let through from every server at once, with
// all it revokes.
var trustCodeRules = []struct {
	refusal *regexp.Regexp
	words   string
	schema  string // "" for the document's own
}{
	{regexp.MustCompile(` an? (ref|iid) repeats$`), "comes twice in addons refuses the whole", ""},
	{regexp.MustCompile(` want addon\.<ns>\.<name>\.json of the ref$`), "doc is addon.<ns>.<name>.json of the entry's ref", ""},
	{regexp.MustCompile(` the calendar has no such time$`), "the calendar has", ""},
	{regexp.MustCompile(` expires at \S+, over \d+ days from now`), "expires at most", ""},
	{regexp.MustCompile(`: catalog_timestamp: .* ahead of now`), "ahead of the reader's clock by more than clock_skew_s", ""},
	{regexp.MustCompile(` it is of root \d+, not of \d+ at hand$`), "index_seq and index_sha256 name the root in hand", ""},
	{regexp.MustCompile(` not the ref of its entry$`), "ref is the root entry's", ""},
	{regexp.MustCompile(` not the namespace of the ref$`), "publisher.ns is its ns", ""},
	{regexp.MustCompile(` a version repeats$`), "versions are unique", ""},
	{regexp.MustCompile(`: publisher_doc: .* not the namespace of the addon$`), "names this file by publisher.doc only for this ns", ""},
	{regexp.MustCompile(` the last rotation leads to another key than the doc's$`), "the last new_key is key", ""},
	{regexp.MustCompile(`: publisher_rotate: .*(illegal base64|not valid UTF-8)`), "every rotation is a publisher_rotate document", "publisher_doc"},
	{regexp.MustCompile(` rotation \d+ is of \S+, not of \S+$`), "its ns is this ns", "publisher_doc"},
	{regexp.MustCompile(` rotation \d+ has seq \d+ after \d+$`), "its seq grows", "publisher_doc"},
	{regexp.MustCompile(` rotation \d+ goes back to \S+$`), "no key comes twice in it, the first one by old_fp included", "publisher_doc"},
	{regexp.MustCompile(`: publisher_rotate: .* ahead of now`), "not ahead of the server's clock beyond the skew", ""},
}

// contractSays holds the refusals of the panel no schema accounts for to trustCodeRules.
type contractSays struct {
	schemas map[string]*jsonSchema
	mu      sync.Mutex
	met     map[string]bool // the rules met, by their words
}

// check wants err, the panel's refusal of a document its schema takes, to be by a rule the contract
// says. trail is what was done to the document.
func (c *contractSays) check(t *testing.T, trail string, err error) {
	t.Helper()
	var fault *v3trust.DocumentError
	if !errors.As(err, &fault) {
		t.Errorf("%s: %v is no refusal of a document", trail, err)
		return
	}
	for _, rule := range trustCodeRules {
		if !rule.refusal.MatchString(err.Error()) {
			continue
		}
		schema := rule.schema
		if schema == "" {
			schema = fault.Document
		}
		root := c.schemas["trust/"+schema+".schema.json"].root.(map[string]any)
		said := fmt.Sprint(root["$comment"], root["description"])
		if !strings.Contains(said, rule.words) {
			t.Errorf("%s: %v: the schema of %s does not say %q", trail, err, schema, rule.words)
		}
		c.mu.Lock()
		c.met[rule.words] = true
		c.mu.Unlock()
		return
	}
	t.Errorf("%s: the schema takes it, and the panel refuses it by a rule the contract does not say: %v", trail, err)
}

// Whatever a trust schema refuses the panel refuses: at every place of a document that has all
// its schema's fields, each field dropped, an unknown one added, and values of every type and
// about every bound put in. What the panel refuses beyond the schema is a rule of its $comment.
func TestPanelRefusesWhatTheTrustSchemasDo(t *testing.T) {
	schemas := contractSchemas(t, load(t))
	says := &contractSays{schemas: schemas, met: map[string]bool{}}
	t.Run("edited", func(t *testing.T) { refusesWhatTheSchemasDo(t, says) })
	for name, r := range releasesNoSchemaRefuses() {
		r.Edit = func(kind, _ string, doc v3trusttest.Doc) {
			if schema := schemas["trust/"+kind+".schema.json"]; schema != nil {
				if errs := schema.validate(readDoc(t, v3trusttest.Write(doc)), ""); len(errs) > 0 {
					t.Errorf("%s: the schema of %s refuses it: %q", name, kind, errs)
				}
			}
		}
		says.check(t, name, verifyRelease(r))
	}
	for _, rule := range trustCodeRules {
		if !says.met[rule.words] {
			t.Errorf("nothing here breaks the rule %q: the list is out of date", rule.words)
		}
	}
}

// releasesNoSchemaRefuses break a rule that takes more than one document, or more than one change
// of it, to break.
func releasesNoSchemaRefuses() map[string]v3trusttest.Release {
	iids := v3trusttest.Catalog(v3trusttest.Now)
	iids.Addons[1].IID = iids.Addons[0].IID
	back := trustSamples()["publisher"].release
	first, second := v3trusttest.Key("acme"), v3trusttest.Key("acme 2")
	back.Addons[0].Keys = []ed25519.PrivateKey{first, second, first}
	between := trustSamples()["publisher"].release
	between.Addons[0].Keys = []ed25519.PrivateKey{first, second, v3trusttest.Key("acme 3"), second}
	return map[string]v3trusttest.Release{"an iid twice": iids, "a chain back to its first key": back, "a chain back to a later key": between}
}

func refusesWhatTheSchemasDo(t *testing.T, says *contractSays) {
	schemas := says.schemas
	unseen := map[string][]string{} // fields no sample of a kind has: some are one origin's alone
	for name, s := range trustSamples() {
		schema, base := schemas["trust/"+s.kind+".schema.json"], s.base(t)
		if errs := schema.validate(base, ""); len(errs) > 0 {
			t.Fatalf("%s: the sample does not pass its schema: %q", name, errs)
		}
		if err := s.verify(base.(map[string]any)); err != nil {
			t.Fatalf("%s: the panel refuses the sample: %v", name, err)
		}
		missing := fieldsWithout(t, schema, base)
		if others, met := unseen[s.kind]; met {
			missing = slices.DeleteFunc(missing, func(field string) bool { return !slices.Contains(others, field) })
		}
		unseen[s.kind] = missing
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refused, taken := 0, 0
			for _, e := range trustEdits(t, base) {
				doc, isObject := e.doc.(map[string]any)
				if !isObject {
					continue
				}
				err, errs := s.verify(doc), schema.validate(doc, "")
				switch {
				case err != nil:
					refused++
					if len(errs) == 0 {
						says.check(t, e.trail, err)
					}
				case len(errs) > 0:
					t.Errorf("%s: the panel takes what the schema refuses: %q", e.trail, errs)
				default:
					taken++
				}
			}
			if refused < 80 || taken < 3 {
				t.Errorf("the panel refused %d documents and took %d: the edits prove little", refused, taken)
			}
		})
	}
	for kind, fields := range unseen {
		if len(fields) > 0 {
			t.Errorf("no sample of %s has %q: what the schema says of them is not checked", kind, fields)
		}
	}
}

// The same for a few random edits at once.
func TestPanelAgreesWithTheTrustSchemas(t *testing.T) {
	const editsPerDocument = 100
	schemas := contractSchemas(t, load(t))
	for name, s := range trustSamples() {
		schema := schemas["trust/"+s.kind+".schema.json"]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			base := s.base(t)
			all := trustEdits(t, base)
			for i := range editsPerDocument {
				rnd := rand.New(rand.NewPCG(5, uint64(i)))
				doc, trail := readDoc(t, encodeDoc(t, base)), ""
				for range 1 + rnd.IntN(3) {
					e := all[rnd.IntN(len(all))]
					doc, trail = editAt(doc, e.path, e.value, e.drop), trail+e.trail+"; "
				}
				obj, isObject := doc.(map[string]any)
				if !isObject || s.verify(obj) != nil {
					continue
				}
				if errs := schema.validate(obj, ""); len(errs) > 0 {
					t.Errorf("%s: the panel takes what the schema refuses: %q", trail, errs)
				}
			}
		})
	}
}

// trustEdit is one change of a document: what is put where, and the document after it.
type trustEdit struct {
	trail string
	path  []string
	value any
	drop  bool
	doc   any
}

// trustEdits are the changes of every place of base.
func trustEdits(t *testing.T, base any) []trustEdit {
	t.Helper()
	var edits []trustEdit
	add := func(path []string, value any, drop bool) {
		e := trustEdit{path: slices.Clone(path), value: value, drop: drop}
		e.doc = editAt(readDoc(t, encodeDoc(t, base)), e.path, value, drop)
		e.trail = fmt.Sprintf("set /%s to %.80s", strings.Join(path, "/"), encodeDoc(t, value))
		if drop {
			e.trail = "drop /" + strings.Join(path, "/")
		}
		edits = append(edits, e)
	}
	for _, p := range places(base, nil) {
		if len(p.path) > 0 {
			add(p.path, nil, true)
			for _, v := range trustValues(t, p.value) {
				add(p.path, v, false)
			}
		}
		if _, isObject := p.value.(map[string]any); isObject {
			for _, field := range []string{"comment", "Ref", "iid", "tier", "timestamp_keys", "auto_install", "repo", "owner_id"} {
				add(append(slices.Clone(p.path), field), "x", false)
			}
		}
	}
	return edits
}

// trustValues are values to put in place of one: one of each type, and of its own type those
// near what the schemas' bounds are about.
func trustValues(t *testing.T, value any) []any {
	t.Helper()
	texts := []string{`null`, `true`, `1`, `"x"`, `[]`, `{}`}
	var out []any
	switch v := value.(type) {
	case string:
		texts = append(texts, `""`, `" "`, `"1.0.0"`, `"01.0.0"`, `"1.0"`, `"official"`, `"verified"`, `"community"`)
		if _, err := time.Parse(time.RFC3339, v); err == nil {
			texts = append(texts, `"2026-11-31T00:00:00Z"`, `"2099-01-01T00:00:00Z"`)
		}
		out = append(out, v+"\n", " "+v, v+"x", v+strings.Repeat("a", 6000), strings.ToUpper(v), v[:len(v)-1], v+v,
			strings.Repeat("я", 500), strings.Repeat("я", 501), strings.Repeat("я", 2000), strings.Repeat("я", 2001))
	case json.Number:
		texts = append(texts, `0`, `-1`, `1.0`, `1e2`, `3`, `4`, `9007199254740991`, `9007199254740992`, `9223372036854775808`)
	case []any:
		texts = append(texts, `["x"]`, `[{}]`)
		for _, n := range []int{2, 4, 5, 64, 65} {
			out = append(out, slices.Repeat(v[:min(1, len(v))], n))
		}
	case map[string]any:
		texts = append(texts, `{"en": "x"}`, `{"en": ""}`, `{"de": "x"}`, `{"EN": "x", "ru": "x"}`)
		more := maps.Clone(v)
		for i := range 40 {
			more["x"+string(rune('a'+i%26))+string(rune('a'+i/26))] = "x"
		}
		out = append(out, more)
	}
	for _, text := range texts {
		out = append(out, readDoc(t, []byte(text)))
	}
	return out
}

// fieldsWithout are the fields of the schema doc has nothing at, by their pointers.
func fieldsWithout(t *testing.T, s *jsonSchema, doc any) []string {
	t.Helper()
	var missing []string
	var walk func(node, value any, at string)
	walk = func(node, value any, at string) {
		obj, _ := node.(map[string]any)
		if ref, isRef := obj["$ref"].(string); isRef {
			next, err := s.resolve(strings.TrimPrefix(ref, "#"))
			if err != nil {
				t.Fatal(err)
			}
			walk(next, value, at)
		}
		if props, has := obj["properties"].(map[string]any); has {
			fields, _ := value.(map[string]any)
			for _, name := range slices.Sorted(maps.Keys(props)) {
				if _, there := fields[name]; !there {
					missing = append(missing, at+"/"+name)
					continue
				}
				walk(props[name], fields[name], at+"/"+name)
			}
		}
		if items, has := obj["items"]; has {
			list, _ := value.([]any)
			if len(list) == 0 {
				missing = append(missing, at+"/0")
				return
			}
			walk(items, list[len(list)-1], at+"/"+strconv.Itoa(len(list)-1))
		}
	}
	walk(s.root, doc, "")
	return missing
}

// The files the panel and its fixtures name and the codes it refuses an install with are the
// contract's.
func TestPanelTrustNamesAreTheContracts(t *testing.T) {
	c := load(t)
	if v3trust.SignatureSuffix != c.Trust.Signature.Suffix {
		t.Errorf("the suffix is %q, want %q", v3trust.SignatureSuffix, c.Trust.Signature.Suffix)
	}
	if got, want := v3trust.ManifestFile("ab"), strings.ReplaceAll(c.Trust.Documents.Items["manifest"].File, "<sha256>", "ab"); got != want {
		t.Errorf("a manifest is %q, want %q", got, want)
	}
	for name, file := range map[string]string{"catalog_index": v3trusttest.RootFile, "community_index": v3trusttest.RootFile,
		"source_index": v3trusttest.RootFile, "catalog_timestamp": v3trusttest.TimestampFile} {
		if want := c.Trust.Documents.Items[name].File; file != want {
			t.Errorf("%s is %q in the fixtures, want %q", name, file, want)
		}
	}
	for _, code := range []string{v3trust.CodePublisherRevoked, v3trust.CodeAddonRevoked, v3trust.CodeVersionUnsafe, v3trust.CodeCatalogStale} {
		if e, ok := c.Errors.Errors.Get(code); !ok || !slices.Contains(e.Where, "install") {
			t.Errorf("%s is no refusal of an install in errors.yaml", code)
		}
	}
}
