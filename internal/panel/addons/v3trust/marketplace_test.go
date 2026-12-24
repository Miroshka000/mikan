package v3trust_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

const marketplaceComment = "The verdicts of the panel and of the host on what the commands of getmikan/marketplace publish, as chains.json has them on the fixtures and in its form: the catalog and the registry of catalog-dist and registry-dist, whole, with any one part of them changed or gone, and by other clocks. marketplace/origins.json says how they were made. Written by go test ./internal/panel/addons/v3trust -run TestMarketplaceVectors -update-vectors."

// marketplace is what testdata/addons-v3 has of the marketplace.
type marketplace struct {
	Now     int64                   `json:"now"`
	Origins map[string]vectorOrigin `json:"origins"`

	files map[v3auth.SourceKind]map[string][]byte
	// more are roots and freshnesses no server would be given with the last release.
	more map[string][]byte
}

func readMarketplace(t *testing.T) marketplace {
	t.Helper()
	dir := func(name string) map[string][]byte {
		files, err := readDir(filepath.Join(filepath.Dir(vectorsFile), name))
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	m := marketplace{more: dir("marketplace"), files: map[v3auth.SourceKind]map[string][]byte{
		v3auth.SourceCatalog: dir("catalog-dist"), v3auth.SourceRegistry: dir("registry-dist"),
	}}
	if err := json.Unmarshal(m.more["origins.json"], &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func readDir(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	files := make(map[string][]byte, len(entries))
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files[e.Name()] = body
	}
	return files, err
}

// marketplaceVector is a case as the tables below write it: a version of a set, and what is changed.
type marketplaceVector struct {
	name    string
	of      target
	verdict string
	tweak   func(c *vectorCase)
}

func (m marketplace) build(v marketplaceVector) vectorCase {
	c := vectorCase{Name: v.name, Kind: v.of.kind, Ref: v.of.ref, Version: v.of.version, Now: m.Now, Verdict: v.verdict, bodies: map[string][]byte{}}
	c.addFiles(c.Kind, m.files[c.Kind], c.Ref)
	if c.Kind == v3auth.SourceRegistry {
		c.addFiles(v3auth.SourceCatalog, m.files[v3auth.SourceCatalog], c.Ref)
	}
	if v.tweak != nil {
		v.tweak(&c)
	}
	return c
}

func (m marketplace) cases() []vectorCase {
	var cases []vectorCase
	for _, table := range [][]marketplaceVector{m.versions(), brokenVectors(), m.clockVectors(), m.seenVectors(), m.freshnessVectors()} {
		for _, v := range table {
			cases = append(cases, m.build(v))
		}
	}
	return cases
}

// versions are all the sets have, by the keys of getmikan and of acme before their two rotations too.
func (m marketplace) versions() []marketplaceVector {
	installed := func(c *vectorCase) { c.Installed = true }
	return []marketplaceVector{
		{"catalog: signed by the last of three keys", telegram, "ok", nil},
		{"catalog: signed by the second of three keys", telegram.at("3.0.1"), "ok", nil},
		{"catalog: signed by the first of three keys", yookassa, "ok", nil},
		{"catalog: revoked", telegram.at("3.0.0"), "refused addon_revoked", nil},
		{"catalog: revoked and installed", telegram.at("3.0.0"), "refused addon_revoked", installed},
		{"catalog: installed", telegram, "ok", installed},
		{"registry: signed by the last of three keys", referrals, "ok", nil},
		{"registry: signed by the second of three keys", referrals.at("1.3.0"), "ok", nil},
		{"registry: signed by the first of three keys", referrals.at("1.2.0"), "ok", nil},
		{"registry: a publisher of one key", notes, "ok", nil},
		{"registry: revoked", notes.at("2.0.0-rc.2"), "refused addon_revoked", nil},
		{"registry: below the safe one", notes.at("1.9.0"), "refused version_unsafe 2.0.0-rc.1", nil},
	}
}

// brokenVectors change one bit of each document and of each signature, and take each away.
func brokenVectors() []marketplaceVector {
	flip := func(b []byte) []byte { b[len(b)/2] ^= 1; return b }
	var vectors []marketplaceVector
	for _, set := range []struct {
		name         string
		of           target
		signed, held []string
	}{
		{"catalog", telegram.at("3.0.1"), []string{"catalog_index", "catalog_timestamp"}, []string{"addon_doc", "publisher_doc"}},
		{"registry", referrals.at("1.3.0"), []string{"community_index"}, []string{"addon_doc", "publisher_doc"}},
	} {
		add := func(what, verdict string, tweak func(c *vectorCase)) {
			vectors = append(vectors, marketplaceVector{set.name + ": " + what, set.of, verdict, tweak})
		}
		for _, doc := range set.signed {
			add(doc+" changed", "document "+doc+" signature", func(c *vectorCase) { c.swap(doc, flip) })
			add(doc+" with another signature", "document "+doc+" signature", func(c *vectorCase) {
				d, first := c.doc(doc), "A"
				if strings.HasPrefix(d.Sig, first) {
					first = "B"
				}
				d.Sig = first + d.Sig[1:]
			})
			gone := "document " + doc + " incomplete"
			if doc == "catalog_timestamp" {
				gone = "refused catalog_stale " + doc
			}
			add(doc+" gone", gone, func(c *vectorCase) { c.drop(doc) })
		}
		for _, doc := range set.held {
			add(doc+" changed", "document "+doc+" hash", func(c *vectorCase) { c.swap(doc, flip) })
			add(doc+" gone", "document "+doc+" incomplete", func(c *vectorCase) { c.drop(doc) })
		}
		add("manifest changed", "document manifest hash", func(c *vectorCase) {
			body := flip(bytes.Clone(c.bodies[c.Manifest]))
			c.Manifest = v3trusttest.SHA256(body)
			c.bodies[c.Manifest] = body
		})
	}
	return vectors
}

// clockVectors judge the sets by the clocks of other days: a root of 180 days or seven, a freshness of
// seven, and an hour for a clock that is wrong.
func (m marketplace) clockVectors() []marketplaceVector {
	hour := int64(skew.Seconds())
	expires := func(kind v3auth.SourceKind, file string) int64 {
		var doc struct{ Expires time.Time }
		_ = json.Unmarshal(m.files[kind][file], &doc) // a set that does not read fails every case
		return doc.Expires.Unix()
	}
	at := func(now int64) func(c *vectorCase) { return func(c *vectorCase) { c.Now = now } }
	freshness := expires(v3auth.SourceCatalog, v3trusttest.TimestampFile)
	root, registry := expires(v3auth.SourceCatalog, v3trusttest.RootFile), expires(v3auth.SourceRegistry, v3trusttest.RootFile)
	alone := func(now int64) func(c *vectorCase) { // the catalog's documents are no newer
		return func(c *vectorCase) { c.Now = now; c.drop("catalog_index"); c.drop("catalog_timestamp") }
	}
	const day = 24 * 60 * 60
	return []marketplaceVector{
		{"clock: the end of the freshness", telegram, "ok", at(freshness + hour)},
		{"clock: past the freshness", telegram, "refused catalog_stale catalog_timestamp", at(freshness + hour + 1)},
		{"clock: past the catalog's root", telegram, "refused catalog_stale catalog_index", at(root + hour + 1)},
		{"clock: before the catalog's root", telegram, "document catalog_index term", at(root - 180*day - hour - 1)},
		{"clock: the end of the registry's root", referrals, "ok", alone(registry + hour)},
		{"clock: past the registry's root", referrals, "refused catalog_stale community_index", alone(registry + hour + 1)},
		{"clock: before the registry's root", referrals, "document community_index term", alone(registry - 7*day - hour - 1)},
	}
}

// seenVectors hold the roots to what the server has seen and to the floor of its build.
func (m marketplace) seenVectors() []marketplaceVector {
	last := m.mark(v3auth.SourceCatalog, m.files[v3auth.SourceCatalog][v3trusttest.RootFile])
	before := m.mark(v3auth.SourceCatalog, m.more["before."+v3trusttest.RootFile])
	registry := m.mark(v3auth.SourceRegistry, m.files[v3auth.SourceRegistry][v3trusttest.RootFile])
	see := func(kind v3auth.SourceKind, mark vectorSeen) func(c *vectorCase) {
		return func(c *vectorCase) { c.Seen = map[string]vectorSeen{string(kind): mark} }
	}
	floor := func(seq int64) func(c *vectorCase) {
		return func(c *vectorCase) {
			origin := m.Origins["catalog"]
			origin.SeqFloor = seq
			c.Origins = map[string]vectorOrigin{"catalog": origin}
		}
	}
	older := func(tweak func(c *vectorCase)) func(c *vectorCase) {
		return func(c *vectorCase) {
			m.putBefore(c)
			tweak(c)
		}
	}
	registry.Seq++
	return []marketplaceVector{
		{"seen: the root before", telegram, "ok", see(v3auth.SourceCatalog, before)},
		{"seen: the same root", telegram, "ok", see(v3auth.SourceCatalog, last)},
		{"seen: the last root, and now the one before", telegram.at("3.0.1"), "document catalog_index rolled_back", older(see(v3auth.SourceCatalog, last))},
		{"seen: a later root of the registry", referrals, "document community_index rolled_back", see(v3auth.SourceRegistry, registry)},
		{"floor: the last root", telegram, "ok", floor(last.Seq)},
		{"floor: the last root, and now the one before", telegram.at("3.0.1"), "document catalog_index rolled_back", older(floor(last.Seq))},
	}
}

// freshnessVectors: whoever takes the online key can neither run ahead of the clock nor close the
// catalog for the key that comes after it.
func (m marketplace) freshnessVectors() []marketplaceVector {
	const document, term = "catalog_timestamp", "document catalog_timestamp term"
	stamp := func(name string, seconds int64) func(c *vectorCase) {
		return func(c *vectorCase) {
			c.drop(document)
			file := name + "." + v3trusttest.TimestampFile
			c.add(document, m.more[file], m.more[file+v3trust.SignatureSuffix])
			c.Now += seconds
		}
	}
	seen := func(key string, tweak func(c *vectorCase)) func(c *vectorCase) {
		return func(c *vectorCase) {
			if tweak != nil {
				tweak(c)
			}
			c.Seen = map[string]vectorSeen{stampPlace: {key, 1<<53 - 1, v3trusttest.SHA256(nil)}}
		}
	}
	var before, last struct {
		Keys []string `json:"timestamp_keys"`
	}
	_ = json.Unmarshal(m.more["before."+v3trusttest.RootFile], &before) // a root that does not read fails every case
	_ = json.Unmarshal(m.files[v3auth.SourceCatalog][v3trusttest.RootFile], &last)
	former, current := fingerprintOf(before.Keys[0]), fingerprintOf(last.Keys[0])
	return []marketplaceVector{
		{"freshness: an hour and a minute ahead", telegram, term, stamp("ahead", 0)},
		{"freshness: an hour ahead", telegram, "ok", stamp("ahead", 60)},
		{"freshness: years ahead", telegram, term, stamp("years-ahead", 0)},
		{"freshness: a new key after the greatest seq of the former", telegram, "ok", seen(former, nil)},
		{"freshness: the former key after the change", telegram, "document " + document + " signature", stamp("old-key", 0)},
		{"freshness: the former key after its greatest seq", telegram, "document " + document + " signature", seen(former, stamp("old-key", 0))},
		{"freshness: the same key after its greatest seq", telegram, "document " + document + " rolled_back", seen(current, nil)},
		{"freshness: of the last root, with the one before", telegram.at("3.0.1"), "document " + document + " other_root", func(c *vectorCase) {
			own := *c.doc(document)
			m.putBefore(c)
			*c.doc(document) = own
		}},
	}
}

func fingerprintOf(text string) string {
	key, _ := addontrust.ParsePublisherKey(text)
	return addontrust.Fingerprint(key)
}

// mark is a root of kind as a server that took it remembers it.
func (m marketplace) mark(kind v3auth.SourceKind, root []byte) vectorSeen {
	var doc struct{ Seq int64 }
	_ = json.Unmarshal(root, &doc) // one that does not read fails every case
	return vectorSeen{Key: fingerprintOf(m.Origins[string(kind)].Key), Seq: doc.Seq, SHA256: v3trusttest.SHA256(root)}
}

// putBefore gives the case the root before the last, with its own freshness.
func (m marketplace) putBefore(c *vectorCase) {
	for document, file := range map[string]string{"catalog_index": v3trusttest.RootFile, "catalog_timestamp": v3trusttest.TimestampFile} {
		body, sig := m.more["before."+file], m.more["before."+file+v3trust.SignatureSuffix]
		sum := v3trusttest.SHA256(body)
		c.bodies[sum] = body
		*c.doc(document) = vectorDoc{Doc: document, SHA256: sum, Sig: strings.TrimSpace(string(sig))}
	}
}

// The panel takes what the commands of the marketplace publish and refuses it with any part changed, and
// marketplace.json has the verdicts for the host's test.
func TestMarketplaceVectors(t *testing.T) {
	m := readMarketplace(t)
	cases := m.cases()
	holdVectors(t, filepath.Join(filepath.Dir(vectorsFile), "marketplace.json"), chainVectors{Comment: marketplaceComment, Origins: m.Origins}, cases)

	read := map[string]bool{}
	for _, c := range cases {
		for _, sum := range append(docsOf(c), c.Manifest) {
			read[sum] = true
		}
	}
	for kind, files := range m.files {
		for _, name := range slices.Sorted(maps.Keys(files)) {
			if !strings.HasSuffix(name, v3trust.SignatureSuffix) && !read[v3trusttest.SHA256(files[name])] {
				t.Errorf("%s: no case reads %s", kind, name)
			}
		}
	}
}

// A manifest's .sig is for whoever takes the file alone: the chain has the signature in the doc.
func TestMarketplaceManifestSignatures(t *testing.T) {
	m := readMarketplace(t)
	for kind, files := range m.files {
		listed := 0
		for name, body := range files {
			if !strings.HasPrefix(name, "addon.") {
				continue
			}
			var doc struct {
				Versions []struct {
					SHA256 string `json:"manifest_sha256"`
					Sig    string `json:"manifest_sig"`
				} `json:"versions"`
			}
			if err := json.Unmarshal(body, &doc); err != nil {
				t.Fatal(err)
			}
			for _, v := range doc.Versions {
				listed += 2
				if file := v3trust.ManifestFile(v.SHA256) + v3trust.SignatureSuffix; strings.TrimSpace(string(files[file])) != v.Sig {
					t.Errorf("%s: %s is another signature than the one in %s", kind, file, name)
				}
			}
		}
		manifests := slices.Collect(maps.Keys(files))
		manifests = slices.DeleteFunc(manifests, func(name string) bool { return !strings.HasPrefix(name, "manifest.") })
		if listed == 0 || len(manifests) != listed {
			t.Errorf("%s: %d files of manifests, the docs list %d", kind, len(manifests), listed)
		}
	}
}
