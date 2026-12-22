package v3trust_test

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// verdict is Verdict where every doc is at hand.
func verdict(t *testing.T, b v3trust.Build, at time.Time, indexes ...*v3trust.Index) v3trust.Decision {
	t.Helper()
	d, err := v3trust.Verdict(b, at, indexes...)
	if err != nil {
		t.Errorf("%+v: %v", b, err)
	}
	return d
}

// indexes are the fixtures' indexes after each was changed by its function, nil for none.
func indexes(t *testing.T, catalog, registry, source func(r *v3trusttest.Release)) []*v3trust.Index {
	t.Helper()
	var out []*v3trust.Index
	for _, c := range []struct {
		r      v3trusttest.Release
		change func(r *v3trusttest.Release)
	}{{v3trusttest.Catalog(now), catalog}, {v3trusttest.Registry(now), registry}, {v3trusttest.Source(now), source}} {
		if c.change != nil {
			c.change(&c.r)
		}
		out = append(out, c.r.Index(t, now))
	}
	return out
}

// own is the fixtures' index of the origin the build of a name came from, as it is at a time: nil for
// the admin's own.
func own(t *testing.T, build string, at time.Time) *v3trust.Index {
	t.Helper()
	switch build {
	case "catalog":
		return v3trusttest.Catalog(at).Index(t, at)
	case "registry":
		return v3trusttest.Registry(at).Index(t, at)
	case "source":
		return v3trusttest.Source(at).Index(t, at)
	}
	return nil
}

func builds() map[string]v3trust.Build {
	fp := func(name string) string { return v3trusttest.Fingerprint(v3trusttest.Key(name)) }
	return map[string]v3trust.Build{
		"catalog":  {Kind: v3auth.SourceCatalog, Ref: v3trusttest.Telegram, Version: "3.0.2", SignerFP: fp("getmikan 2")},
		"registry": {Kind: v3auth.SourceRegistry, Ref: v3trusttest.Referrals, Version: "1.4.0", SignerFP: fp("acme 3")},
		"source":   {Kind: v3auth.SourceThirdParty, SourceID: v3trusttest.SourceID, Ref: v3trusttest.Tools, Version: "0.2.0", SignerFP: fp("solo")},
		"another source": {Kind: v3auth.SourceThirdParty, SourceID: v3trusttest.SourceID + 1, Ref: "acme/other", Version: "1.0.0",
			SignerFP: fp("acme 3")},
		"local":    {Kind: v3auth.SourceLocal, Ref: "acme/own", Version: "1.0.0", SignerFP: fp("acme 3")},
		"unsigned": {Kind: v3auth.SourceLocal, Ref: "local/own", Version: "1.0.0"},
	}
}

// Nothing speaks against what the fixtures list as it is, and it installs.
func TestVerdictOfGoodBuilds(t *testing.T) {
	all := indexes(t, nil, nil, nil)
	mirror := v3trusttest.Release{Kind: v3auth.SourceThirdParty, SourceID: v3trusttest.SourceID + 1, Key: v3trusttest.Key("mirror"), Seq: 1,
		Expires: now.AddDate(0, 0, 25), Addons: []v3trusttest.Addon{{Ref: "acme/other", Keys: []ed25519.PrivateKey{v3trusttest.Key("acme 3")},
			Versions: []v3trusttest.Version{{Version: "1.0.0"}}}}}
	all = append(all, mirror.Index(t, now))
	for name, b := range builds() {
		if d := verdict(t, b, now, all...); d != (v3trust.Decision{}) || d.Refusal() != nil {
			t.Errorf("%s: %+v", name, d)
		}
		if d, err := v3trust.InstallVerdict(b, now, all...); d != (v3trust.Decision{}) || err != nil {
			t.Errorf("%s to install: %+v, %v", name, d, err)
		}
	}
	for name, r := range releases() {
		for _, a := range r.Addons {
			latest := a.Versions[len(a.Versions)-1].Version
			v, err := link(r, a.Ref, latest)
			if err != nil {
				t.Fatal(err)
			}
			if d, err := v3trust.InstallVerdict(v.Build(), now, all...); d.Reason != "" || err != nil {
				t.Errorf("%s: %s %s: %+v, %v", name, a.Ref, latest, d, err)
			}
		}
	}
}

// Who revokes what (В6): the catalog everything, the registry what came from it and from sources,
// a source its own alone. Keys, whole addons and versions alike.
func TestWhoseRevocationHolds(t *testing.T) {
	holds := map[string][]string{
		"catalog":  {"catalog", "registry", "source", "another source", "local", "unsigned"},
		"registry": {"registry", "source", "another source"},
		"source":   {"source"},
	}
	for by, r := range releases() {
		for name, b := range builds() {
			want := false
			for _, n := range holds[by] {
				want = want || n == name
			}
			key, ref := r, r
			key.RevokedKeys = []v3trusttest.Revoked{{What: b.SignerFP, Reason: "stolen", At: now.Add(-time.Hour)}}
			ref.RevokedRefs = []v3trusttest.Revoked{{What: b.Ref, Reason: "steals", At: now.Add(-time.Hour)}}
			if b.SignerFP != "" {
				check(t, by+"'s key of "+name, verdict(t, b, now, key.Index(t, now)), want, v3trust.Decision{
					Reason: v3auth.SuspendKeyRevoked, By: r.Kind, Note: "stolen", At: now.Add(-time.Hour)})
			}
			check(t, by+"'s ref of "+name, verdict(t, b, now, ref.Index(t, now)), want, v3trust.Decision{
				Reason: v3auth.SuspendRevoked, By: r.Kind, Note: "steals", At: now.Add(-time.Hour)})
		}
	}
}

func check(t *testing.T, what string, got v3trust.Decision, want bool, decision v3trust.Decision) {
	t.Helper()
	if !want {
		decision = v3trust.Decision{}
	}
	if got != decision {
		t.Errorf("%s: %+v, want %+v", what, got, decision)
	}
}

// A version is judged by the doc of its addon: revoked by name, or below min_safe_version. The
// registry's doc of a ref holds for what a source gave under that ref as well, and never for the
// catalog's or the admin's own.
func TestVerdictOfVersions(t *testing.T) {
	all := indexes(t, nil, nil, nil)
	revoked := func(by v3auth.SourceKind, note string) v3trust.Decision {
		return v3trust.Decision{Reason: v3auth.SuspendRevoked, By: by, Note: note, At: time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)}
	}
	outdated := func(by v3auth.SourceKind, safe string) v3trust.Decision {
		return v3trust.Decision{Reason: v3auth.SuspendOutdated, By: by, MinSafeVersion: safe}
	}
	catalog, registry := v3auth.SourceCatalog, v3auth.SourceRegistry
	for _, c := range []struct {
		kind     v3auth.SourceKind
		ref      string
		version  string
		decision v3trust.Decision
	}{
		{catalog, v3trusttest.Telegram, "3.0.0", revoked(catalog, "token leaked into the log")},
		{catalog, v3trusttest.Telegram, "2.9.9", outdated(catalog, "3.0.1")},
		{catalog, v3trusttest.Telegram, "3.0.1-rc.1", outdated(catalog, "3.0.1")},
		{catalog, v3trusttest.Telegram, "3.0.1", v3trust.Decision{}},
		{catalog, v3trusttest.Telegram, "3.1.0", v3trust.Decision{}},
		{registry, v3trusttest.Notes, "2.0.0-rc.2", revoked(registry, "lost data")},
		{registry, v3trusttest.Notes, "1.9.0", outdated(registry, "2.0.0-rc.1")},
		{registry, v3trusttest.Notes, "2.0.0", v3trust.Decision{}},
		{v3auth.SourceThirdParty, v3trusttest.Notes, "1.9.0", outdated(registry, "2.0.0-rc.1")},
		{v3auth.SourceThirdParty, v3trusttest.Notes, "2.0.0-rc.2", revoked(registry, "lost data")},
		{v3auth.SourceLocal, v3trusttest.Notes, "1.9.0", v3trust.Decision{}},
	} {
		// The source is not the fixtures' one, which would miss the ref.
		b := v3trust.Build{Kind: c.kind, Ref: c.ref, Version: c.version, SignerFP: v3trusttest.Fingerprint(v3trusttest.Key("x"))}
		if got := verdict(t, b, now, all...); got != c.decision {
			t.Errorf("%s %s from the %s: %+v, want %+v", c.ref, c.version, c.kind, got, c.decision)
		}
	}
}

// An addon gone from the root it came from is revoked, for the reason revoked_refs has or without
// one (§2.7, В5). To what came from elsewhere the same absence says nothing.
func TestGoneFromTheRoot(t *testing.T) {
	drop := func(r *v3trusttest.Release) { r.Addons = r.Addons[1:] }
	for name, c := range map[string]struct {
		indexes []*v3trust.Index
		by      v3auth.SourceKind
	}{
		"catalog":  {indexes(t, drop, nil, nil), v3auth.SourceCatalog},
		"registry": {indexes(t, nil, drop, nil), v3auth.SourceRegistry},
		"source":   {indexes(t, nil, nil, drop), v3auth.SourceThirdParty},
	} {
		if got := verdict(t, builds()[name], now, c.indexes...); got != (v3trust.Decision{Reason: v3auth.SuspendRevoked, By: c.by}) {
			t.Errorf("gone from the %s: %+v", name, got)
		}
		for other, b := range builds() {
			if other == name {
				continue
			}
			if got := verdict(t, b, now, c.indexes...); got != (v3trust.Decision{}) {
				t.Errorf("gone from the %s, a build from the %s: %+v", name, other, got)
			}
		}
	}

	// The same ref from a source stays when the registry drops it, and the other way round.
	fromSource := builds()["source"]
	fromSource.Ref, fromSource.Version = v3trusttest.Referrals, "1.4.1"
	if got := verdict(t, fromSource, now, indexes(t, nil, drop, nil)...); got != (v3trust.Decision{}) {
		t.Errorf("the registry dropped the ref of a source's: %+v", got)
	}
	withReason := func(r *v3trusttest.Release) {
		drop(r)
		r.RevokedRefs = append(r.RevokedRefs, v3trusttest.Revoked{What: v3trusttest.Referrals, Reason: "sold to somebody", At: now})
	}
	got := verdict(t, builds()["registry"], now, indexes(t, nil, withReason, nil)...)
	if want := (v3trust.Decision{Reason: v3auth.SuspendRevoked, By: v3auth.SourceRegistry, Note: "sold to somebody", At: now}); got != want {
		t.Errorf("gone with a reason: %+v, want %+v", got, want)
	}
	// The official one a source has dropped or never had is not the source's to revoke.
	if got := verdict(t, builds()["another source"], now, indexes(t, nil, nil, drop)...); got != (v3trust.Decision{}) {
		t.Errorf("the index of one source on the addon of another: %+v", got)
	}
}

// everything is r with all the builds revoked: their keys, their refs, and none of them listed.
func everything(r *v3trusttest.Release) {
	r.Addons = nil
	for _, b := range builds() {
		r.RevokedRefs = append(r.RevokedRefs, v3trusttest.Revoked{What: b.Ref, Reason: "gone"})
		if b.SignerFP != "" {
			r.RevokedKeys = append(r.RevokedKeys, v3trusttest.Revoked{What: b.SignerFP, Reason: "gone"})
		}
	}
}

// A document out of date, of an unknown format or broken revokes nothing: whatever it says, what
// is installed runs on (§2.4, §2.7).
func TestStaleAndUnreadableRevokeNothing(t *testing.T) {
	all := indexes(t, everything, everything, everything)
	for name, b := range builds() {
		if d := verdict(t, b, now, all...); d.Reason == "" {
			t.Fatalf("%s: the documents in force say nothing, the test proves nothing", name)
		}
		// 7 days of the catalog's freshness and of the registry are over, 30 of the source too.
		late := now.AddDate(0, 0, 40)
		if d := verdict(t, b, late, all...); d != (v3trust.Decision{}) || d.Refusal() != nil {
			t.Errorf("%s by documents out of date: %+v", name, d)
		}
		withoutFreshness := &v3trust.Index{Root: all[0].Root, Docs: all[0].Docs}
		if d := verdict(t, b, now, withoutFreshness, nil, &v3trust.Index{}); d != (v3trust.Decision{}) {
			t.Errorf("%s by a catalog without its freshness: %+v", name, d)
		}
		if d := verdict(t, b, now); d != (v3trust.Decision{}) {
			t.Errorf("%s by nothing: %+v", name, d)
		}
	}

	// A doc of its addon out of date says nothing either.
	old := v3trust.Build{Kind: v3auth.SourceRegistry, Ref: v3trusttest.Notes, Version: "1.9.0"}
	x := v3trusttest.Registry(now).Index(t, now)
	if verdict(t, old, now, x).Reason != v3auth.SuspendOutdated {
		t.Fatal("the version is not below the safe one, the test proves nothing")
	}
	if d := verdict(t, old, now.AddDate(0, 0, 8), x); d != (v3trust.Decision{}) {
		t.Errorf("a doc out of date: %+v", d)
	}

	// What cannot be read gives no root at all, so there is nothing to revoke by.
	for name, r := range releases() {
		everything(&r)
		for what, change := range map[string]func(doc v3trusttest.Doc){
			"another format":   func(doc v3trusttest.Doc) { doc["format"] = 4 },
			"an unknown field": func(doc v3trusttest.Doc) { doc["revoked_everything"] = true },
			"a broken entry":   func(doc v3trusttest.Doc) { doc["revoked_refs"] = "all" },
			"no list of addons": func(doc v3trusttest.Doc) {
				delete(doc, "addons")
			},
			"a null for the list": func(doc v3trusttest.Doc) { doc["addons"] = nil },
		} {
			kinds := map[string]string{"catalog": "catalog_index", "registry": "community_index", "source": "source_index"}
			if root, err := verifyRoot(edited(r, kinds[name], "", change)); err == nil || root != nil {
				t.Errorf("%s, %s: taken", name, what)
			}
		}
	}
}

// What a root has revoked stays closed to an install after the root is out of date, though it
// suspends nothing any more: keys, addons, versions, what is below the safe one and what is gone
// from its own root. The install is told besides that the index is out of date (§2.4).
func TestRevokedStaysClosedToAnInstall(t *testing.T) {
	late := now.AddDate(0, 0, 40)
	documents := map[string]string{"catalog": "catalog_timestamp", "registry": "community_index", "source": "source_index"}
	version := func(r *v3trusttest.Release) {
		r.Addons[0].Revoked = []v3trusttest.Revoked{{What: "1.4.0", Reason: "lost data"}}
	}
	safe := func(r *v3trusttest.Release) { r.Addons[0].MinSafe = "1.5.0" }
	drop := func(r *v3trusttest.Release) { r.Addons = r.Addons[1:] }
	for name, c := range map[string]struct {
		build, by   string // of builds, and whose index speaks
		change      func(r *v3trusttest.Release)
		code, value string
	}{
		"the catalog on its own":         {"catalog", "catalog", everything, "publisher_revoked", ""},
		"the registry on its own":        {"registry", "registry", everything, "publisher_revoked", ""},
		"a source on its own":            {"source", "source", everything, "publisher_revoked", ""},
		"the catalog on the registry's":  {"registry", "catalog", everything, "publisher_revoked", ""},
		"the catalog on the admin's own": {"local", "catalog", everything, "publisher_revoked", ""},
		"the catalog on an unsigned one": {"unsigned", "catalog", everything, "addon_revoked", ""},
		"the registry on a source's":     {"source", "registry", everything, "publisher_revoked", ""},
		"a version":                      {"registry", "registry", version, "addon_revoked", ""},
		"a version below the safe one":   {"registry", "registry", safe, "version_unsafe", "1.5.0"},
		"an addon that is gone from it":  {"registry", "registry", drop, "addon_revoked", ""},
	} {
		t.Run(name, func(t *testing.T) {
			b, by := builds()[c.build], releases()[c.by]
			c.change(&by)
			x := by.Index(t, now)
			with := func(at time.Time) []*v3trust.Index {
				if c.build == c.by {
					return []*v3trust.Index{x}
				}
				return []*v3trust.Index{x, own(t, c.build, at)}
			}
			want := verdict(t, b, now, x)
			if want.Reason == "" {
				t.Fatal("the index in force says nothing, the test proves nothing")
			}
			if d, err := v3trust.InstallVerdict(b, now, with(now)...); d != want || err != nil {
				t.Errorf("in force: %+v, %v, want %+v", d, err, want)
			}
			if d := verdict(t, b, late, with(late)...); d != (v3trust.Decision{}) {
				t.Errorf("out of date it suspends: %+v", d)
			}
			d, err := v3trust.InstallVerdict(b, late, with(late)...)
			if d != want {
				t.Errorf("out of date: %+v, want %+v", d, want)
			}
			wantRefusal(t, d.Refusal(), c.code, c.value)
			wantRefusal(t, err, "catalog_stale", documents[c.by])
		})
	}
}

// An index out of date does not know what was revoked since, so an install is told of each that has
// a say, whatever the Decision (§2.4): of its own origin's first, as whoever may go on without
// another's never does without its own. What is not at hand at all is told before that.
func TestInstallVerdictTellsWhatIsNotKnown(t *testing.T) {
	late := now.AddDate(0, 0, 8) // the catalog's freshness and the registry are over, the source is not
	catalog, registry, source := v3trusttest.Catalog(now).Index(t, now), v3trusttest.Registry(now).Index(t, now), v3trusttest.Source(now).Index(t, now)
	freshCatalog, freshRegistry := v3trusttest.Catalog(late).Index(t, late), v3trusttest.Registry(late).Index(t, late)
	stale := func(document string) func(error) bool {
		return func(err error) bool {
			var e *spec.InstallError
			return errors.As(err, &e) && e.Code == v3trust.CodeCatalogStale && e.Value == document
		}
	}
	incomplete := func(err error) bool { return errors.Is(err, v3trust.ErrIncomplete) }
	known := func(err error) bool { return err == nil }
	for name, c := range map[string]struct {
		build   string
		indexes []*v3trust.Index
		want    func(error) bool
	}{
		"all in force":                              {"registry", []*v3trust.Index{freshCatalog, freshRegistry}, known},
		"the catalog out of date":                   {"registry", []*v3trust.Index{catalog, freshRegistry}, stale("catalog_timestamp")},
		"its own out of date":                       {"registry", []*v3trust.Index{freshCatalog, registry}, stale("community_index")},
		"its own and the catalog":                   {"registry", []*v3trust.Index{catalog, registry}, stale("community_index")},
		"the same in another order":                 {"registry", []*v3trust.Index{registry, catalog}, stale("community_index")},
		"the registry on a source's":                {"source", []*v3trust.Index{freshCatalog, registry, source}, stale("community_index")},
		"the catalog's":                             {"catalog", []*v3trust.Index{catalog, freshRegistry}, stale("catalog_timestamp")},
		"what has no say":                           {"catalog", []*v3trust.Index{freshCatalog, registry}, known},
		"the admin's own, by a catalog out of date": {"local", []*v3trust.Index{catalog, registry}, stale("catalog_timestamp")},
		"the admin's own, by a catalog in force":    {"local", []*v3trust.Index{freshCatalog, registry}, known},
		"the admin's own, and no catalog yet":       {"unsigned", nil, known},
		"its own not given":                         {"registry", []*v3trust.Index{freshCatalog, nil, {}}, incomplete},
		"another source's in its place":             {"another source", []*v3trust.Index{freshCatalog, freshRegistry, source}, incomplete},
		"a doc not at hand":                         {"registry", []*v3trust.Index{freshCatalog, {Root: freshRegistry.Root}}, incomplete},
		"a doc not at hand, all out of date":        {"registry", []*v3trust.Index{catalog, {Root: registry.Root}}, incomplete},
	} {
		if d, err := v3trust.InstallVerdict(builds()[c.build], late, c.indexes...); d != (v3trust.Decision{}) || !c.want(err) {
			t.Errorf("%s: %+v, %v", name, d, err)
		}
	}
}

// An index nobody could read is not one that was never published (Unread): what it revokes is not
// known, so an install it has a say on is told its root's name, and nothing that runs is suspended.
func TestAnIndexThatWasNotRead(t *testing.T) {
	catalog, registry, source := v3trusttest.Catalog(now), v3trusttest.Registry(now), v3trusttest.Source(now)
	noCatalog, noRegistry, noSource := v3trust.Unread(catalog.Origin()), v3trust.Unread(registry.Origin()), v3trust.Unread(source.Origin())
	atHand := map[string]*v3trust.Index{"registry": registry.Index(t, now), "source": source.Index(t, now)}
	for name, c := range map[string]struct {
		build   string
		indexes []*v3trust.Index
		want    string // the document of catalog_stale, "" for an install nothing holds back
	}{
		"the catalog on its own":            {"catalog", []*v3trust.Index{noCatalog}, "catalog_index"},
		"the catalog on the registry's":     {"registry", []*v3trust.Index{noCatalog, atHand["registry"]}, "catalog_index"},
		"the catalog on a source's":         {"source", []*v3trust.Index{noCatalog, atHand["registry"], atHand["source"]}, "catalog_index"},
		"the catalog on the admin's own":    {"local", []*v3trust.Index{noCatalog}, "catalog_index"},
		"the registry on its own":           {"registry", []*v3trust.Index{noRegistry}, "community_index"},
		"the registry on a source's":        {"source", []*v3trust.Index{noRegistry, atHand["source"]}, "community_index"},
		"its own before the catalog":        {"source", []*v3trust.Index{noCatalog, noRegistry, noSource}, "source_index"},
		"the registry on the admin's own":   {"local", []*v3trust.Index{noRegistry}, ""},
		"another source on a source's":      {"source", []*v3trust.Index{v3trust.Unread(v3trust.Source(v3trusttest.SourceID+1, nil)), atHand["source"]}, ""},
		"no catalog published, registry's":  {"registry", []*v3trust.Index{nil, atHand["registry"]}, ""},
		"no catalog published, source's":    {"source", []*v3trust.Index{atHand["source"]}, ""},
		"no catalog published, admin's own": {"local", nil, ""},
		"no registry published, a source's": {"source", []*v3trust.Index{nil, nil, atHand["source"]}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			b := builds()[c.build]
			if d := verdict(t, b, now, c.indexes...); d != (v3trust.Decision{}) {
				t.Errorf("it suspends: %+v", d)
			}
			d, err := v3trust.InstallVerdict(b, now, c.indexes...)
			if d != (v3trust.Decision{}) {
				t.Errorf("decision %+v", d)
			}
			if c.want == "" {
				if err != nil {
					t.Error(err)
				}
				return
			}
			wantRefusal(t, err, "catalog_stale", c.want)
		})
	}

	// What another index revokes is the answer all the same.
	everything(&registry)
	d, err := v3trust.InstallVerdict(builds()["registry"], now, noCatalog, registry.Index(t, now))
	wantRefusal(t, d.Refusal(), "publisher_revoked", "")
	wantRefusal(t, err, "catalog_stale", "catalog_index")
	if until := noCatalog.FreshUntil(); !until.IsZero() {
		t.Errorf("fresh until %s", until)
	}
}

// A doc verified under another root is none of this index's: the root in force may have another
// one of the same ref.
func TestVerdictTakesTheDocsOfItsRootAlone(t *testing.T) {
	x := v3trusttest.Registry(now).Index(t, now)
	next := v3trusttest.Registry(now)
	next.Seq++
	next.Addons[1].MinSafe, next.Addons[1].Revoked = "", nil
	later := next.Index(t, now)
	old := v3trust.Build{Kind: v3auth.SourceRegistry, Ref: v3trusttest.Notes, Version: "1.9.0"}
	for name, docs := range map[string]map[string]*v3trust.Document{
		"the doc of the root before": x.Docs,
		"the doc of another addon":   {v3trusttest.Notes: later.Docs[v3trusttest.Referrals]},
		"no doc":                     nil,
	} {
		mixed := &v3trust.Index{Root: later.Root, Docs: docs}
		d, err := v3trust.Verdict(old, now, mixed)
		if d != (v3trust.Decision{}) || !errors.Is(err, v3trust.ErrIncomplete) {
			t.Errorf("by %s: %+v, %v", name, d, err)
		}
		// What the root itself says needs no doc, and an index out of date needs none either.
		gone := old
		gone.Ref = "beta/gone"
		if d := verdict(t, gone, now, mixed); d.Reason != v3auth.SuspendRevoked {
			t.Errorf("gone from the root, with %s: %+v", name, d)
		}
		if d := verdict(t, old, now.AddDate(0, 0, 8), mixed); d != (v3trust.Decision{}) {
			t.Errorf("out of date, by %s: %+v", name, d)
		}
	}
}

// Of several reasons the one hardest to lift counts, whichever index says it and in whatever
// order they come; each has its answer to an install (Р34).
func TestTheHardestReasonCounts(t *testing.T) {
	b := v3trust.Build{Kind: v3auth.SourceRegistry, Ref: v3trusttest.Notes, Version: "1.9.0", SignerFP: v3trusttest.Fingerprint(v3trusttest.Key("beta"))}
	outdated := v3trusttest.Registry(now).Index(t, now)
	ref := v3trusttest.Catalog(now)
	ref.RevokedRefs = []v3trusttest.Revoked{{What: b.Ref, Reason: "steals"}}
	key := v3trusttest.Registry(now)
	key.RevokedKeys = []v3trusttest.Revoked{{What: b.SignerFP, Reason: "stolen"}}
	key.RevokedRefs = ref.RevokedRefs
	for name, c := range map[string]struct {
		indexes     []*v3trust.Index
		reason      v3auth.SuspendReason
		by          v3auth.SourceKind
		code, value string
	}{
		"below the safe version":      {[]*v3trust.Index{outdated}, v3auth.SuspendOutdated, v3auth.SourceRegistry, "version_unsafe", "2.0.0-rc.1"},
		"and revoked by the catalog":  {[]*v3trust.Index{outdated, ref.Index(t, now)}, v3auth.SuspendRevoked, v3auth.SourceCatalog, "addon_revoked", ""},
		"and its key by the registry": {[]*v3trust.Index{ref.Index(t, now), key.Index(t, now)}, v3auth.SuspendKeyRevoked, v3auth.SourceRegistry, "publisher_revoked", ""},
	} {
		for range 2 {
			d := verdict(t, b, now, c.indexes...)
			if d.Reason != c.reason || d.By != c.by {
				t.Errorf("%s: %+v", name, d)
			}
			wantRefusal(t, d.Refusal(), c.code, c.value)
			c.indexes[0], c.indexes[len(c.indexes)-1] = c.indexes[len(c.indexes)-1], c.indexes[0]
		}
	}
}
