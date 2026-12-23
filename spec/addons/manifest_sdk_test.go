package addonspec

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The panel, the SDK and the CLI read a manifest with sdk/addon-go/manifest, the marketplace
// with a validator of the schema alone. These tests hold the package to the schema as this
// package's own validator reads it.

// manifestFixtures are the manifests sdk/addon-go/manifest is tested on.
const manifestFixtures = "../../testdata/addons-v3/manifests"

// The codes of a refusal and of a form's problems and the limit of a manifest are the contract's.
func TestManifestCodesAreTheContracts(t *testing.T) {
	c := load(t)
	for code, status := range map[string]int{manifest.CodeInvalid: 422, manifest.CodePanelOutdated: 409, manifest.CodeSignature: 403} {
		e, ok := c.Errors.Errors.Get(code)
		if !ok || e.Status != status || !slices.Contains(e.Where, "install") {
			t.Errorf("%s: %+v, want an install refusal with status %d", code, e, status)
		}
	}
	code := regexp.MustCompile(c.Inbox.Problems.Code)
	for _, p := range []string{manifest.ProblemRequired, manifest.ProblemUnknown, manifest.ProblemType, manifest.ProblemEnum,
		manifest.ProblemTooSmall, manifest.ProblemTooBig, manifest.ProblemTooShort, manifest.ProblemTooLong, manifest.ProblemTooFew,
		manifest.ProblemTooMany, manifest.ProblemPattern, manifest.ProblemEmail, manifest.ProblemURL, manifest.ProblemHost,
		manifest.ProblemHTTPS, manifest.ProblemPort, manifest.ProblemTooMuch, manifest.ProblemUnavailable} {
		if !code.MatchString(p) {
			t.Errorf("%q is no code of a problem by inbox.yaml", p)
		}
	}
	if got := c.Trust.Documents.Items["manifest"].MaxBytes; got != manifest.MaxBytes {
		t.Errorf("trust.yaml has a manifest of %d bytes, the package takes %d", got, manifest.MaxBytes)
	}
}

// randomEdits is how many edited manifests the package and the schema are compared on in every
// run, bothWays how many of them at least each has to take, and to refuse. The validator of
// these tests is slow under the race detector; a change of the package's schema.go is worth a
// run with randomEdits in the tens of thousands.
const (
	randomEdits = 200
	bothWays    = 10
)

// What the schema refuses the package refuses, and what the package takes the schema takes,
// but for the optional contributions the package does not know and leaves out (§3.4): for the
// tables of refusals and for manifests a random edit or three away from a valid one.
func TestManifestPackageAgreesWithSchema(t *testing.T) {
	s := parseSchema(t, manifestSchemaFile, load(t).ManifestSchema)
	for _, name := range []string{"schema.json", "rules.json"} {
		for _, c := range manifestCases(t, name) {
			refusedBySchema := len(s.validate(c.doc, "")) > 0
			if name == "schema.json" && !refusedBySchema {
				t.Errorf("%s %s: the schema takes it", name, c.name)
			}
			if _, err := manifest.Parse(encodeDoc(t, c.doc)); err == nil {
				t.Errorf("%s %s: the package takes it", name, c.name)
			}
		}
	}
	edits := newManifestEdits(t)
	counts := map[string]int{}
	for i := range randomEdits {
		doc, trail := edits.next(i)
		m, err := manifest.Parse(encodeDoc(t, doc))
		if err == nil {
			for _, key := range m.Contributes.Unsupported {
				doc = editAt(doc, []string{"contributes", key}, nil, true)
			}
		}
		errs := s.validate(doc, "")
		counts[fmt.Sprintf("schema %t, package %t", len(errs) == 0, err == nil)]++
		if err == nil && len(errs) > 0 {
			t.Fatalf("%s: the package takes what the schema refuses: %q", trail, errs)
		}
		var e *manifest.Error
		if err != nil && !errors.As(err, &e) {
			t.Fatalf("%s: %v is no refusal", trail, err)
		}
	}
	for _, both := range []string{"schema true, package true", "schema false, package false"} {
		if counts[both] < bothWays {
			t.Errorf("%d edits left %s: the edits prove little (%v)", counts[both], both, counts)
		}
	}
}

// docCase is a manifest of a table of refusals.
type docCase struct {
	name string
	doc  any
}

// manifestCases reads a table of testdata/addons-v3/manifests/invalid: a valid manifest, with
// values set and fields dropped at their JSON pointers.
func manifestCases(t *testing.T, name string) []docCase {
	t.Helper()
	var table struct {
		Cases []struct {
			Rule, Name, Base string
			Set              map[string]json.RawMessage
			Drop             []string
		}
	}
	if err := json.Unmarshal(readFile(t, filepath.Join(manifestFixtures, "invalid", name)), &table); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	out := make([]docCase, 0, len(table.Cases))
	for _, c := range table.Cases {
		doc := readDoc(t, readFile(t, filepath.Join(manifestFixtures, "valid", cmp.Or(c.Base, "full")+".json")))
		for _, pointer := range slices.Sorted(maps.Keys(c.Set)) {
			doc = editAt(doc, pointerTokens(pointer), readDoc(t, c.Set[pointer]), false)
		}
		for _, pointer := range c.Drop {
			doc = editAt(doc, pointerTokens(pointer), nil, true)
		}
		out = append(out, docCase{name: c.Rule + c.Name, doc: doc})
	}
	return out
}

func readDoc(t *testing.T, raw []byte) any {
	t.Helper()
	v, err := decodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func encodeDoc(t *testing.T, doc any) []byte {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func pointerTokens(pointer string) []string {
	if pointer == "" {
		return nil
	}
	tokens := strings.Split(pointer[1:], "/")
	for i, token := range tokens {
		tokens[i] = strings.NewReplacer("~1", "/", "~0", "~").Replace(token)
	}
	return tokens
}

// editAt puts value at the place path names in doc, or takes the place out, and returns doc.
func editAt(doc any, path []string, value any, drop bool) any {
	if len(path) == 0 {
		return value
	}
	switch node := doc.(type) {
	case map[string]any:
		if drop && len(path) == 1 {
			delete(node, path[0])
			return node
		}
		node[path[0]] = editAt(node[path[0]], path[1:], value, drop)
	case []any:
		i, err := strconv.Atoi(path[0])
		if err != nil || i >= len(node) {
			return node
		}
		if drop && len(path) == 1 {
			return slices.Delete(node, i, i+1)
		}
		node[i] = editAt(node[i], path[1:], value, drop)
	}
	return doc
}

// manifestEdits makes manifests a few random edits away from the valid fixtures.
type manifestEdits struct {
	t      *testing.T
	bases  [][]byte
	values []any // of every place of the fixtures, and some no place has
	names  []string
}

func newManifestEdits(t *testing.T) *manifestEdits {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(manifestFixtures, "valid", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no valid manifests (%v)", err)
	}
	e := &manifestEdits{t: t}
	names := map[string]bool{"unknown_field": true, "Ref": true}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		e.bases = append(e.bases, raw)
		for _, place := range places(readDoc(t, raw), nil) {
			e.values = append(e.values, place.value)
			if len(place.path) > 0 {
				names[place.path[len(place.path)-1]] = true
			}
		}
	}
	e.names = slices.Sorted(maps.Keys(names))
	for _, text := range []string{`null`, `true`, `false`, `0`, `-1`, `1`, `1.0`, `1e2`, `0.5`, `65536`, `1e400`, `99999999999999999999`,
		`""`, `" "`, `"a"`, `"A"`, `"a.b"`, `"*.a.b"`, `"1GiB"`, `"\u0000"`, `"я"`, `[]`, `[[]]`, `{}`, `{"en": "x"}`, `{"setting": "crm_host"}`} {
		e.values = append(e.values, readDoc(t, []byte(text)))
	}
	return e
}

// next is the i-th edited manifest, the same on every run, with what was done to it.
func (e *manifestEdits) next(i int) (doc any, trail string) {
	rnd := rand.New(rand.NewPCG(3, uint64(i)))
	doc = readDoc(e.t, e.bases[rnd.IntN(len(e.bases))])
	for range 1 + rnd.IntN(3) {
		all := places(doc, nil)
		at := all[rnd.IntN(len(all))].path
		value := readDoc(e.t, encodeDoc(e.t, e.values[rnd.IntN(len(e.values))]))
		switch rnd.IntN(4) {
		case 0:
			doc = editAt(doc, at, nil, true)
			trail += fmt.Sprintf("drop /%s; ", strings.Join(at, "/"))
		case 1: // a new field, or an item of its neighbour's name
			at = append(slices.Clone(at), e.names[rnd.IntN(len(e.names))])
			fallthrough
		default:
			doc = editAt(doc, at, value, false)
			trail += fmt.Sprintf("set /%s to %.60s; ", strings.Join(at, "/"), encodeDoc(e.t, value))
		}
	}
	return doc, trail
}

// place is a value of a document with the way to it.
type place struct {
	path  []string
	value any
}

// places are the values of doc, itself included, in one order.
func places(doc any, path []string) []place {
	out := []place{{path: slices.Clone(path), value: doc}}
	switch node := doc.(type) {
	case map[string]any:
		for _, name := range slices.Sorted(maps.Keys(node)) {
			out = append(out, places(node[name], append(path, name))...)
		}
	case []any:
		for i, item := range node {
			out = append(out, places(item, append(path, strconv.Itoa(i)))...)
		}
	}
	return out
}

// The manifests of the SDK examples and of the author docs read as the panel reads them, a
// piece the docs show inside a manifest of the required fields. What the docs shorten is
// filled in.
func TestManifestExamplesParse(t *testing.T) {
	sdk, err := filepath.Glob(sdkExamples)
	if err != nil || len(sdk) == 0 {
		t.Fatalf("no SDK example manifests at %s (%v)", sdkExamples, err)
	}
	for _, p := range sdk {
		if _, err := manifest.Parse(readFile(t, p)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	s := parseSchema(t, manifestSchemaFile, load(t).ManifestSchema)
	docs, err := filepath.Glob(authorDocs)
	if err != nil || len(docs) == 0 {
		t.Fatalf("no author docs at %s (%v)", authorDocs, err)
	}
	whole, menuHosts := 0, false
	for _, p := range docs {
		for i, m := range jsonBlock.FindAllStringSubmatch(strings.ReplaceAll(string(readFile(t, p)), "\r\n", "\n"), -1) {
			for _, part := range manifestParts(t, s, m[1]) {
				doc := manifestAround(t, part)
				if _, err := manifest.Parse(encodeDoc(t, fillElided(t, doc))); err != nil {
					t.Errorf("%s: %v", blockName(p, i, part.pointer), err)
				}
				if part.pointer == "" {
					whole++
				}
				menuHosts = menuHosts || strings.Contains(m[1], `"menu_hosts"`)
			}
		}
	}
	if whole == 0 || !menuHosts {
		t.Errorf("%d whole manifests in the docs, menu_hosts among the pieces: %t", whole, menuHosts)
	}
}

// manifestAround is a whole manifest with the piece the docs show at its place.
func manifestAround(t *testing.T, part manifestPart) any {
	t.Helper()
	if part.pointer == "" {
		return part.value
	}
	doc := minimalManifest(t, "local/example")
	switch part.pointer {
	case "/$defs/permission":
		doc["permissions"] = []any{part.value}
	case "/$defs/settingField":
		doc["settings"] = map[string]any{"type": "object", "properties": map[string]any{"field": part.value}}
	default:
		doc[strings.TrimPrefix(part.pointer, "/properties/")] = part.value
	}
	return doc
}

// fillElided writes out the values the docs shorten with the elision mark.
func fillElided(t *testing.T, doc any) any {
	t.Helper()
	switch node := doc.(type) {
	case map[string]any:
		for name, value := range node {
			node[name] = fillElided(t, value)
		}
	case []any:
		for i, item := range node {
			node[i] = fillElided(t, item)
		}
	case string:
		head, _, cut := strings.Cut(node, elision)
		const digestLength = len("sha256:") + 64
		switch {
		case !cut:
		case strings.HasPrefix(head, "sha256:"):
			return head + strings.Repeat("0", digestLength-len(head))
		case strings.HasPrefix(head, "ed25519:"):
			return exampleKey
		default:
			t.Errorf("%q: how to write it out?", node)
		}
	}
	return doc
}
