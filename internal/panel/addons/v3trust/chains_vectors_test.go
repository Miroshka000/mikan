package v3trust_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

var updateVectors = flag.Bool("update-vectors", false, "write testdata/addons-v3/chains.json and marketplace.json anew")

// vectorsFile is testdata/addons-v3/chains.json, which the host's tests run too.
var vectorsFile = filepath.Join("..", "..", "..", "..", "testdata", "addons-v3", "chains.json")

const vectorsComment = "The verdicts of the panel (internal/panel/addons/v3trust) and of the host (installer/src/addon/v3/trust) on one chain of trust (spec §2.4-§2.7), which have to be the same. A case has what want.json would give the host for the version: docs, the documents of the chain with those of the catalog and the registry that have a say on it, and the manifest, each a text of documents by the sha256 of it. The keys are origins, those of the build and of the source, unless the case has its own; seen is what was taken before, by its place. now is unix seconds. installed: the build runs on the server already, and only what is revoked counts. verdict is «ok» and the key that signed the manifest; «document», the kind and what is wrong with it; «refused», the code of errors.yaml and its value; or «unlisted». Written by go test ./internal/panel/addons/v3trust -run TestHostVectors -update-vectors."

// chainVectors is chains.json.
type chainVectors struct {
	Comment   string                  `json:"_comment"`
	Origins   map[string]vectorOrigin `json:"origins"`
	Documents map[string]string       `json:"documents"`
	Cases     []vectorCase            `json:"cases"`
}

type vectorOrigin struct {
	Key       string `json:"key"`
	Publisher string `json:"publisher,omitempty"`
	SeqFloor  int64  `json:"seq_floor,omitempty"`
}

type vectorSeen struct {
	Key    string `json:"key"`
	Seq    int64  `json:"seq"`
	SHA256 string `json:"sha256"`
}

type vectorDoc struct {
	Doc    string `json:"doc"`
	SHA256 string `json:"sha256"`
	Sig    string `json:"sig,omitempty"`
}

type vectorCase struct {
	Name      string                  `json:"name"`
	Kind      v3auth.SourceKind       `json:"kind"`
	Ref       string                  `json:"ref"`
	Version   string                  `json:"version"`
	Now       int64                   `json:"now"`
	Installed bool                    `json:"installed,omitempty"`
	Origins   map[string]vectorOrigin `json:"origins,omitempty"`
	Seen      map[string]vectorSeen   `json:"seen,omitempty"`
	Docs      []vectorDoc             `json:"docs"`
	Manifest  string                  `json:"manifest"`
	Verdict   string                  `json:"verdict"`

	bodies map[string][]byte
	keys   map[string]vectorOrigin // the origins of its file
}

// The places of what was seen: a root by its origin, and the catalog's freshness.
const stampPlace = "timestamp"

// vectorOrigins are the origins of the fixtures.
func vectorOrigins() map[string]vectorOrigin {
	out := map[string]vectorOrigin{}
	for name, r := range releases() {
		o := vectorOrigin{Key: v3trusttest.KeyText(r.Key)}
		if r.Publisher != nil {
			o.Publisher = v3trusttest.KeyText(r.Publisher)
		}
		out[name] = o
	}
	return out
}

// add puts a document of the case among its bodies, the first of its kind or a further one.
func (c *vectorCase) add(name string, body, sig []byte) {
	sum := v3trusttest.SHA256(body)
	c.bodies[sum] = body
	c.Docs = append(c.Docs, vectorDoc{Doc: name, SHA256: sum, Sig: strings.TrimSpace(string(sig))})
}

func (c *vectorCase) doc(name string) *vectorDoc {
	i := slices.IndexFunc(c.Docs, func(d vectorDoc) bool { return d.Doc == name })
	return &c.Docs[i]
}

// swap gives the first document of a kind other bytes and leaves its signature.
func (c *vectorCase) swap(name string, change func(b []byte) []byte) {
	d := c.doc(name)
	body := change(bytes.Clone(c.bodies[d.SHA256]))
	d.SHA256 = v3trusttest.SHA256(body)
	c.bodies[d.SHA256] = body
}

// dropLast takes away the last document of a kind.
func (c *vectorCase) dropLast(name string) {
	for i, d := range slices.Backward(c.Docs) {
		if d.Doc == name {
			c.Docs = slices.Delete(c.Docs, i, i+1)
			return
		}
	}
}

func (c *vectorCase) drop(name string) {
	c.Docs = slices.DeleteFunc(c.Docs, func(d vectorDoc) bool { return d.Doc == name })
}

// addChain gives the case the documents of r for ref: its root, the freshness of the catalog and, of
// an addon it has, the doc and the publisher's.
func (c *vectorCase) addChain(r v3trusttest.Release, ref string) {
	c.addFiles(r.Kind, r.Files(), ref)
}

// addFiles is addChain of the files an origin has published.
func (c *vectorCase) addFiles(kind v3auth.SourceKind, files map[string][]byte, ref string) {
	sig := func(file string) []byte { return files[file+v3trust.SignatureSuffix] }
	c.add(v3trust.Origin{Kind: kind}.Document(), files[v3trusttest.RootFile], sig(v3trusttest.RootFile))
	if stamp := files[v3trusttest.TimestampFile]; stamp != nil {
		c.add("catalog_timestamp", stamp, sig(v3trusttest.TimestampFile))
	}
	ns, name, _ := strings.Cut(ref, "/")
	body := files["addon."+ns+"."+name+".json"]
	if body == nil {
		return
	}
	c.add("addon_doc", body, nil)
	if publisher := files["publisher."+ns+".json"]; publisher != nil {
		c.add("publisher_doc", publisher, nil)
	}
	if c.Kind != kind || c.Manifest != "" {
		return
	}
	var listed struct {
		Versions []struct {
			Version string `json:"version"`
			SHA256  string `json:"manifest_sha256"`
		} `json:"versions"`
	}
	_ = json.Unmarshal(body, &listed) // a doc of a case may be broken
	for i, v := range listed.Versions {
		if file := files[v3trust.ManifestFile(v.SHA256)]; file != nil && (i == 0 || v.Version == c.Version) {
			c.Manifest = v3trusttest.SHA256(file)
			c.bodies[c.Manifest] = file
		}
	}
}

// chainOf is the chain of one place as the case has it: the root with the freshness, and its docs.
type chainOf struct {
	c     vectorCase
	index *v3trust.Index
}

func (c vectorCase) origin(name string) v3trust.Origin {
	from, has := c.Origins[name]
	if !has {
		from = c.keys[name]
	}
	o := v3trust.Origin{Kind: v3auth.SourceKind(name), SeqFloor: from.SeqFloor}
	o.Key, _ = addontrust.ParsePublisherKey(from.Key)
	if from.Publisher != "" {
		o.Publisher, _ = addontrust.ParsePublisherKey(from.Publisher)
	}
	return o
}

func (c vectorCase) seenAt(place string) v3trust.Seen { return v3trust.Seen(c.Seen[place]) }

func (c vectorCase) signed(name string) (body, sig []byte, has bool) {
	for _, d := range c.Docs {
		if d.Doc == name {
			return c.bodies[d.SHA256], []byte(d.Sig), true
		}
	}
	return nil, nil, false
}

// open reads the root of an origin; nil when the case has none.
func (c vectorCase) open(kind v3auth.SourceKind) (*chainOf, error) {
	o, now := c.origin(string(kind)), time.Unix(c.Now, 0)
	body, sig, has := c.signed(o.Document())
	if !has {
		return nil, nil
	}
	root, err := v3trust.VerifyRoot(o, body, sig, c.seenAt(string(kind)), now)
	if err != nil {
		return nil, err
	}
	x := &v3trust.Index{Root: root, Docs: map[string]*v3trust.Document{}}
	if body, sig, has := c.signed("catalog_timestamp"); has && kind == v3auth.SourceCatalog {
		if x.Timestamp, err = v3trust.VerifyTimestamp(root, body, sig, c.seenAt(stampPlace), now); err != nil {
			return nil, err
		}
	}
	return &chainOf{c, x}, nil
}

// held is the document another one names by its sha256: that one, else another of its kind, which the
// sha256 is not of.
func (c vectorCase) held(name, sha256 string) (body []byte, has bool) {
	for _, d := range c.Docs {
		if d.Doc == name && d.SHA256 == sha256 {
			return c.bodies[sha256], true
		}
	}
	body, _, has = c.signed(name)
	return body, has
}

// read reads the doc of ref and its publisher's. Without the latter the doc stays as it is.
func (x *chainOf) read(ref string) error {
	entry, _ := x.index.Root.Entry(ref)
	body, has := x.c.held("addon_doc", entry.DocSHA256)
	if !has {
		return missing("addon_doc")
	}
	doc, err := v3trust.VerifyDocument(x.index.Root, ref, body)
	if err != nil {
		return err
	}
	x.index.Docs[ref] = doc
	if doc.PublisherDoc == "" {
		return nil
	}
	body, has = x.c.held("publisher_doc", doc.PublisherSHA256)
	if !has {
		return missing("publisher_doc")
	}
	whole, err := v3trust.VerifyPublisher(doc, body, time.Unix(x.c.Now, 0))
	if err != nil {
		return err
	}
	x.index.Docs[ref] = whole
	return nil
}

func missing(document string) error {
	return &v3trust.DocumentError{Document: document, Err: v3trust.ErrIncomplete}
}

// speak reads what the catalog and the registry have to say of the version besides its own origin. A
// doc they list and the case does not have is left out: InstallVerdict and CheckPin say that it is
// missing, and CheckPin that a publisher's is.
func (c vectorCase) speak(kind v3auth.SourceKind) (*v3trust.Index, error) {
	x, err := c.open(kind)
	if x == nil || err != nil {
		return nil, err
	}
	refs := []string{}
	if _, listed := x.index.Root.Entry(c.Ref); listed {
		refs = append(refs, c.Ref)
	}
	if kind == v3auth.SourceRegistry {
		ns, _, _ := strings.Cut(c.Ref, "/")
		for _, e := range x.index.Root.Namespace(ns) {
			refs = append(refs, e.Ref)
		}
	}
	for _, ref := range refs {
		err := x.read(ref)
		if err != nil && x.index.Docs[ref] == nil && !errors.Is(err, v3trust.ErrHash) && !errors.Is(err, v3trust.ErrIncomplete) {
			return nil, err
		}
	}
	return x.index, nil
}

// speakers are the origins besides kind whose documents have a say on what came from it.
func speakers(kind v3auth.SourceKind) []v3auth.SourceKind {
	switch kind {
	case v3auth.SourceRegistry:
		return []v3auth.SourceKind{v3auth.SourceCatalog}
	case v3auth.SourceThirdParty:
		return []v3auth.SourceKind{v3auth.SourceCatalog, v3auth.SourceRegistry}
	}
	return nil
}

// judge is the panel's verdict on the case, by the steps of v3index.Lookup and of an install.
func (c vectorCase) judge() (v3trust.Verified, error) {
	own, err := c.open(c.Kind)
	if err != nil {
		return v3trust.Verified{}, err
	}
	if own == nil {
		return v3trust.Verified{}, missing(c.origin(string(c.Kind)).Document())
	}
	now := time.Unix(c.Now, 0)
	if err := own.index.CheckFresh(now); err != nil {
		return v3trust.Verified{}, err
	}
	if _, listed := own.index.Root.Entry(c.Ref); !listed {
		return v3trust.Verified{}, v3trust.ErrNotListed
	}
	if err := own.read(c.Ref); err != nil {
		return v3trust.Verified{}, err
	}
	v, err := v3trust.Link(own.index.Docs[c.Ref], c.Version, c.bodies[c.Manifest])
	if err != nil {
		return v, err
	}
	indexes := []*v3trust.Index{own.index}
	var catalog *v3trust.Index
	for _, kind := range speakers(c.Kind) {
		x, err := c.speak(kind)
		if err != nil {
			return v, err
		}
		if x == nil {
			continue
		}
		indexes = append(indexes, x)
		switch kind {
		case v3auth.SourceCatalog:
			catalog = x
		case v3auth.SourceRegistry:
			if err := v3trust.CheckPin(v, x, catalog); err != nil {
				return v, err
			}
		}
	}
	return v, refusalOf(v3trust.InstallVerdict(v.Build(), now, indexes...))
}

func refusalOf(d v3trust.Decision, err error) error {
	if refused := d.Refusal(); refused != nil {
		return refused
	}
	return err
}

// judgeInstalled is the verdict on a build that runs already, as the panel's scanner gives it: what
// does not read, is out of date or is missing says nothing.
func (c vectorCase) judgeInstalled() error {
	var indexes []*v3trust.Index
	for _, kind := range append([]v3auth.SourceKind{c.Kind}, speakers(c.Kind)...) {
		if x, err := c.speak(kind); err == nil && x != nil {
			indexes = append(indexes, x)
		}
	}
	b := v3trust.Build{Kind: c.Kind, Ref: c.Ref, Version: c.Version}
	if m, err := manifest.Parse(c.bodies[c.Manifest]); err == nil && m.Publisher != nil {
		key, _ := addontrust.ParsePublisherKey(m.Publisher.Key)
		b.SignerFP = addontrust.Fingerprint(key)
	}
	d, _ := v3trust.Verdict(b, time.Unix(c.Now, 0), indexes...)
	return d.Refusal()
}

var faultNames = map[error]string{
	v3trust.ErrSignature: "signature", v3trust.ErrFormat: "format", v3trust.ErrMalformed: "malformed", v3trust.ErrRolledBack: "rolled_back",
	v3trust.ErrTerm: "term", v3trust.ErrHash: "hash", v3trust.ErrOtherRoot: "other_root", v3trust.ErrIncomplete: "incomplete",
}

// verdict is what the panel says of the case, as the file has it.
func (c vectorCase) verdict(t *testing.T) string {
	t.Helper()
	var v v3trust.Verified
	var err error
	if c.Installed {
		err = c.judgeInstalled()
	} else {
		v, err = c.judge()
	}
	var broken *v3trust.DocumentError
	var refused *spec.InstallError
	switch {
	case err == nil:
		return strings.TrimSpace("ok " + v.PublisherFP)
	case errors.Is(err, v3trust.ErrNotListed):
		return "unlisted"
	case errors.As(err, &refused):
		return strings.TrimSpace("refused " + refused.Code + " " + refused.Value)
	case errors.As(err, &broken):
		return "document " + broken.Document + " " + faultNames[broken.Err]
	}
	t.Fatalf("%s: %v", c.Name, err)
	return ""
}

// Every case has the verdict its test expects of it, and the file for the host's tests has them all.
func TestHostVectors(t *testing.T) {
	file := chainVectors{Comment: vectorsComment, Origins: vectorOrigins()}
	holdVectors(t, vectorsFile, file, vectorCases())
}

// holdVectors wants each case to have its verdict and the file at path to have them all.
func holdVectors(t *testing.T, path string, file chainVectors, cases []vectorCase) {
	t.Helper()
	file.Documents = map[string]string{}
	names := map[string]bool{}
	for _, c := range cases {
		c.keys = file.Origins
		got := c.verdict(t)
		if got != c.Verdict && (c.Verdict != "ok" || !strings.HasPrefix(got, "ok")) {
			t.Errorf("%s: %s, want %s", c.Name, got, c.Verdict)
		}
		if names[c.Name] {
			t.Errorf("two cases are called %q", c.Name)
		}
		names[c.Name], c.Verdict = true, got
		for _, sum := range append([]string{c.Manifest}, docsOf(c)...) {
			file.Documents[sum] = string(c.bodies[sum])
		}
		file.Cases = append(file.Cases, c)
	}
	var want bytes.Buffer
	enc := json.NewEncoder(&want)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(file); err != nil {
		t.Fatal(err)
	}
	if *updateVectors && !t.Failed() {
		if err := os.WriteFile(path, want.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	have, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(have, want.Bytes()) {
		t.Errorf("%s is stale: run go test ./internal/panel/addons/v3trust -run %s -update-vectors", filepath.Base(path), t.Name())
	}
}

func docsOf(c vectorCase) []string {
	sums := make([]string, len(c.Docs))
	for i, d := range c.Docs {
		sums[i] = d.SHA256
	}
	return sums
}

// vector is a case as the tables below write it: a version of a fixture, and what is changed.
type vector struct {
	name string
	// of is the version: its origin and its ref and version.
	of      target
	verdict string
	// own, catalog and registry change what an origin publishes. The catalog's documents are given for
	// an addon of another origin, and the registry's for one of a source, when their field is set.
	own, catalog, registry func(r *v3trusttest.Release)
	// tweak changes the case once the documents are made.
	tweak func(c *vectorCase)
}

type target struct {
	kind         v3auth.SourceKind
	ref, version string
}

var (
	telegram  = target{v3auth.SourceCatalog, v3trusttest.Telegram, "3.0.2"}
	yookassa  = target{v3auth.SourceCatalog, v3trusttest.YooKassa, "3.0.0"}
	referrals = target{v3auth.SourceRegistry, v3trusttest.Referrals, "1.4.0"}
	notes     = target{v3auth.SourceRegistry, v3trusttest.Notes, "2.0.0"}
	tools     = target{v3auth.SourceThirdParty, v3trusttest.Tools, "0.2.0"}
	shared    = target{v3auth.SourceThirdParty, v3trusttest.Referrals, "1.4.1"}
)

func (v vector) build() vectorCase {
	c := vectorCase{Name: v.name, Kind: v.of.kind, Ref: v.of.ref, Version: v.of.version, Now: now.Unix(), Verdict: v.verdict, bodies: map[string][]byte{}}
	add := func(kind v3auth.SourceKind, change func(r *v3trusttest.Release)) {
		r := releases()[string(kind)]
		if change != nil {
			change(&r)
		}
		c.addChain(r, c.Ref)
	}
	add(c.Kind, v.own)
	if v.catalog != nil {
		add(v3auth.SourceCatalog, v.catalog)
	}
	if v.registry != nil {
		add(v3auth.SourceRegistry, v.registry)
	}
	if v.tweak != nil {
		v.tweak(&c)
	}
	return c
}

func asPublished(*v3trusttest.Release) {}

func (t target) at(version string) target { t.version = version; return t }

func vectorCases() []vectorCase {
	var cases []vectorCase
	for _, table := range [][]vector{goodVectors(), rootVectors(), stampVectors(), docVectors(), rotationVectors(), linkVectors(), pinVectors(), verdictVectors(), installedVectors(), formVectors()} {
		for _, v := range table {
			cases = append(cases, v.build())
		}
	}
	return cases
}

func goodVectors() []vector {
	vectors := []vector{
		{name: "the catalog's own", of: telegram, verdict: "ok"},
		{name: "signed by the key before the rotation", of: telegram.at("3.0.1"), verdict: "ok"},
		{name: "a payment provider of the catalog", of: yookassa, verdict: "ok"},
		{name: "signed by the first of three keys", of: referrals.at("1.2.0"), verdict: "ok"},
		{name: "signed by the second of three keys", of: referrals.at("1.3.0"), verdict: "ok"},
		{name: "signed by the last of three keys", of: referrals, verdict: "ok"},
		{name: "a publisher of one key", of: notes, verdict: "ok"},
		{name: "a source's", of: tools, verdict: "ok"},
		{name: "a source's, by the catalog and the registry", of: tools, verdict: "ok", catalog: asPublished, registry: asPublished},
		{name: "a source's in the namespace of the registry", of: shared, verdict: "ok", catalog: asPublished, registry: asPublished},
		{name: "the registry's, by the catalog", of: notes, verdict: "ok", catalog: asPublished},
		{name: "the registry calls it verified", of: notes, verdict: "ok", own: func(r *v3trusttest.Release) { r.Addons[1].Tier = "verified" }},
	}
	return vectors
}

// roots are the version each origin's root is tried with, and the name of the root.
var roots = map[string]target{"catalog_index": telegram, "community_index": notes, "source_index": tools}

func rootVectors() []vector {
	var vectors []vector
	for _, document := range slices.Sorted(maps.Keys(roots)) {
		of := roots[document]
		name, term := string(of.kind), map[string]int{"catalog_index": 180, "community_index": 7, "source_index": 30}[document]
		key := releases()[name].Key
		add := func(what, verdict string, own func(r *v3trusttest.Release), tweak func(c *vectorCase)) {
			vectors = append(vectors, vector{name: name + ": " + what, of: of, verdict: verdict, own: own, tweak: tweak})
		}
		resign := func(ctx addontrust.Context) func(c *vectorCase) {
			return func(c *vectorCase) { d := c.doc(document); d.Sig = v3trusttest.SigText(ctx, key, c.bodies[d.SHA256]) }
		}
		see := func(mark func(sum string) vectorSeen) func(c *vectorCase) {
			return func(c *vectorCase) { c.Seen = map[string]vectorSeen{name: mark(c.doc(document).SHA256)} }
		}
		fp, seq := v3trusttest.Fingerprint(key), releases()[name].Seq
		add("signed by another key", "document "+document+" signature", func(r *v3trusttest.Release) { r.Key = v3trusttest.Key("somebody") }, nil)
		add("signed as a manifest", "document "+document+" signature", nil, resign(addontrust.ContextManifest))
		add("no signature", "document "+document+" signature", nil, func(c *vectorCase) { c.doc(document).Sig = "" })
		add("changed after the signature", "document "+document+" signature", nil, func(c *vectorCase) {
			c.swap(document, func(b []byte) []byte { return append(b, '\n') })
		})
		add("none", "document "+document+" incomplete", nil, func(c *vectorCase) { c.drop(document) })
		add("the same one again", "ok", nil, see(func(sum string) vectorSeen { return vectorSeen{fp, seq, sum} }))
		add("a newer one", "ok", nil, see(func(string) vectorSeen { return vectorSeen{fp, seq - 1, v3trusttest.SHA256(nil)} }))
		add("an older one", "document "+document+" rolled_back", nil, see(func(string) vectorSeen { return vectorSeen{fp, seq + 1, v3trusttest.SHA256(nil)} }))
		add("another of the same seq", "document "+document+" rolled_back", nil, see(func(string) vectorSeen { return vectorSeen{fp, seq, v3trusttest.SHA256(nil)} }))
		add("an older one of a new key", "ok", nil, see(func(string) vectorSeen {
			return vectorSeen{v3trusttest.Fingerprint(v3trusttest.Key("the key before")), 1<<53 - 1, v3trusttest.SHA256(nil)}
		}))
		floor := func(floor int64) func(c *vectorCase) {
			return func(c *vectorCase) {
				o := vectorOrigins()[name]
				o.SeqFloor = floor
				c.Origins = map[string]vectorOrigin{name: o}
			}
		}
		add("at the floor of the build", "ok", nil, floor(seq))
		add("below the floor of the build", "document "+document+" rolled_back", nil, floor(seq+1))
		expires := func(at time.Time) func(r *v3trusttest.Release) {
			return func(r *v3trusttest.Release) { r.Expires = at }
		}
		add("at the end of its term", "ok", expires(now.AddDate(0, 0, term).Add(skew)), nil)
		add("past its term", "document "+document+" term", expires(now.AddDate(0, 0, term).Add(skew+time.Second)), nil)
		add("ended within the hour of the clock", "ok", expires(now.Add(-skew)), nil)
		add("ended", "refused catalog_stale "+document, expires(now.Add(-skew-time.Second)), nil)
		format := func(value any) func(r *v3trusttest.Release) {
			return editing(document, "", func(d v3trusttest.Doc) { d["format"] = value })
		}
		add("of another format", "document "+document+" format", format(4), nil)
		add("a format in other words", "document "+document+" format", format("3"), nil)
		add("the ref is not listed", "unlisted", func(r *v3trusttest.Release) {
			i := slices.IndexFunc(r.Addons, func(a v3trusttest.Addon) bool { return a.Ref == of.ref })
			r.Addons = slices.Delete(slices.Clone(r.Addons), i, i+1)
		}, func(c *vectorCase) { c.Manifest = v3trusttest.SHA256(nil); c.bodies[c.Manifest] = nil })
	}
	return vectors
}

// editing changes a document of a release before it is hashed and signed.
func editing(kind, id string, change func(d v3trusttest.Doc)) func(r *v3trusttest.Release) {
	return func(r *v3trusttest.Release) { *r = edited(*r, kind, id, change) }
}

func stampVectors() []vector {
	const document = "catalog_timestamp"
	r := v3trusttest.Catalog(now)
	fp := v3trusttest.Fingerprint(r.Timestamp.Key)
	stamp := func(change func(s *v3trusttest.Timestamp)) func(r *v3trusttest.Release) {
		return func(r *v3trusttest.Release) { change(&r.Timestamp) }
	}
	seen := func(key string, seq int64, sum string) func(c *vectorCase) {
		return func(c *vectorCase) { c.Seen = map[string]vectorSeen{stampPlace: {key, seq, sum}} }
	}
	other := v3trusttest.SHA256(nil)
	ahead := now.Add(skew).Unix()
	var vectors []vector
	for _, v := range []vector{
		{name: "none", verdict: "refused catalog_stale " + document, tweak: func(c *vectorCase) { c.drop(document) }},
		{name: "signed by the key of the root", verdict: "document " + document + " signature", tweak: func(c *vectorCase) {
			d := c.doc(document)
			d.Sig = v3trusttest.SigText(addontrust.ContextCatalogTimestamp, r.Key, c.bodies[d.SHA256])
		}},
		{name: "signed as a root", verdict: "document " + document + " signature", tweak: func(c *vectorCase) {
			d := c.doc(document)
			d.Sig = v3trusttest.SigText(addontrust.ContextCatalogIndex, r.Timestamp.Key, c.bodies[d.SHA256])
		}},
		{name: "of another root", verdict: "document " + document + " other_root", own: editing(document, "", func(d v3trusttest.Doc) { d["index_sha256"] = other })},
		{name: "of a root of another seq", verdict: "document " + document + " other_root", own: editing(document, "", func(d v3trusttest.Doc) { d["index_seq"] = 1 })},
		{name: "older than the one before", verdict: "document " + document + " rolled_back", tweak: seen(fp, r.Timestamp.Seq+1, other)},
		{name: "another of the same second", verdict: "document " + document + " rolled_back", tweak: seen(fp, r.Timestamp.Seq, other)},
		{name: "of a new key", verdict: "ok", tweak: seen(v3trusttest.Fingerprint(v3trusttest.Key("the key before")), 1<<53-1, other)},
		{name: "an hour ahead of the clock", verdict: "ok", own: stamp(func(s *v3trusttest.Timestamp) { s.Seq = ahead })},
		{name: "further ahead of the clock", verdict: "document " + document + " term", own: stamp(func(s *v3trusttest.Timestamp) { s.Seq = ahead + 1 })},
		{name: "past its term", verdict: "document " + document + " term", own: stamp(func(s *v3trusttest.Timestamp) { s.Expires = now.AddDate(0, 0, 7).Add(skew + time.Second) })},
		{name: "ended", verdict: "refused catalog_stale " + document, own: stamp(func(s *v3trusttest.Timestamp) { s.Expires = now.Add(-skew - time.Second) })},
		{name: "of another format", verdict: "document " + document + " format", own: editing(document, "", func(d v3trusttest.Doc) { d["format"] = 2 })},
		{name: "a seq of none", verdict: "document " + document + " malformed", own: editing(document, "", func(d v3trusttest.Doc) { d["seq"] = 0 })},
		{name: "a hash in capitals", verdict: "document " + document + " malformed", own: editing(document, "", func(d v3trusttest.Doc) {
			d["index_sha256"] = strings.ToUpper(d["index_sha256"].(string))
		})},
	} {
		v.name, v.of = "freshness: "+v.name, telegram
		vectors = append(vectors, v)
	}
	return vectors
}

func docVectors() []vector {
	broken := func(b []byte) []byte { return append(b, '\n') }
	return []vector{
		{name: "doc: other bytes than the root names", of: notes, verdict: "document addon_doc hash", tweak: func(c *vectorCase) { c.swap("addon_doc", broken) }},
		{name: "doc: none", of: notes, verdict: "document addon_doc incomplete", tweak: func(c *vectorCase) { c.drop("addon_doc") }},
		{name: "doc: of another addon", of: notes, verdict: "document addon_doc malformed", own: editing("addon_doc", v3trusttest.Notes, func(d v3trusttest.Doc) { d["ref"] = "beta/other" })},
		{name: "doc: of another format", of: notes, verdict: "document addon_doc format", own: editing("addon_doc", v3trusttest.Notes, func(d v3trusttest.Doc) { d["format"] = 1 })},
		{name: "doc: the version is not listed", of: notes.at("9.9.9"), verdict: "unlisted"},
		{name: "publisher: other bytes than the doc names", of: referrals, verdict: "document publisher_doc hash", tweak: func(c *vectorCase) { c.swap("publisher_doc", broken) }},
		{name: "publisher: none", of: referrals, verdict: "document publisher_doc incomplete", tweak: func(c *vectorCase) { c.drop("publisher_doc") }},
	}
}

func rotationVectors() []vector {
	const document = "publisher_rotate"
	rotate := func(i string, change func(d v3trusttest.Doc)) func(r *v3trusttest.Release) {
		return editing(document, "acme@"+i, change)
	}
	publisher := func(change func(rotations []v3trusttest.Doc, d v3trusttest.Doc)) func(r *v3trusttest.Release) {
		return editing("publisher_doc", "acme", func(d v3trusttest.Doc) { change(d["rotations"].([]v3trusttest.Doc), d) })
	}
	fp := func(name string) string { return v3trusttest.Fingerprint(v3trusttest.Key(name)) }
	key := func(name string) string { return v3trusttest.KeyText(v3trusttest.Key(name)) }
	other := v3trusttest.SigText(addontrust.ContextPublisherRotate, v3trusttest.Key("acme"), []byte("{}"))
	var vectors []vector
	for _, v := range []vector{
		{name: "forged by another key", verdict: "document publisher_rotate signature", own: publisher(func(r []v3trusttest.Doc, _ v3trusttest.Doc) { r[1]["sig"] = other })},
		{name: "the first is forged, and the version is of the first key", of: referrals.at("1.2.0"), verdict: "refused publisher_mismatch",
			own: publisher(func(r []v3trusttest.Doc, _ v3trusttest.Doc) { r[0]["sig"] = other })},
		{name: "the first is forged, and the version is of the last key", verdict: "ok",
			own: publisher(func(r []v3trusttest.Doc, _ v3trusttest.Doc) { r[0]["sig"] = other })},
		{name: "a signature of another form", verdict: "document publisher_rotate signature", own: publisher(func(r []v3trusttest.Doc, _ v3trusttest.Doc) { r[1]["sig"] = "x" })},
		{name: "not base64", verdict: "document publisher_rotate malformed", own: publisher(func(r []v3trusttest.Doc, _ v3trusttest.Doc) { r[1]["doc"] = "x" })},
		{name: "base64 of several lines", verdict: "document publisher_rotate malformed", own: publisher(func(r []v3trusttest.Doc, _ v3trusttest.Doc) { r[1]["doc"] = "\n" + r[1]["doc"].(string) })},
		{name: "of another format", verdict: "document publisher_rotate format", own: rotate("1", func(d v3trusttest.Doc) { d["format"] = 2 })},
		{name: "of another publisher", verdict: "document publisher_rotate malformed", own: rotate("1", func(d v3trusttest.Doc) { d["ns"] = "beta" })},
		{name: "a seq that does not grow", verdict: "document publisher_rotate malformed", own: rotate("1", func(d v3trusttest.Doc) { d["seq"] = 1 })},
		{name: "from a key that is not the one before", verdict: "document publisher_rotate malformed", own: rotate("1", func(d v3trusttest.Doc) { d["old_fp"] = fp("acme") })},
		{name: "back to a key before", verdict: "document publisher_rotate malformed", own: rotate("1", func(d v3trusttest.Doc) { d["new_key"] = key("acme 2") })},
		{name: "from ahead of the clock", verdict: "document publisher_rotate term", own: rotate("1", func(d v3trusttest.Doc) { d["at"] = v3trusttest.Time(now.Add(skew + time.Second)) })},
		{name: "a fingerprint of another form", verdict: "document publisher_rotate malformed", own: rotate("0", func(d v3trusttest.Doc) { d["old_fp"] = "SHA256:x" })},
		{name: "leads to another key than the doc's", verdict: "document publisher_doc malformed", own: publisher(func(r []v3trusttest.Doc, d v3trusttest.Doc) { d["rotations"] = r[:1] })},
		{name: "of a doc of another publisher", verdict: "document publisher_doc malformed", own: publisher(func(_ []v3trusttest.Doc, d v3trusttest.Doc) { d["ns"] = "beta" })},
		{name: "of a doc of another key", verdict: "document publisher_doc malformed", own: publisher(func(_ []v3trusttest.Doc, d v3trusttest.Doc) { d["key"] = key("beta") })},
		{name: "no list of them", verdict: "document publisher_doc malformed", own: publisher(func(_ []v3trusttest.Doc, d v3trusttest.Doc) { delete(d, "rotations") })},
		{name: "more than 64", verdict: "document publisher_doc malformed", own: publisher(func(r []v3trusttest.Doc, d v3trusttest.Doc) {
			d["rotations"] = slices.Repeat([]v3trusttest.Doc{{"doc": "", "sig": ""}}, 65)
		})},
		{name: "of a doc of another format", verdict: "document publisher_doc format", own: publisher(func(_ []v3trusttest.Doc, d v3trusttest.Doc) { d["format"] = 2 })},
		{name: "none leads to the signer", verdict: "refused publisher_mismatch", of: referrals.at("1.2.0"),
			own: publisher(func(_ []v3trusttest.Doc, d v3trusttest.Doc) { d["rotations"] = []v3trusttest.Doc{} })},
	} {
		if v.of == (target{}) {
			v.of = referrals
		}
		v.name = "rotation: " + v.name
		vectors = append(vectors, v)
	}
	return vectors
}

func linkVectors() []vector {
	beta := v3trusttest.Key("beta")
	manifestOf := func(change func(d v3trusttest.Doc)) func(r *v3trusttest.Release) {
		return editing("manifest", v3trusttest.Notes+"@2.0.0", change)
	}
	listed := func(change func(version v3trusttest.Doc)) func(r *v3trusttest.Release) {
		return editing("addon_doc", v3trusttest.Notes, func(d v3trusttest.Doc) { change(d["versions"].([]v3trusttest.Doc)[2]) })
	}
	body := v3trusttest.Write(v3trusttest.Manifest(v3trusttest.Notes, "2.0.0", beta))
	digest := v3trusttest.Digest(v3trusttest.Notes, "1.0.0")
	pinned := func(publisher string) func(c *vectorCase) {
		return func(c *vectorCase) {
			o := vectorOrigins()["catalog"]
			o.Publisher = publisher
			c.Origins = map[string]vectorOrigin{"catalog": o}
		}
	}
	var vectors []vector
	for _, v := range []vector{
		{name: "other bytes than the doc names", verdict: "document manifest hash", tweak: func(c *vectorCase) {
			b := append(bytes.Clone(c.bodies[c.Manifest]), '\n')
			c.Manifest = v3trusttest.SHA256(b)
			c.bodies[c.Manifest] = b
		}},
		{name: "of another addon of the author", verdict: "refused manifest_invalid /ref", own: manifestOf(func(d v3trusttest.Doc) { d["ref"] = "beta/other" })},
		{name: "of another version", verdict: "refused manifest_invalid /version", own: manifestOf(func(d v3trusttest.Doc) { d["version"] = "2.0.1" })},
		{name: "of another image", verdict: "refused manifest_invalid /runtime/digest", own: manifestOf(func(d v3trusttest.Doc) { d["runtime"].(v3trusttest.Doc)["digest"] = digest })},
		{name: "another digest in the doc", verdict: "refused manifest_invalid /runtime/digest", own: listed(func(v v3trusttest.Doc) { v["digest"] = digest })},
		{name: "a process", verdict: "refused manifest_invalid /runtime/type", own: manifestOf(func(d v3trusttest.Doc) { d["runtime"] = v3trusttest.Doc{"type": "external"} })},
		{name: "a module", verdict: "ok", own: manifestOf(func(d v3trusttest.Doc) {
			d["runtime"] = v3trusttest.Doc{"type": "wasm", "module": v3trusttest.Digest(v3trusttest.Notes, "2.0.0")}
		})},
		{name: "outside of the publisher's namespace", verdict: "refused manifest_invalid /ref", own: manifestOf(func(d v3trusttest.Doc) { d["publisher"].(v3trusttest.Doc)["ns"] = "acme" })},
		{name: "a key of another form", verdict: "refused manifest_invalid /publisher/key", own: manifestOf(func(d v3trusttest.Doc) {
			d["publisher"].(v3trusttest.Doc)["key"] = "ed25519:MCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		})},
		{name: "no key", verdict: "refused manifest_signature", own: manifestOf(func(d v3trusttest.Doc) { delete(d, "publisher") })},
		{name: "a signature of another file", verdict: "refused manifest_signature", own: listed(func(v v3trusttest.Doc) {
			v["manifest_sig"] = v3trusttest.SigText(addontrust.ContextManifest, beta, []byte("{}"))
		})},
		{name: "signed as an index", verdict: "refused manifest_signature", own: listed(func(v v3trusttest.Doc) {
			v["manifest_sig"] = v3trusttest.SigText(addontrust.ContextSourceIndex, beta, body)
		})},
		{name: "signed by another publisher", verdict: "refused publisher_mismatch", own: func(r *v3trusttest.Release) { r.Addons[1].Versions[2].Signer = v3trusttest.Key("somebody") }},
		{name: "a payment provider of the registry", verdict: "refused tier_denied contributes.payment", own: func(r *v3trusttest.Release) { r.Addons[1].Versions[2].Payment = true }},
		{name: "a payment provider of a source", of: tools, verdict: "refused tier_denied contributes.payment", own: func(r *v3trusttest.Release) { r.Addons[0].Versions[1].Payment = true }},
		{name: "official, by a build that pins no key", of: telegram, verdict: "refused publisher_mismatch", tweak: pinned("")},
		{name: "official, by a build that pins another key", of: telegram, verdict: "refused publisher_mismatch", tweak: pinned(v3trusttest.KeyText(beta))},
		{name: "official, by a build that pins the key of now", of: telegram, verdict: "ok", tweak: pinned(v3trusttest.KeyText(v3trusttest.Key("getmikan 2")))},
		{name: "official, by a key before the one the build pins", of: telegram.at("3.0.1"), verdict: "refused publisher_mismatch",
			tweak: pinned(v3trusttest.KeyText(v3trusttest.Key("getmikan 2")))},
		{name: "official, after a rotation of a revoked key", of: telegram, verdict: "refused publisher_revoked",
			own: func(r *v3trusttest.Release) {
				r.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("getmikan")), Reason: "stolen"}}
			}},
	} {
		if v.of == (target{}) {
			v.of = notes
		}
		v.name = "manifest: " + v.name
		vectors = append(vectors, v)
	}
	reserved := func(origin string, of target, ns string) vector {
		return vector{name: "namespace: " + ns + " in the " + origin, of: target{of.kind, ns + "/telegram", "1.0.0"}, verdict: "refused ns_reserved " + ns,
			own: func(r *v3trusttest.Release) {
				r.Addons = []v3trusttest.Addon{{Ref: ns + "/telegram", Keys: r.Addons[0].Keys[:1], Versions: []v3trusttest.Version{{Version: "1.0.0"}}}}
			}}
	}
	for _, ns := range []string{"getmikan", "local", "mikan", "core", "legacy"} {
		vectors = append(vectors, reserved("registry", referrals, ns))
	}
	vectors = append(vectors, reserved("source", tools, "getmikan"))
	return vectors
}

// both makes each of the changes.
func both(changes ...func(r *v3trusttest.Release)) func(r *v3trusttest.Release) {
	return func(r *v3trusttest.Release) {
		for _, change := range changes {
			change(r)
		}
	}
}

func pinVectors() []vector {
	somebody := func(r *v3trusttest.Release) {
		r.Addons[1].Keys = r.Addons[1].Keys[:0:0]
		r.Addons[1].Keys = append(r.Addons[1].Keys, v3trusttest.Key("somebody"))
	}
	keysOf := func(i, n int) func(r *v3trusttest.Release) {
		return func(r *v3trusttest.Release) {
			a := r.Addons[i]
			r.Addons = slices.Clone(r.Addons)
			a.Keys = a.Keys[:n:n]
			a.Versions = []v3trusttest.Version{a.Versions[0]}
			r.Addons[i] = a
		}
	}
	revoking := func(r *v3trusttest.Release) {
		r.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("acme")), Reason: "stolen"}}
	}
	other := target{v3auth.SourceThirdParty, "acme/other", "1.0.0"}
	vectors := []vector{
		{name: "the registry has the namespace for another key", of: shared, verdict: "refused publisher_mismatch", own: somebody, registry: asPublished},
		{name: "the registry has not taken the source's rotation yet", of: shared, verdict: "ok", registry: keysOf(0, 1)},
		{name: "the source has not taken the registry's rotation yet", of: shared, verdict: "ok", own: keysOf(1, 1), registry: asPublished},
		{name: "a registry out of date holds its namespaces too", of: shared, verdict: "refused publisher_mismatch", own: somebody,
			registry: func(r *v3trusttest.Release) { r.Expires = now.AddDate(0, 0, -30) }},
		{name: "a registry out of date closes installs", of: shared, verdict: "refused catalog_stale community_index",
			registry: func(r *v3trusttest.Release) { r.Expires = now.AddDate(0, 0, -30) }},
		{name: "the source rotates from a key the registry revoked", of: shared, verdict: "refused publisher_revoked",
			registry: both(keysOf(0, 1), revoking)},
		{name: "the source rotates from a key a registry out of date revoked", of: shared, verdict: "refused publisher_revoked",
			registry: both(keysOf(0, 1), revoking, func(r *v3trusttest.Release) { r.Expires = now.AddDate(0, 0, -30) })},
		{name: "the source rotates from a key the catalog revoked", of: shared, verdict: "refused publisher_revoked", registry: keysOf(0, 1), catalog: revoking},
		{name: "the source rotates from a key it revoked itself", of: shared, verdict: "refused publisher_revoked", registry: keysOf(0, 1), own: revoking},
		{name: "the registry's doc of the publisher is missing", of: shared, verdict: "document publisher_doc incomplete", own: somebody,
			registry: asPublished, tweak: func(c *vectorCase) { c.dropLast("publisher_doc") }},
		{name: "another addon of the namespace in the registry", of: other, verdict: "document addon_doc incomplete",
			own: func(r *v3trusttest.Release) {
				r.Addons = []v3trusttest.Addon{{Ref: other.ref, Keys: []ed25519.PrivateKey{v3trusttest.Key("somebody")}, Versions: []v3trusttest.Version{{Version: "1.0.0"}}}}
			}, registry: asPublished},
		{name: "the doc of another addon of the namespace", of: other, verdict: "refused publisher_mismatch",
			own: func(r *v3trusttest.Release) {
				r.Addons = []v3trusttest.Addon{{Ref: other.ref, Keys: []ed25519.PrivateKey{v3trusttest.Key("somebody")}, Versions: []v3trusttest.Version{{Version: "1.0.0"}}}}
			}, tweak: func(c *vectorCase) { c.addChain(v3trusttest.Registry(now), v3trusttest.Referrals) }},
		{name: "the registry's index is forged", of: shared, verdict: "document community_index signature",
			registry: func(r *v3trusttest.Release) { r.Key = v3trusttest.Key("somebody") }},
	}
	for i := range vectors {
		vectors[i].name = "pin: " + vectors[i].name
	}
	return vectors
}

func verdictVectors() []vector {
	fp := func(name string) string { return v3trusttest.Fingerprint(v3trusttest.Key(name)) }
	key := func(name string) func(r *v3trusttest.Release) {
		return func(r *v3trusttest.Release) {
			r.RevokedKeys = []v3trusttest.Revoked{{What: fp(name), Reason: "stolen"}}
		}
	}
	ref := func(ref string) func(r *v3trusttest.Release) {
		return func(r *v3trusttest.Release) { r.RevokedRefs = []v3trusttest.Revoked{{What: ref, Reason: "steals"}} }
	}
	safe := func(version string) func(r *v3trusttest.Release) {
		return func(r *v3trusttest.Release) { r.Addons[1].MinSafe, r.Addons[1].Revoked = version, nil }
	}
	stale := func(r *v3trusttest.Release) { r.Timestamp.Expires = now.AddDate(0, 0, -2) }
	vectors := []vector{
		{name: "the version", of: telegram.at("3.0.0"), verdict: "refused addon_revoked"},
		{name: "the version, in the registry", of: notes.at("2.0.0-rc.2"), verdict: "refused addon_revoked"},
		{name: "below the safe one", of: notes.at("1.9.0"), verdict: "refused version_unsafe 2.0.0-rc.1"},
		{name: "the key", of: notes, verdict: "refused publisher_revoked", own: key("beta")},
		{name: "the ref", of: notes, verdict: "refused addon_revoked", own: ref(v3trusttest.Notes)},
		{name: "the key and the ref", of: notes, verdict: "refused publisher_revoked", own: both(ref(v3trusttest.Notes), key("beta"))},
		{name: "a version below the safe one, and its key by the catalog", of: notes.at("1.9.0"), verdict: "refused publisher_revoked", catalog: key("beta")},
		{name: "the key, by the catalog", of: notes, verdict: "refused publisher_revoked", catalog: key("beta")},
		{name: "the ref, by the catalog", of: tools, verdict: "refused addon_revoked", catalog: ref(v3trusttest.Tools)},
		{name: "the ref, by a catalog out of date", of: tools, verdict: "refused addon_revoked", catalog: both(ref(v3trusttest.Tools), stale)},
		{name: "a catalog out of date that says nothing of it", of: tools, verdict: "refused catalog_stale catalog_timestamp", catalog: stale},
		{name: "the ref, by a catalog without its freshness", of: tools, verdict: "refused addon_revoked", catalog: ref(v3trusttest.Tools), tweak: func(c *vectorCase) { c.drop("catalog_timestamp") }},
		{name: "a source's key, by the registry", of: tools, verdict: "refused publisher_revoked", registry: key("solo")},
		{name: "a source's version, by the registry", of: shared, verdict: "refused addon_revoked",
			registry: func(r *v3trusttest.Release) {
				r.Addons[0].Revoked = []v3trusttest.Revoked{{What: "1.4.1", Reason: "x"}}
			}},
		{name: "by a source", of: tools, verdict: "refused addon_revoked", own: ref(v3trusttest.Tools)},
		{name: "a forged catalog", of: tools, verdict: "document catalog_index signature", catalog: func(r *v3trusttest.Release) { r.Key = v3trusttest.Key("somebody") }},
	}
	for i := range vectors {
		vectors[i].name = "revoked: " + vectors[i].name
	}
	for _, c := range []struct {
		min string
		ok  bool
	}{
		{"2.0.0", true}, {"2.0.0+build.9", true}, {"2.0.0-rc.9", true}, {"2.0.0--", true}, {"1.99999999999999999999999.0", true}, {"2.0.1-0", false},
		{"2.0.1", false}, {"2.1.0", false}, {"10.0.0", false}, {"99999999999999999999999999.0.0", false},
	} {
		v := vector{name: "order: 2.0.0 and " + c.min, of: notes, verdict: "ok", own: safe(c.min)}
		if !c.ok {
			v.verdict = "refused version_unsafe " + c.min
		}
		vectors = append(vectors, v)
	}
	for _, c := range []struct {
		min string
		ok  bool
	}{
		{"2.0.0-rc.1", true}, {"2.0.0-rc.02", true}, {"2.0.0-rc", true}, {"2.0.0-9", true}, {"2.0.0-RC.3", true}, {"2.0.0-rc.10", false}, {"2.0.0-rc.a", false}, {"2.0.0-rc.2.0", false}, {"2.0.0", false},
	} {
		v := vector{name: "order: 2.0.0-rc.2 and " + c.min, of: notes.at("2.0.0-rc.2"), verdict: "ok", own: safe(c.min)}
		if !c.ok {
			v.verdict = "refused version_unsafe " + c.min
		}
		vectors = append(vectors, v)
	}
	return vectors
}

// A build that runs already: what does not hold says nothing, and what is in force and revokes counts.
func installedVectors() []vector {
	gone := func(r *v3trusttest.Release) { r.Addons = r.Addons[:1] }
	ended := func(r *v3trusttest.Release) { r.Expires = now.AddDate(0, 0, -30) }
	revoked := func(r *v3trusttest.Release) {
		r.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(v3trusttest.Key("beta")), Reason: "stolen"}}
	}
	vectors := []vector{
		{name: "nothing against it", of: notes, verdict: "ok"},
		{name: "a root out of date", of: notes, verdict: "ok", own: ended},
		{name: "revoked by a root out of date", of: notes, verdict: "ok", own: func(r *v3trusttest.Release) { revoked(r); ended(r) }},
		{name: "no documents", of: notes, verdict: "ok", tweak: func(c *vectorCase) { c.Docs = []vectorDoc{} }},
		{name: "a forged root", of: notes, verdict: "ok", own: func(r *v3trusttest.Release) { revoked(r); r.Key = v3trusttest.Key("somebody") }},
		{name: "no doc of it", of: notes, verdict: "ok", tweak: func(c *vectorCase) { c.drop("addon_doc") }},
		{name: "a version its doc no longer lists", of: notes.at("2.0.5"), verdict: "ok"},
		{name: "the key is revoked", of: notes, verdict: "refused publisher_revoked", own: revoked},
		{name: "the key is revoked, by the catalog", of: notes, verdict: "refused publisher_revoked", catalog: revoked},
		{name: "gone from the root", of: notes, verdict: "refused addon_revoked", own: gone, tweak: func(c *vectorCase) {
			c.Manifest = v3trusttest.SHA256([]byte("{}"))
			c.bodies[c.Manifest] = []byte("{}")
		}},
		{name: "the version is revoked", of: notes.at("2.0.0-rc.2"), verdict: "refused addon_revoked"},
		{name: "below the safe one", of: notes.at("1.9.0"), verdict: "refused version_unsafe 2.0.0-rc.1"},
		{name: "the version is revoked, and the publisher's doc is refused", of: telegram.at("3.0.0"), verdict: "refused addon_revoked",
			tweak: func(c *vectorCase) { c.drop("publisher_doc") }},
	}
	for i := range vectors {
		v := &vectors[i]
		v.name = "installed: " + v.name
		tweak := v.tweak
		v.tweak = func(c *vectorCase) {
			c.Installed = true
			if tweak != nil {
				tweak(c)
			}
		}
	}
	return vectors
}

// The forms of the texts and the numbers in the documents, a field at a time: the host has no regular
// expressions and reads them by hand.
func formVectors() []vector {
	entry := func(d v3trusttest.Doc) v3trusttest.Doc { return d["addons"].([]v3trusttest.Doc)[1] }
	summary := func(d v3trusttest.Doc) v3trusttest.Doc { return entry(d)["summary"].(v3trusttest.Doc) }
	version := func(d v3trusttest.Doc) v3trusttest.Doc { return d["versions"].([]v3trusttest.Doc)[2] }
	source := func(d v3trusttest.Doc) v3trusttest.Doc { return version(d)["source"].(v3trusttest.Doc) }
	publisher := func(d v3trusttest.Doc) v3trusttest.Doc { return d["publisher"].(v3trusttest.Doc) }
	revokedKey := func(field string, value any) func(d v3trusttest.Doc) {
		return func(d v3trusttest.Doc) {
			r := v3trusttest.Doc{"fp": v3trusttest.Fingerprint(v3trusttest.Key("x")), "reason": "x", "at": v3trusttest.Time(now)}
			r[field] = value
			d["revoked_keys"] = []v3trusttest.Doc{r}
		}
	}
	revokedRef := func(ref string) func(d v3trusttest.Doc) {
		return func(d v3trusttest.Doc) {
			d["revoked_refs"] = []v3trusttest.Doc{{"ref": ref, "reason": "x", "at": v3trusttest.Time(now)}}
		}
	}
	long := strings.Repeat("д", 500)
	autoInstall := func(scopes ...any) func(d v3trusttest.Doc) {
		return func(d v3trusttest.Doc) { d["auto_install"] = v3trusttest.Doc{"scopes": scopes} }
	}
	freshness := v3trusttest.KeyText(v3trusttest.Key("catalog freshness"))
	const root, doc, catalog, official = "community_index", "addon_doc", "catalog_index", "official doc"
	var vectors []vector
	for _, c := range []struct {
		name, document string
		ok             bool
		change         func(d v3trusttest.Doc)
	}{
		{"seq 0", root, false, func(d v3trusttest.Doc) { d["seq"] = 0 }},
		{"seq 2^53-1", root, true, func(d v3trusttest.Doc) { d["seq"] = 1<<53 - 1 }},
		{"seq 2^53", root, false, func(d v3trusttest.Doc) { d["seq"] = 1 << 53 }},
		{"seq a fraction", root, false, func(d v3trusttest.Doc) { d["seq"] = 1.5 }},
		{"an unknown field", root, false, func(d v3trusttest.Doc) { d["extra"] = 1 }},
		{"a null", root, false, func(d v3trusttest.Doc) { d["revoked_keys"] = nil }},
		{"a null in a text", root, true, func(d v3trusttest.Doc) {
			summary(d)["description"] = v3trusttest.Doc{"en": `null, "null" and \"null\\`}
		}},
		{"no addons", root, false, func(d v3trusttest.Doc) { delete(d, "addons") }},
		{"a day the calendar has not", root, false, func(d v3trusttest.Doc) { d["expires"] = "2026-12-32T00:00:00Z" }},
		{"a 31st of November", root, false, revokedKey("at", "2026-11-31T00:00:00Z")},
		{"a 29th of February", root, true, revokedKey("at", "2024-02-29T00:00:00Z")},
		{"a 29th of February of another year", root, false, revokedKey("at", "2026-02-29T00:00:00Z")},
		{"a time of the year 0", root, true, revokedKey("at", "0000-01-01T00:00:00Z")},
		{"a time with a fraction", root, false, revokedKey("at", "2026-11-30T00:00:00.5Z")},
		{"a time of another zone", root, false, revokedKey("at", "2026-11-30T00:00:00+00:00")},
		{"a leap second", root, false, revokedKey("at", "2026-11-30T23:59:60Z")},
		{"hour 24", root, false, revokedKey("at", "2026-11-30T24:00:00Z")},
		{"a time with a space", root, false, revokedKey("at", " 2026-11-30T00:00:00Z")},
		{"a small t", root, false, revokedKey("at", "2026-11-30t00:00:00Z")},
		{"no time", root, false, revokedKey("at", "")},
		{"a fingerprint of 42 characters", root, false, revokedKey("fp", "SHA256:"+strings.Repeat("A", 42))},
		{"a fingerprint with bits left over", root, false, revokedKey("fp", "SHA256:"+strings.Repeat("A", 42)+"B")},
		{"a fingerprint with padding", root, false, revokedKey("fp", "SHA256:"+strings.Repeat("A", 43)+"=")},
		{"a fingerprint", root, true, revokedKey("fp", "SHA256:"+strings.Repeat("A", 42)+"w")},
		{"a reason of 500 characters", root, true, revokedKey("reason", long)},
		{"a reason of 501 characters", root, false, revokedKey("reason", long+"x")},
		{"no reason", root, false, revokedKey("reason", "")},
		{"a ref without a name", root, false, revokedRef("acme")},
		{"a ref of three", root, false, revokedRef("acme/x1/y1")},
		{"a ref with a name of a digit", root, false, revokedRef("acme/1x")},
		{"a ref with a namespace of one character", root, false, revokedRef("a/xx")},
		{"a ref with a namespace of a dash", root, false, revokedRef("-a/xx")},
		{"a ref in capitals", root, false, revokedRef("Acme/xx")},
		{"the longest ref", root, true, revokedRef("0" + strings.Repeat("a", 38) + "/a" + strings.Repeat("-", 31))},
		{"a namespace too long", root, false, revokedRef("0" + strings.Repeat("a", 39) + "/xx")},
		{"a name too long", root, false, revokedRef("aa/a" + strings.Repeat("-", 32))},
		{"a ref twice", root, false, func(d v3trusttest.Doc) { d["addons"] = append(d["addons"].([]v3trusttest.Doc), entry(d)) }},
		{"the file of another doc", root, false, func(d v3trusttest.Doc) { entry(d)["doc"] = "addon.beta.other.json" }},
		{"an iid in the registry", root, false, func(d v3trusttest.Doc) { entry(d)["iid"] = "notes" }},
		{"no tier in the registry", root, false, func(d v3trusttest.Doc) { delete(entry(d), "tier") }},
		{"the tier of the catalog in the registry", root, false, func(d v3trusttest.Doc) { entry(d)["tier"] = "official" }},
		{"keys of freshness in the registry", root, false, func(d v3trusttest.Doc) { d["timestamp_keys"] = []string{freshness} }},
		{"its own key in the registry", root, false, func(d v3trusttest.Doc) { d["key"] = v3trusttest.KeyText(v3trusttest.Key("registry")) }},
		{"a name in no language it has to be in", root, false, func(d v3trusttest.Doc) { summary(d)["name"] = v3trusttest.Doc{"de": "x"} }},
		{"a name in other languages too", root, true, func(d v3trusttest.Doc) {
			summary(d)["name"] = v3trusttest.Doc{"en": "x", "zh-Hans": "x", "srp-Latn": "x", "pt-BR": "x"}
		}},
		{"a language of one letter", root, false, func(d v3trusttest.Doc) { summary(d)["name"] = v3trusttest.Doc{"en": "x", "e": "x"} }},
		{"a language of two parts more", root, false, func(d v3trusttest.Doc) { summary(d)["name"] = v3trusttest.Doc{"en": "x", "zh-Hans-CN": "x"} }},
		{"a language with a short part", root, false, func(d v3trusttest.Doc) { summary(d)["name"] = v3trusttest.Doc{"en": "x", "zh-H": "x"} }},
		{"an empty name", root, false, func(d v3trusttest.Doc) { summary(d)["name"] = v3trusttest.Doc{"en": "", "ru": "x"} }},
		{"a summary without its version", root, false, func(d v3trusttest.Doc) { delete(summary(d), "version") }},

		{"no versions", doc, false, func(d v3trusttest.Doc) { d["versions"] = []v3trusttest.Doc{} }},
		{"a version twice", doc, false, func(d v3trusttest.Doc) { d["versions"] = append(d["versions"].([]v3trusttest.Doc), version(d)) }},
		{"a version of two numbers", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0" }},
		{"a version with a zero in front", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.01.0" }},
		{"a version with a v", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "v1.0.0" }},
		{"a version with an empty part", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0.0-rc..1" }},
		{"a version with an empty build", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0.0+" }},
		{"a version with two builds", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0.0+a+b" }},
		{"a version with a dash in its build", doc, true, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0.0+a-b.0" }},
		{"a version of 64 characters", doc, true, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0.0-" + strings.Repeat("a", 58) }},
		{"a version of 65 characters", doc, false, func(d v3trusttest.Doc) { d["min_safe_version"] = "1.0.0-" + strings.Repeat("a", 59) }},
		{"a digest without its prefix", doc, false, func(d v3trusttest.Doc) { version(d)["digest"] = v3trusttest.SHA256(nil) }},
		{"a signature that is none", doc, false, func(d v3trusttest.Doc) { version(d)["manifest_sig"] = "AAAA" }},
		{"no source", doc, true, func(d v3trusttest.Doc) { delete(version(d), "source") }},
		{"a source of a commit of 39 digits", doc, false, func(d v3trusttest.Doc) { source(d)["commit"] = strings.Repeat("a", 39) }},
		{"a source of a commit of 64 digits", doc, true, func(d v3trusttest.Doc) { source(d)["commit"] = strings.Repeat("a", 64) }},
		{"a source of a commit of 50 digits", doc, false, func(d v3trusttest.Doc) { source(d)["commit"] = strings.Repeat("a", 50) }},
		{"a repository of one part", doc, false, func(d v3trusttest.Doc) { d["repo"] = "github.com/acme" }},
		{"a repository of four parts", doc, true, func(d v3trusttest.Doc) { d["repo"] = "gitlab.example/a/B_c/d.e" }},
		{"a repository with an empty part", doc, false, func(d v3trusttest.Doc) { d["repo"] = "github.com//x/y" }},
		{"a repository with a scheme", doc, false, func(d v3trusttest.Doc) { d["repo"] = "https://github.com/acme/x" }},
		{"a host in capitals", doc, false, func(d v3trusttest.Doc) { d["repo"] = "GitHub.com/acme/x" }},
		{"an id of a repository of 0", doc, false, func(d v3trusttest.Doc) { d["repo_id"] = 0 }},
		{"scopes of the bot in the registry", doc, false, autoInstall("bot:holder")},
		{"the namespace of another", doc, false, func(d v3trusttest.Doc) { publisher(d)["ns"] = "acme" }},
		{"a doc of the publisher and no hash", doc, false, func(d v3trusttest.Doc) { publisher(d)["doc"] = "publisher.beta.json" }},
		{"a hash of the publisher's doc and no doc", doc, false, func(d v3trusttest.Doc) { publisher(d)["doc_sha256"] = v3trusttest.SHA256(nil) }},

		{"no keys of freshness", catalog, false, func(d v3trusttest.Doc) { d["timestamp_keys"] = []string{} }},
		{"a key of freshness twice", catalog, false, func(d v3trusttest.Doc) { d["timestamp_keys"] = []string{freshness, freshness} }},
		{"a second key of freshness", catalog, true, func(d v3trusttest.Doc) {
			d["timestamp_keys"] = []string{v3trusttest.KeyText(v3trusttest.Key("catalog freshness 2")), freshness}
		}},
		{"five keys of freshness", catalog, false, func(d v3trusttest.Doc) {
			keys := []string{freshness}
			for _, name := range []string{"a", "b", "c", "d"} {
				keys = append(keys, v3trusttest.KeyText(v3trusttest.Key(name)))
			}
			d["timestamp_keys"] = keys
		}},
		{"an iid twice", catalog, false, func(d v3trusttest.Doc) { entry(d)["iid"] = "telegram" }},
		{"no iid", catalog, false, func(d v3trusttest.Doc) { delete(entry(d), "iid") }},
		{"an iid of 33 characters", catalog, false, func(d v3trusttest.Doc) { entry(d)["iid"] = strings.Repeat("a", 33) }},
		{"an addon of another author in the catalog", catalog, false, func(d v3trusttest.Doc) {
			entry(d)["ref"], entry(d)["doc"] = "acme/yookassa", "addon.acme.yookassa.json"
		}},
		{"scopes of the bot", official, true, autoInstall("bot:holder", v3trusttest.Doc{"scope": "users.basic:read", "objects": "all", "fields": []any{"pii", "credential"}})},
		{"no scopes of the bot", official, false, autoInstall()},
		{"a scope of another form", official, false, autoInstall("bot")},
		{"a scope with an empty part", official, false, autoInstall("users..x:read")},
		{"a scope of a number", official, false, autoInstall(5)},
		{"a scope's object without its name", official, false, autoInstall(v3trusttest.Doc{"objects": "all"})},
		{"a scope of unknown objects", official, false, autoInstall(v3trusttest.Doc{"scope": "users:read", "objects": "some"})},
		{"a scope with a field twice", official, false, autoInstall(v3trusttest.Doc{"scope": "users:read", "fields": []any{"pii", "pii"}})},
		{"a scope with an unknown key", official, false, autoInstall(v3trusttest.Doc{"scope": "users:read", "limit": 5})},
		{"a repository in the catalog", official, false, func(d v3trusttest.Doc) { d["repo"] = "github.com/getmikan/telegram" }},
	} {
		v := vector{name: "form: " + c.name, of: notes, verdict: "ok"}
		kind, id := c.document, ""
		switch c.document {
		case doc:
			id = v3trusttest.Notes
		case catalog:
			v.of = telegram
		case official:
			kind, id, v.of = doc, v3trusttest.Telegram, telegram
		}
		if !c.ok {
			v.verdict = "document " + kind + " malformed"
		}
		v.own = editing(kind, id, c.change)
		vectors = append(vectors, v)
	}
	vectors = append(vectors,
		vector{name: "form: the key of another in the index of a source", of: tools, verdict: "document source_index malformed",
			own: editing("source_index", "", func(d v3trusttest.Doc) { d["key"] = freshness })},
		vector{name: "form: no key in the index of a source", of: tools, verdict: "ok", own: editing("source_index", "", func(d v3trusttest.Doc) { delete(d, "key") })},
		vector{name: "form: verified without its source", of: notes, verdict: "document addon_doc malformed", own: func(r *v3trusttest.Release) {
			r.Addons[1].Tier = "verified"
			*r = edited(*r, "addon_doc", v3trusttest.Notes, func(d v3trusttest.Doc) { delete(version(d), "source") })
		}},
		vector{name: "form: a tier in the index of a source", of: tools, verdict: "document source_index malformed", own: editing("source_index", "", func(d v3trusttest.Doc) {
			entry(d)["tier"] = "community"
		})},
	)
	return vectors
}
