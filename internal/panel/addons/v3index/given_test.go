package v3index

import (
	"slices"
	"strings"
	"testing"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/panel/secure"
)

// givenOf is r as the host gives it to the panel, with every document of its addons.
func givenOf(r v3trusttest.Release) GivenCatalog {
	files := r.Files()
	g := GivenCatalog{Root: files[v3trust.RootFile], RootSig: files[v3trust.RootFile+".sig"],
		Timestamp: files[v3trust.TimestampFile], TimestampSig: files[v3trust.TimestampFile+".sig"]}
	for _, b := range files {
		g.Documents = append(g.Documents, b)
	}
	return g
}

// What the panel has read after the catalog of a plan it gives with the doc of the addon asked for, and
// nothing while there is none.
func TestTheCatalogAfterThatOfAPlan(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	plan, x := v3trusttest.Catalog(w.now), w.open()
	root := plan.Index(t, w.now).Root
	newer := func() *v3trust.Index { return x.Newer(t.Context(), root, v3trusttest.Telegram) }
	if newer() != nil {
		t.Error("a panel that has read none gives one")
	}
	if err := x.Take(givenOf(plan)); err != nil || newer() != nil {
		t.Errorf("that of the plan is no newer: %v", err)
	}
	later := v3trusttest.Catalog(w.now)
	later.Seq++
	later.Timestamp.Seq++
	i := slices.IndexFunc(later.Addons, func(a v3trusttest.Addon) bool { return a.Ref == v3trusttest.Telegram })
	version := later.Addons[i].Versions[0].Version
	later.Addons[i].Revoked = []v3trusttest.Revoked{{What: version, Reason: "lost data"}}
	w.publish(catalogAt, later)
	x.round(t.Context())
	index := newer()
	if index == nil || index.Docs[v3trusttest.Telegram] == nil {
		t.Fatalf("the newer one is %+v", index)
	}
	if _, revoked := index.Docs[v3trusttest.Telegram].Revoked[version]; !revoked {
		t.Error("it does not tell of the version that is revoked")
	}
}

// The panel goes on by the catalog the host has read, without the network, and gives the host its documents
// back. What it reads later is no older, though the read began before.
func TestTheCatalogOfTheHostIsTaken(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	older := v3trusttest.Catalog(w.now)
	w.publish(catalogAt, older)
	newer := v3trusttest.Catalog(w.now)
	newer.Seq++
	x := w.open()
	rootOf := func(x *Index) string {
		t.Helper()
		chains, err := x.HostChains(t.Context(), []Listing{{inCatalog, v3trusttest.Telegram}})
		if err != nil || chains[0].Err != nil {
			t.Fatalf("%v, %v", err, chains[0].Err)
		}
		var names []string
		for _, d := range chains[0].Documents {
			names = append(names, d.Name)
		}
		if want := []string{"catalog_index", "catalog_timestamp", "addon_doc"}; !slices.Equal(names[:3], want) {
			t.Fatalf("the host is given %v", names)
		}
		return chains[0].Documents[0].SHA256
	}
	took := false
	w.before = func(url string) { // the read of the older one is under way
		if took || !strings.HasPrefix(url, catalogAt) {
			return
		}
		took = true
		w.mu.Unlock()
		defer w.mu.Lock()
		if err := x.Take(givenOf(newer)); err != nil {
			t.Error(err)
		}
	}
	x.round(t.Context())
	if !took {
		t.Fatal("the catalog was not read")
	}
	w.before = nil
	w.unreachable(catalogAt)
	want := secure.SHA256Hex(string(newer.Files()[v3trust.RootFile]))
	if got := rootOf(x); got != want {
		t.Errorf("the panel goes by the root %s, want that of the host, %s", got, want)
	}
	if got := rootOf(w.open()); got != want {
		t.Errorf("after a restart it goes by %s", got)
	}

	if err := x.Take(givenOf(older)); err != nil || rootOf(x) != want {
		t.Errorf("an older one takes its place: %v", err)
	}
	forged := newer
	forged.Seq, forged.Key = newer.Seq+1, v3trusttest.Key("stranger")
	if err := x.Take(givenOf(forged)); err == nil || rootOf(x) != want {
		t.Errorf("one of a stranger is taken: %v", err)
	}
}
