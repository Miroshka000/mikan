package v3index

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mikan/internal/panel/addons"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// Before the catalog publishes its first release of protocol 3 there is no such catalog, and that
// is no fault: the list is empty, nothing is called out of date and nothing is logged. The
// registry and the sources count on their own.
func TestNoCatalogYet(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.open()
	list, f, err := x.List(t.Context())
	if err != nil || len(list) != 0 {
		t.Fatalf("the list: %s, %v", refsOf(list), err)
	}
	for _, at := range []Place{inCatalog, inRegistry} {
		if got := f.Of(at); got.State != StateAbsent || got.Err != nil || got.Document != "" {
			t.Errorf("%s: %+v", at.Kind, got)
		}
	}
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); !errors.Is(err, v3trust.ErrNotListed) {
		t.Errorf("looked up: %v", err)
	}
	if w.log.Len() > 0 {
		t.Errorf("logged: %s", w.log.String())
	}
	if n := count(w.requests(), catalogAt+"index.v3.json"); n != 1 {
		t.Errorf("it was asked for %d times: one that has never been there is no torn release", n)
	}

	// A source works before the registry has published anything: no namespace is anybody's yet.
	w.publish(sourceAt, v3trusttest.Source(w.now))
	w.rows.add(sourceRow())
	if v, err := x.Lookup(t.Context(), v3trusttest.Referrals, ""); err != nil || v.Version != "1.4.1" {
		t.Errorf("from a source: %s %v", v.Version, err)
	}

	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	w.advance(Every)
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("once it has published: %v", err)
	}
	// It is no longer a catalog that does not exist: one that is gone is a fault, and what was
	// verified is in force until its end.
	w.publish(catalogAt, v3trusttest.Release{Kind: v3trusttest.Catalog(w.now).Kind, Key: v3trusttest.Key("catalog")})
	w.mu.Lock()
	clear(w.files)
	w.mu.Unlock()
	w.advance(Every)
	if _, f, err = x.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.Of(inCatalog); got.State != StateFresh || !errors.Is(got.Err, addons.ErrSourceNotFound) {
		t.Errorf("a catalog that is gone: %+v", got)
	}
}

// A new release takes the place of the one before with all its docs: what was read under the root
// before is not looked at any more.
func TestNewRelease(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	x := w.open()
	if v, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil || v.Version != "3.0.2" {
		t.Fatalf("%s, %v", v.Version, err)
	}
	next := v3trusttest.Catalog(w.now)
	next.Seq++
	next.Timestamp.Seq++
	next.Addons[0].Versions = append(next.Addons[0].Versions, v3trusttest.Version{Version: "3.1.0"})
	next.Addons[0].Revoked = append(next.Addons[0].Revoked, v3trusttest.Revoked{What: "3.0.2", Reason: "loses payments"})
	w.publish(catalogAt, next)
	w.advance(Every)
	v, err := x.Lookup(t.Context(), v3trusttest.Telegram, "")
	if err != nil || v.Version != "3.1.0" {
		t.Errorf("the latest version: %s, %v", v.Version, err)
	}
	indexes, err := x.Snapshot(t.Context(), v3trusttest.Telegram)
	if err != nil {
		t.Fatal(err)
	}
	old := v3trust.Build{Kind: inCatalog.Kind, Ref: v3trusttest.Telegram, Version: "3.0.2"}
	if d, err := v3trust.Verdict(old, w.now, indexes...); err != nil || d.Note != "loses payments" {
		t.Errorf("the version before: %+v, %v", d, err)
	}
}

// A document older than one the panel has taken is refused, after a restart too, and what it had
// goes on. The files of the data directory may be lost: a source has its seq in the database
// besides, the catalog the one of the build.
func TestRollback(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())

	catalog, registry, source := v3trusttest.Catalog(w.now), v3trusttest.Registry(w.now), v3trusttest.Source(w.now)
	catalog.Seq--
	registry.Seq--
	source.Seq--
	older := w.now
	replay := func() {
		w.publish(catalogAt, catalog)
		w.publish(registryAt, registry)
		w.publish(sourceAt, source)
	}
	replay()
	check := func(what string, x *Index) {
		t.Helper()
		x.round(t.Context())
		_, f, err := x.List(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, at := range []Place{inCatalog, inRegistry, inSource} {
			if got := f.Of(at); !errors.Is(got.Err, v3trust.ErrRolledBack) || got.State != StateFresh {
				t.Errorf("%s: %s: %+v", what, at.Kind, got)
			}
		}
		if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
			t.Errorf("%s: what was verified before: %v", what, err)
		}
	}
	check("while it runs", x)
	check("after a restart", w.open())
	if got := w.rows.get(v3trusttest.SourceID); got.Error != "source_rolled_back" || got.Seq != source.Seq+1 {
		t.Errorf("the row of the source: %+v", got)
	}

	// The same seq with other bytes is another document.
	catalog.Seq++
	catalog.RevokedKeys = nil
	registry.Seq++
	registry.RevokedRefs = nil
	source.Seq++
	source.Expires = older.AddDate(0, 0, 24)
	replay()
	check("the same seq with other bytes", w.open())

	if err := os.RemoveAll(w.dir); err != nil {
		t.Fatal(err)
	}
	source.Seq--
	replay()
	x = w.open()
	x.round(t.Context())
	_, f, err := x.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Of(inSource); !errors.Is(got.Err, v3trust.ErrRolledBack) || got.State != StateUnread {
		t.Errorf("a source after the files were lost: %+v", got)
	}
}

// A build of mikan that knows a newer root of the catalog than the disk has does not go on with the
// one on the disk: it reads the catalog anew. So does one with another key.
func TestKeptChainOfAFormerBuild(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	w.open().round(t.Context())
	w.unreachable(catalogAt)

	raised := w.open()
	raised.catalog.origin.SeqFloor = v3trusttest.Catalog(w.now).Seq + 1
	_, err := raised.Lookup(t.Context(), v3trusttest.Telegram, "")
	wantStale(t, err, "catalog_index")

	rekeyed := w.open()
	next := v3trusttest.Catalog(w.now)
	next.Key, next.Seq = v3trusttest.Key("catalog 2"), 1
	next.Timestamp.Seq++
	rekeyed.catalog.origin = next.Origin()
	_, err = rekeyed.Lookup(t.Context(), v3trusttest.Telegram, "")
	wantStale(t, err, "catalog_index")
	w.back()
	w.publish(catalogAt, next)
	w.advance(Every)
	if _, err := rekeyed.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("the first root of a new key, whose count starts anew: %v", err)
	}
}

// A new release between two requests looks like documents that do not go together, or a file that
// is not there yet. The chain is read once more from its root, and only once.
func TestTornRelease(t *testing.T) {
	t.Parallel()
	next := v3trusttest.Catalog(v3trusttest.Now)
	next.Seq++
	next.Timestamp.Seq += 3600
	next.Addons[0].Versions = append(next.Addons[0].Versions, v3trusttest.Version{Version: "3.1.0"})
	for what, at := range map[string]string{
		"before the signature of the root":      "index.v3.json.sig",
		"before the freshness":                  "timestamp.v3.json",
		"before the signature of the freshness": "timestamp.v3.json.sig",
		"before the doc of the addon":           "addon.getmikan.telegram.json",
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.publish(catalogAt, v3trusttest.Catalog(w.now))
			w.before = func(url string) {
				if url == catalogAt+at {
					w.before = nil
					w.put(catalogAt, next)
				}
			}
			x := w.open()
			v, err := x.Lookup(t.Context(), v3trusttest.Telegram, "")
			if err != nil || v.Version != "3.1.0" {
				t.Errorf("found %s, %v", v.Version, err)
			}
			if n := count(w.requests(), catalogAt+"index.v3.json"); n != 2 {
				t.Errorf("the root was asked for %d times", n)
			}
		})
	}
}

// Files of a release are replaced one after another, and for a while one of them is not there or
// does not go with the other. After one more try the chain verified before stays, until its own
// end, and the panel does not go on asking.
func TestBrokenReleaseLeavesTheChainBefore(t *testing.T) {
	t.Parallel()
	for what, spoil := range map[string]func(w *world){
		"no signature":                 func(w *world) { delete(w.files, catalogAt+"timestamp.v3.json.sig") },
		"no freshness":                 func(w *world) { delete(w.files, catalogAt+"timestamp.v3.json") },
		"no root":                      func(w *world) { delete(w.files, catalogAt+"index.v3.json") },
		"the signature of another one": func(w *world) { w.files[catalogAt+"timestamp.v3.json.sig"] = w.files[catalogAt+"index.v3.json.sig"] },
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.publish(catalogAt, v3trusttest.Catalog(w.now))
			x := w.open()
			x.round(t.Context())
			w.requests()
			w.mu.Lock()
			spoil(w)
			w.mu.Unlock()
			w.advance(Every)
			for range 2 {
				if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
					t.Errorf("by the chain before: %v", err)
				}
			}
			if n := count(w.requests(), catalogAt+"index.v3.json"); n != 2 {
				t.Errorf("the root was asked for %d times, want twice", n)
			}
			_, f, err := x.List(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got := f.Of(inCatalog); got.State != StateFresh || got.Err == nil {
				t.Errorf("the freshness: %+v", got)
			}
			w.advance(7 * 24 * time.Hour)
			_, err = x.Lookup(t.Context(), v3trusttest.Telegram, "")
			wantStale(t, err, "catalog_timestamp")
		})
	}
}

// What no other try makes better is not tried again: an older document, a time out of its bounds,
// a document of another format.
func TestFaultsThatAreNotRepeated(t *testing.T) {
	t.Parallel()
	for what, c := range map[string]struct {
		change func(r *v3trusttest.Release)
		want   error
	}{
		"older":                   {func(r *v3trusttest.Release) { r.Timestamp.Seq-- }, v3trust.ErrRolledBack},
		"from ahead of the clock": {func(r *v3trusttest.Release) { r.Timestamp.Seq = v3trusttest.Now.AddDate(1, 0, 0).Unix() }, v3trust.ErrTerm},
		"of another format": {func(r *v3trusttest.Release) {
			r.Seq++
			r.Edit = func(kind, _ string, doc v3trusttest.Doc) {
				if kind == "catalog_index" {
					doc["format"] = 4
				}
			}
		}, v3trust.ErrFormat},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.publish(catalogAt, v3trusttest.Catalog(w.now))
			x := w.open()
			x.round(t.Context())
			w.requests()
			bad := v3trusttest.Catalog(w.now)
			c.change(&bad)
			w.publish(catalogAt, bad)
			if err := x.refresh(t.Context(), x.catalog); !errors.Is(err, c.want) {
				t.Errorf("%v, want %v", err, c.want)
			}
			if n := count(w.requests(), catalogAt+"index.v3.json"); n != 1 {
				t.Errorf("the root was asked for %d times", n)
			}
			if x.catalog.atHand() == nil {
				t.Error("the chain before is gone")
			}
		})
	}
}

// Whoever has had the online key for a while signed the highest number the clock let him. The key
// that takes its place in the root counts anew, after a restart too, and the revocations of the
// catalog reach the panel.
func TestNewFreshnessKeyCountsAnew(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	stolen := v3trusttest.Catalog(w.now)
	stolen.Timestamp.Seq = w.now.Add(time.Hour).Unix()
	w.publish(catalogAt, stolen)
	x := w.open()
	x.round(t.Context())

	honest := v3trusttest.Catalog(w.now)
	honest.Seq++
	honest.RevokedRefs = append(honest.RevokedRefs, v3trusttest.Revoked{What: v3trusttest.Notes, Reason: "stolen"})
	w.publish(catalogAt, honest)
	if err := x.refresh(t.Context(), x.catalog); !errors.Is(err, v3trust.ErrRolledBack) {
		t.Fatalf("the freshness of the same key: %v", err)
	}
	honest.Timestamp.Key = v3trusttest.Key("catalog freshness 2")
	w.publish(catalogAt, honest)
	x = w.open()
	x.round(t.Context())
	if c := x.catalog.atHand(); c == nil || c.root.Seq != honest.Seq || len(c.root.RevokedRefs) != 2 {
		t.Errorf("the catalog after the change of the key: %+v, %s", c, w.log.String())
	}
}

// A doc that is not what the root says is asked for once more under a root read anew, and then left
// alone for a while: a page that is polled does not hammer the release.
func TestDocThatDoesNotFit(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	x := w.open()
	doc := catalogAt + "addon.getmikan.telegram.json"
	w.mu.Lock()
	good := w.files[doc]
	w.files[doc] = append([]byte(" "), good...)
	w.mu.Unlock()
	for range 5 {
		if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); !errors.Is(err, v3trust.ErrHash) {
			t.Fatalf("a spoilt doc: %v", err)
		}
		if _, err := x.Snapshot(t.Context(), v3trusttest.Telegram); err != nil {
			t.Fatal(err)
		}
	}
	asked := w.requests()
	if docs, roots := count(asked, doc), count(asked, catalogAt+"index.v3.json"); docs != 2 || roots != 2 {
		t.Errorf("the doc was asked for %d times, the root %d times", docs, roots)
	}
	w.mu.Lock()
	w.files[doc] = good
	w.mu.Unlock()
	w.advance(RetryAfter)
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("once it fits: %v", err)
	}
}

// The author writes the doc of the publisher: when it is refused nothing is installed by the chain, and
// what the doc of the addon revokes holds for what runs. Once it reads the whole doc takes its place.
func TestRefusedPublisherTakesNoRevocationBack(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	x := w.open()
	publisher := catalogAt + "publisher.getmikan.json"
	w.mu.Lock()
	good := w.files[publisher]
	w.files[publisher] = []byte("{}")
	w.mu.Unlock()
	revoked := func() v3trust.Decision {
		t.Helper()
		indexes, err := x.Snapshot(t.Context(), v3trusttest.Telegram)
		if err != nil {
			t.Fatal(err)
		}
		d, err := v3trust.Verdict(v3trust.Build{Kind: v3auth.SourceCatalog, Ref: v3trusttest.Telegram, Version: "3.0.0"}, w.now, indexes...)
		if err != nil {
			t.Errorf("the verdict: %v", err)
		}
		return d
	}
	for range 2 { // the second time the refusal is a moment old
		if d := revoked(); d.Reason != v3auth.SuspendRevoked {
			t.Errorf("the revoked version: %+v", d)
		}
		if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); !errors.Is(err, v3trust.ErrHash) {
			t.Errorf("an install: %v", err)
		}
	}
	w.mu.Lock()
	w.files[publisher] = good
	w.mu.Unlock()
	w.advance(RetryAfter)
	if d := revoked(); d.Reason != v3auth.SuspendRevoked {
		t.Errorf("once the publisher's doc reads: %+v", d)
	}
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, "3.0.1"); err != nil { // by the key before
		t.Errorf("a version of the former key: %v", err)
	}
}

// Bytes the disk has spoilt are not taken: they are read anew from the release.
func TestSpoiltDisk(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publish(catalogAt, v3trusttest.Catalog(w.now))
	if _, err := w.open().Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Fatal(err)
	}
	spoil := func(ext string) {
		t.Helper()
		err := filepath.WalkDir(w.dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ext {
				return err
			}
			return os.WriteFile(path, []byte("spoilt"), 0o600)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	spoil("")
	if _, err := w.open().Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("after the documents were spoilt: %v", err)
	}
	spoil(".json")
	if _, err := w.open().Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("after the record was spoilt: %v", err)
	}
	if !strings.Contains(w.log.String(), "is not read") {
		t.Errorf("the spoilt record is not in the log: %s", w.log.String())
	}
	w.unreachable(catalogAt)
	if _, err := w.open().Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Errorf("healed, with the network down: %v", err)
	}
}

// A server that takes the connection and says nothing holds a read no longer than its time, and what
// the admin sees and the row says is that the source does not answer.
func TestSilentServer(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.rows.add(sourceRow())
	x := w.open()
	x.net, x.readTimeout = endlessNet{w}, 50*time.Millisecond
	started := time.Now()
	s := w.state(x)
	if s.Code() != "source_unreachable" || s.State != StateUnread {
		t.Errorf("the source: %+v", s)
	}
	if _, err := x.Probe(t.Context(), sourceAt+"index.v3.json", nil); SourceCode(err) != "source_unreachable" {
		t.Errorf("a source to be added: %v", err)
	}
	_, err := x.Lookup(t.Context(), v3trusttest.Telegram, "")
	wantStale(t, err, "catalog_index")
	if took := time.Since(started); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
	if row := w.rows.get(v3trusttest.SourceID); row.Error != "source_unreachable" || row.FetchedAt == 0 {
		t.Errorf("the row: %+v", row)
	}
}

// A document that makes its reader panic is a fault of its place alone. The panel reads the same
// document at each start, and would never come up otherwise.
func TestReaderThatPanics(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	w.down = func(url string) (int, error) {
		if url == catalogAt+"addon.getmikan.telegram.json" || url == registryAt+"index.v3.json" {
			panic("a parser's mistake")
		}
		return 0, nil
	}
	x := w.open()
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err == nil || !strings.Contains(err.Error(), "broke its reader") {
		t.Errorf("a doc that breaks its reader: %v", err)
	}
	if _, err := x.Lookup(t.Context(), v3trusttest.YooKassa, ""); err != nil {
		t.Errorf("another addon of the catalog: %v", err)
	}
	_, err := x.Lookup(t.Context(), v3trusttest.Notes, "")
	wantStale(t, err, "community_index")
	if !strings.Contains(w.log.String(), "a parser's mistake") {
		t.Errorf("not in the log: %s", w.log.String())
	}
	if code := SourceCode(x.registry.lastErr()); code != "source_bad_answer" {
		t.Errorf("its code: %q", code)
	}

	// So is what the disk has of one: a release of mikan may read it in another way than the one
	// that kept it.
	w.back()
	kept := w.open()
	kept.now = func() time.Time { panic("a parser's mistake") }
	kept.recall(kept.catalog)
	if c := kept.catalog.atHand(); c != nil || kept.catalog.recorded().Root.SHA256 == "" {
		t.Errorf("the disk's copy that broke its reader: %+v, seen %+v", c, kept.catalog.recorded())
	}
	kept.now = w.clock
	if _, err := kept.Lookup(t.Context(), v3trusttest.YooKassa, ""); err != nil {
		t.Errorf("after it: %v", err)
	}
}

// A catalog the build knows a root of is not one that has not been published yet, however new the
// server: when its root is not there, that is a fault.
func TestPublishedCatalogThatIsNotThere(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	x := w.open()
	x.catalog.origin.SeqFloor = 400
	_, err := x.Lookup(t.Context(), v3trusttest.Telegram, "")
	wantStale(t, err, "catalog_index")
	if n := count(w.requests(), catalogAt+"index.v3.json"); n != 2 {
		t.Errorf("the root was asked for %d times, want twice", n)
	}
}

func (p *place) lastErr() error { _, err := p.cache.Last(); return err }

// A record of a form this build does not know is none, and what a spoilt one names leads out of the
// directory nowhere.
func TestRecordsAndDocumentsOfTheDisk(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := disk{dir: filepath.Join(dir, "index")}
	if err := d.putRecord("catalog", record{Root: signedDocument{SHA256: "a"}}); err != nil {
		t.Fatal(err)
	}
	if r, err := d.record("catalog"); err != nil || r.Root.SHA256 != "a" {
		t.Errorf("a record: %+v, %v", r, err)
	}
	if err := os.WriteFile(filepath.Join(d.dir, "catalog.json"), []byte(`{"format": 2, "root": {"sha256": "b"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err := d.record("catalog"); err == nil || r.Root.SHA256 != "" {
		t.Errorf("a record of another form: %+v, %v", r, err)
	}
	sha := v3trusttest.SHA256([]byte("x"))
	if err := d.putDocument(sha, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if b, ok := d.document(sha); !ok || string(b) != "x" {
		t.Errorf("a kept document: %q %v", b, ok)
	}
	for _, name := range []string{"../../secret", "", strings.ToUpper(sha), sha + "x"} {
		if b, ok := d.document(name); ok {
			t.Errorf("%q: %q", name, b)
		}
	}
}

// Without a data directory everything holds in memory; only the documents for the host are not there.
func TestNoDataDirectory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.dir = ""
	w.publishAll()
	x := w.open()
	if _, err := x.Lookup(t.Context(), v3trusttest.Telegram, ""); err != nil {
		t.Error(err)
	}
	if _, err := hostChain(t, x, inCatalog, v3trusttest.Telegram); !errors.Is(err, ErrNotKept) {
		t.Errorf("the documents for the host: %v", err)
	}
	x.sweep(t.Context())
	x.ForgetSource(v3trusttest.SourceID)
	if w.log.Len() > 0 {
		t.Errorf("logged: %s", w.log.String())
	}
}

// Once a day the disk is cleared of what no index names any more and of the records of removed
// sources. What is in force stays, and what was written lately, as it may be of a chain being read.
func TestSweepOfTheDisk(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	x := w.open()
	x.round(t.Context())
	for _, ref := range []string{v3trusttest.Telegram, v3trusttest.Notes, v3trusttest.Tools} {
		if _, err := x.Lookup(t.Context(), ref, ""); err != nil {
			t.Fatal(err)
		}
	}
	first := x.catalog.atHand().kept
	next := v3trusttest.Catalog(w.now)
	next.Seq++
	next.Timestamp.Seq++
	w.publish(catalogAt, next)
	x.round(t.Context())
	// The scanner of what is installed asks for its docs under each new root.
	if _, err := x.Snapshot(t.Context(), v3trusttest.Telegram); err != nil {
		t.Fatal(err)
	}
	w.rows.remove(v3trusttest.SourceID)

	has := func(sha string) bool { _, kept := x.disk.document(sha); return kept }
	x.sweep(t.Context())
	if !has(first.Root.SHA256) {
		t.Error("a document written lately is deleted")
	}
	old := time.Now().Add(-48 * time.Hour)
	err := filepath.WalkDir(w.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return os.Chtimes(path, old, old)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.dir, documentsDir, ".half.tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(w.dir, documentsDir, ".half.tmp"), old, old); err != nil {
		t.Fatal(err)
	}
	w.mu.Lock()
	w.now = time.Now()
	w.mu.Unlock()
	x.sweep(t.Context())
	if has(first.Root.SHA256) || has(first.Timestamp.SHA256) {
		t.Error("the root and the freshness before are kept")
	}
	w.mu.Lock()
	w.now = v3trusttest.Now
	w.mu.Unlock()
	if r, err := x.disk.record(recordOf(v3trusttest.SourceID)); err != nil || r.Root.SHA256 != "" {
		t.Errorf("the record of a removed source: %+v, %v", r, err)
	}
	if left, _ := filepath.Glob(filepath.Join(w.dir, documentsDir, ".*")); len(left) > 0 {
		t.Errorf("left of a crash: %v", left)
	}
	w.unreachable("https://")
	x = w.open()
	for _, ref := range []string{v3trusttest.Telegram, v3trusttest.Notes} {
		if _, err := x.Lookup(t.Context(), ref, ""); err != nil {
			t.Errorf("%s from the disk alone: %v", ref, err)
		}
	}
}

// A document longer than any may be is not read to its end, and a server that answers nothing holds
// no read for longer than its time: the way out to sources has both limits, for mikan's own
// releases too.
func TestLimitsOfTheWayOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.publishAll()
	w.mu.Lock()
	w.files[registryAt+"index.v3.json"] = make([]byte, documentMax+1)
	w.down = func(url string) (int, error) {
		if strings.HasPrefix(url, sourceAt) {
			return http.StatusServiceUnavailable, addons.ErrSourceUnreachable
		}
		return 0, nil
	}
	w.mu.Unlock()
	x := w.open()
	x.round(t.Context())
	_, f, err := x.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Of(inRegistry); !errors.Is(got.Err, addons.ErrSourceTooLarge) || got.State != StateUnread {
		t.Errorf("a root over 1 MiB: %+v", got)
	}
	if got := f.Of(inSource); SourceCode(got.Err) != "source_unreachable" || got.State != StateUnread {
		t.Errorf("a source that is down: %+v", got)
	}
	if got := f.Of(inCatalog); got.State != StateFresh {
		t.Errorf("the catalog beside them: %+v", got)
	}
}
