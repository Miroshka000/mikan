package v3trust_test

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
	"mikan/internal/release"
)

func fingerprints(names ...string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = v3trusttest.Fingerprint(v3trusttest.Key(name))
	}
	return out
}

func public(name string) ed25519.PublicKey { return v3trusttest.Public(v3trusttest.Key(name)) }

func fingerprint(name string) string { return v3trusttest.Fingerprint(v3trusttest.Key(name)) }

// installed is an installation of the key of a name, which belonged to the keys of former before.
func installed(name string, former ...string) v3trust.Installed {
	return v3trust.Installed{FP: fingerprint(name), Key: public(name), Former: fingerprints(former...)}
}

// rotated verifies r whole and follows the publisher of ref from an installation of the key of a
// name.
func rotated(t *testing.T, r v3trusttest.Release, ref, from string) ([]string, error) {
	t.Helper()
	x := r.Index(t, now)
	return v3trust.VerifyRotation(x.Docs[ref], installed(from), now, x)
}

// revoke is r with the keys of names revoked.
func revoke(r v3trusttest.Release, names ...string) v3trusttest.Release {
	for _, fp := range fingerprints(names...) {
		r.RevokedKeys = append(slices.Clone(r.RevokedKeys), v3trusttest.Revoked{What: fp, Reason: "stolen"})
	}
	return r
}

// An installation goes on from the key it began with to the current one, over two rotations in a
// row and from the middle; from the current key there is nowhere to go, and another's key is
// another publisher.
func TestVerifyRotation(t *testing.T) {
	r := v3trusttest.Registry(now)
	for from, want := range map[string][]string{
		"acme": fingerprints("acme", "acme 2", "acme 3"), "acme 2": fingerprints("acme 2", "acme 3"), "acme 3": fingerprints("acme 3"),
	} {
		if got, err := rotated(t, r, v3trusttest.Referrals, from); err != nil || !slices.Equal(got, want) {
			t.Errorf("from %s: %v, %v, want %v", from, got, err, want)
		}
	}
	for _, from := range []string{"beta", "somebody"} {
		_, err := rotated(t, r, v3trusttest.Referrals, from)
		wantRefusal(t, err, "publisher_mismatch", "")
	}
	if got, err := rotated(t, r, v3trusttest.Notes, "beta"); err != nil || !slices.Equal(got, fingerprints("beta")) {
		t.Errorf("a key that never changed: %v, %v", got, err)
	}
	x := r.Index(t, now)
	doc := x.Docs[v3trusttest.Referrals]
	for name, want := range map[string]bool{"acme": false, "acme 2": true, "acme 3": true, "beta": false} {
		if key := doc.KeyOf(fingerprint(name)); (key != nil) != want || want && !key.Equal(public(name)) {
			t.Errorf("the chain has the key %s: %t, want %t", name, key != nil, want)
		}
	}

	// Of the first key the chain has the fingerprint alone, so the installation brings the key: no
	// other one, nor a part of it, proves who signed the first rotation. The later ones it need not.
	for name, key := range map[string]ed25519.PublicKey{"none": nil, "another": public("acme 2"), "a part of it": public("acme")[:31]} {
		_, err := v3trust.VerifyRotation(doc, v3trust.Installed{FP: fingerprint("acme"), Key: key}, now, x)
		t.Run("from the first key by "+name, func(t *testing.T) { wantRefusal(t, err, "publisher_mismatch", "") })
		got, err := v3trust.VerifyRotation(doc, v3trust.Installed{FP: fingerprint("acme 2"), Key: key}, now, x)
		if want := fingerprints("acme 2", "acme 3"); err != nil || !slices.Equal(got, want) {
			t.Errorf("from the second key by %s: %v, %v, want %v", name, got, err, want)
		}
	}
}

// Two rotations of one key, A to B and A to C, cannot stand in one chain; and an installation
// that went to B does not go over to C when the publisher's doc tells the other way.
func TestRotationForks(t *testing.T) {
	_, _, err := document(edited(v3trusttest.Registry(now), "publisher_rotate", "acme@1", func(doc v3trusttest.Doc) {
		doc["old_fp"] = v3trusttest.Fingerprint(v3trusttest.Key("acme"))
	}), v3trusttest.Referrals)
	wantFault(t, err, "publisher_rotate", v3trust.ErrMalformed)

	r := v3trusttest.Registry(now)
	r.Addons[0].Keys = []ed25519.PrivateKey{v3trusttest.Key("acme"), v3trusttest.Key("acme's other")}
	r.Addons[0].Versions = r.Addons[0].Versions[2:]
	_, err = rotated(t, r, v3trusttest.Referrals, "acme 2")
	wantRefusal(t, err, "publisher_mismatch", "")
}

// Each rotation is signed by the key before it. That of the first key, which the chain has the
// fingerprint of alone, shows when the key comes: until then the doc is read, and no installation
// of that key goes along.
func TestForgedRotations(t *testing.T) {
	forge := func(i int, sig func(body []byte) string) v3trusttest.Release {
		return edited(v3trusttest.Registry(now), "publisher_doc", "acme", func(doc v3trusttest.Doc) {
			r := doc["rotations"].([]v3trusttest.Doc)[i]
			body, err := base64.StdEncoding.DecodeString(r["doc"].(string))
			if err != nil {
				t.Fatal(err)
			}
			r["sig"] = sig(body)
		})
	}
	evil := v3trusttest.Key("evil")
	byEvil := func(body []byte) string { return v3trusttest.SigText(addontrust.ContextPublisherRotate, evil, body) }
	_, _, err := document(forge(1, byEvil), v3trusttest.Referrals)
	wantFault(t, err, "publisher_rotate", v3trust.ErrSignature)
	_, _, err = document(forge(1, func(body []byte) string {
		return v3trusttest.SigText(addontrust.ContextManifest, v3trusttest.Key("acme 2"), body)
	}), v3trusttest.Referrals)
	wantFault(t, err, "publisher_rotate", v3trust.ErrSignature)

	first := forge(0, byEvil)
	_, err = rotated(t, first, v3trusttest.Referrals, "acme")
	wantRefusal(t, err, "publisher_mismatch", "")
	if got, err := rotated(t, first, v3trusttest.Referrals, "acme 2"); err != nil || len(got) != 2 {
		t.Errorf("from the key after the forged rotation: %v, %v", got, err)
	}
	_, err = link(first, v3trusttest.Referrals, "1.2.0")
	wantRefusal(t, err, "publisher_mismatch", "")
	if _, err := link(first, v3trusttest.Referrals, "1.4.0"); err != nil {
		t.Errorf("the version of the current key: %v", err)
	}
}

// What a chain of rotations may not be, besides a forged one.
func TestRotationRules(t *testing.T) {
	rotate := func(i string, change func(doc v3trusttest.Doc)) v3trusttest.Release {
		return edited(v3trusttest.Registry(now), "publisher_rotate", "acme@"+i, change)
	}
	publisher := func(change func(doc v3trusttest.Doc)) v3trusttest.Release {
		return edited(v3trusttest.Registry(now), "publisher_doc", "acme", change)
	}
	back := v3trusttest.Registry(now)
	back.Addons[0].Keys = []ed25519.PrivateKey{v3trusttest.Key("acme"), v3trusttest.Key("acme 2"), v3trusttest.Key("acme")}
	middle := v3trusttest.Registry(now)
	middle.Addons[0].Keys = []ed25519.PrivateKey{v3trusttest.Key("acme"), v3trusttest.Key("acme 2"), v3trusttest.Key("acme 3"), v3trusttest.Key("acme 2")}
	itself := v3trusttest.Registry(now)
	itself.Addons[0].Keys = []ed25519.PrivateKey{v3trusttest.Key("acme"), v3trusttest.Key("acme")}
	for name, c := range map[string]struct {
		r        v3trusttest.Release
		document string
		kind     error
	}{
		"seq stands still":       {rotate("1", func(d v3trusttest.Doc) { d["seq"] = 1 }), "publisher_rotate", v3trust.ErrMalformed},
		"of another namespace":   {rotate("0", func(d v3trusttest.Doc) { d["ns"] = "beta" }), "publisher_rotate", v3trust.ErrMalformed},
		"of the day after":       {rotate("1", func(d v3trusttest.Doc) { d["at"] = v3trusttest.Time(now.Add(skew + time.Second)) }), "publisher_rotate", v3trust.ErrTerm},
		"another format":         {rotate("0", func(d v3trusttest.Doc) { d["format"] = 4 }), "publisher_rotate", v3trust.ErrFormat},
		"an unknown field":       {rotate("0", func(d v3trusttest.Doc) { d["note"] = "" }), "publisher_rotate", v3trust.ErrMalformed},
		"back to the first key":  {back, "publisher_rotate", v3trust.ErrMalformed},
		"back to a later key":    {middle, "publisher_rotate", v3trust.ErrMalformed},
		"a key to itself":        {itself, "publisher_rotate", v3trust.ErrMalformed},
		"to another key at last": {publisher(func(d v3trusttest.Doc) { r := d["rotations"].([]v3trusttest.Doc); d["rotations"] = r[:1] }), "publisher_doc", v3trust.ErrMalformed},
		"another key than the addon's": {publisher(func(d v3trusttest.Doc) {
			d["key"], d["rotations"] = v3trusttest.KeyText(v3trusttest.Key("evil")), []v3trusttest.Doc{}
		}), "publisher_doc", v3trust.ErrMalformed},
		"of another publisher": {publisher(func(d v3trusttest.Doc) { d["ns"] = "beta" }), "publisher_doc", v3trust.ErrMalformed},
		"base64 on two lines": {publisher(func(d v3trusttest.Doc) {
			r := d["rotations"].([]v3trusttest.Doc)[0]
			r["doc"] = r["doc"].(string)[:8] + "\n" + r["doc"].(string)[8:]
		}), "publisher_rotate", v3trust.ErrMalformed},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := document(c.r, v3trusttest.Referrals)
			wantFault(t, err, c.document, c.kind)
		})
	}
	within := rotate("1", func(d v3trusttest.Doc) { d["at"] = v3trusttest.Time(now.Add(skew)) })
	if _, _, err := document(within, v3trusttest.Referrals); err != nil {
		t.Errorf("a rotation within the clock's hour: %v", err)
	}
	// An empty chain is that of a key which never changed.
	r := edited(v3trusttest.Registry(now), "publisher_doc", "acme", func(d v3trusttest.Doc) { d["rotations"] = []v3trusttest.Doc{} })
	if doc, _, err := document(r, v3trusttest.Referrals); err != nil || !doc.Key.Equal(public("acme 3")) {
		t.Errorf("no rotations: %v", err)
	}
}

// A revoked key hands its place to no other: whoever took it would sign one (§2.6). Who may
// revoke it is as in Verdict.
func TestRotationFromARevokedKey(t *testing.T) {
	for name, c := range map[string]struct {
		revoked, from string
		ok            bool
	}{
		"the key itself":       {"acme", "acme", false},
		"a key on the way":     {"acme 2", "acme", false},
		"a key before":         {"acme", "acme 2", true},
		"the key it leads to":  {"acme 3", "acme", true}, // its own builds are Verdict's to stop
		"a key of nobody here": {"beta", "acme", true},
	} {
		_, err := rotated(t, revoke(v3trusttest.Registry(now), c.revoked), v3trusttest.Referrals, c.from)
		if c.ok && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !c.ok {
			wantRefusal(t, err, "publisher_revoked", "")
		}
	}

	x := v3trusttest.Registry(now).Index(t, now)
	follow := func(others ...*v3trust.Index) error {
		_, err := v3trust.VerifyRotation(x.Docs[v3trusttest.Referrals], installed("acme"), now, append(others, x)...)
		return err
	}
	wantRefusal(t, follow(revoke(v3trusttest.Catalog(now), "acme").Index(t, now)), "publisher_revoked", "")
	if err := follow(nil, revoke(v3trusttest.Source(now), "acme").Index(t, now)); err != nil {
		t.Errorf("a source has no say on the registry's: %v", err)
	}
}

// What a root has revoked holds a rotation back once the root is out of date too: an installation
// that went over to the thief's key while nobody signed the catalog anew would stay his. And while
// an index that has a say is out of date, no installation moves on at all: it may be the one that
// revokes the key. The installation keeps the key it has until the index has come.
func TestRotationByIndexesOutOfDate(t *testing.T) {
	late := now.AddDate(0, 0, 8) // the catalog's freshness is over, the registry has signed anew
	registry := v3trusttest.Registry(late).Index(t, late)
	doc := registry.Docs[v3trusttest.Referrals]
	latest := doc.Versions[len(doc.Versions)-1]
	update, err := v3trust.Link(doc, latest.Version, v3trusttest.Registry(late).Files()[v3trust.ManifestFile(latest.ManifestSHA256)])
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		catalog     v3trusttest.Release
		code, value string
	}{
		"the catalog revoked the key":        {revoke(v3trusttest.Catalog(now), "acme"), "publisher_revoked", ""},
		"the catalog revoked one on the way": {revoke(v3trusttest.Catalog(now), "acme 2"), "publisher_revoked", ""},
		"the catalog revoked none of them":   {v3trusttest.Catalog(now), "catalog_stale", "catalog_timestamp"},
	} {
		t.Run(name, func(t *testing.T) {
			catalog := c.catalog.Index(t, now)
			_, err := v3trust.VerifyRotation(doc, installed("acme"), late, catalog, registry)
			wantRefusal(t, err, c.code, c.value)
			_, err = v3trust.ChainFPs(update, installed("acme"), late, catalog, registry)
			wantRefusal(t, err, c.code, c.value)
		})
	}

	// The index of the addon's own is wanted most: it is named before the other, and one that is not
	// the doc's is none.
	x := v3trusttest.Registry(now).Index(t, now)
	doc = x.Docs[v3trusttest.Referrals]
	for name, indexes := range map[string][]*v3trust.Index{
		"alone": {x}, "after the catalog": {v3trusttest.Catalog(now).Index(t, now), x}, "before the catalog": {x, v3trusttest.Catalog(now).Index(t, now)},
	} {
		_, err := v3trust.VerifyRotation(doc, installed("acme"), late, indexes...)
		t.Run("its own out of date, "+name, func(t *testing.T) { wantRefusal(t, err, "catalog_stale", "community_index") })
	}
	next := v3trusttest.Registry(now)
	next.Seq++
	for name, indexes := range map[string][]*v3trust.Index{"none": nil, "of another root": {next.Index(t, now)}} {
		_, err := v3trust.VerifyRotation(doc, installed("acme"), now, indexes...)
		t.Run("its own, "+name, func(t *testing.T) { wantFault(t, err, "community_index", v3trust.ErrIncomplete) })
	}
	mirror := v3trusttest.Source(now)
	mirror.SourceID++
	source := v3trusttest.Source(now).Index(t, now).Docs[v3trusttest.Referrals]
	_, err = v3trust.VerifyRotation(source, installed("acme"), now, mirror.Index(t, now))
	wantFault(t, err, "source_index", v3trust.ErrIncomplete)
}

// A catalog that could not be read may be what revokes the key, and the move to the next one is for
// good, so it waits. A catalog that has published nothing yet holds nobody back.
func TestRotationWithoutTheCatalog(t *testing.T) {
	r := v3trusttest.Registry(now)
	registry, unread := r.Index(t, now), v3trust.Unread(v3trusttest.Catalog(now).Origin())
	update, err := link(r, v3trusttest.Referrals, "1.4.0")
	if err != nil {
		t.Fatal(err)
	}
	_, err = v3trust.VerifyRotation(registry.Docs[v3trusttest.Referrals], installed("acme"), now, unread, registry)
	wantRefusal(t, err, "catalog_stale", "catalog_index")
	_, err = v3trust.ChainFPs(update, installed("acme"), now, unread, registry)
	wantRefusal(t, err, "catalog_stale", "catalog_index")
	_, err = v3trust.VerifyRotation(registry.Docs[v3trusttest.Referrals], installed("acme"), now, unread, v3trust.Unread(r.Origin()))
	wantFault(t, err, "community_index", v3trust.ErrIncomplete)

	want := fingerprints("acme", "acme 2", "acme 3")
	if got, err := v3trust.VerifyRotation(registry.Docs[v3trusttest.Referrals], installed("acme"), now, nil, registry); err != nil || !slices.Equal(got, want) {
		t.Errorf("no catalog published yet: %v, %v", got, err)
	}
	if got, err := v3trust.ChainFPs(update, installed("acme"), now, registry); err != nil || !slices.Equal(got, want) {
		t.Errorf("an update, no catalog published yet: %v, %v", got, err)
	}
}

// The addon's doc names the publisher's: a check that needs a former key says so until it is
// read, and what the current key signed does not wait for it.
func TestPublisherDocIsWanted(t *testing.T) {
	r := v3trusttest.Registry(now)
	x := r.Index(t, now)
	files := r.Files()
	entry, _ := x.Root.Entry(v3trusttest.Referrals)
	doc, err := v3trust.VerifyDocument(x.Root, v3trusttest.Referrals, files[entry.Doc])
	if err != nil {
		t.Fatal(err)
	}
	manifest := func(i int) []byte { return files[v3trust.ManifestFile(doc.Versions[i].ManifestSHA256)] }
	_, err = v3trust.Link(doc, "1.2.0", manifest(0))
	wantFault(t, err, "publisher_doc", v3trust.ErrIncomplete)
	if _, err := v3trust.Link(doc, "1.4.0", manifest(2)); err != nil {
		t.Errorf("the version of the current key: %v", err)
	}
	_, err = v3trust.VerifyRotation(doc, installed("acme"), now, x)
	wantFault(t, err, "publisher_doc", v3trust.ErrIncomplete)
}

// The doc of an addon is held by the root, and what it revokes does not hang on its publisher's doc.
// An author can make one the panel does not take, here by going back to a key he has left: his
// revoked versions are revoked all the same, his current key's versions verify, and what needs a
// former key waits for a doc that is right.
func TestARefusedPublisherDocHidesNoRevocation(t *testing.T) {
	r := v3trusttest.Registry(now)
	r.Addons[0].Keys = []ed25519.PrivateKey{v3trusttest.Key("acme"), v3trusttest.Key("acme 2"), v3trusttest.Key("acme")}
	r.Addons[0].Versions = []v3trusttest.Version{{Version: "1.3.0"}, {Version: "1.4.0"}, {Version: "1.5.0"}, {Version: "1.6.0", Signer: v3trusttest.Key("acme 2")}}
	r.Addons[0].MinSafe, r.Addons[0].Revoked = "1.4.0", []v3trusttest.Revoked{{What: "1.4.0", Reason: "steals"}}
	files := r.Files()
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := root.Entry(v3trusttest.Referrals)
	doc, err := v3trust.VerifyDocument(root, v3trusttest.Referrals, files[entry.Doc])
	if err != nil {
		t.Fatal(err)
	}
	_, err = v3trust.VerifyPublisher(doc, files[doc.PublisherDoc], now)
	wantFault(t, err, "publisher_rotate", v3trust.ErrMalformed)

	x := &v3trust.Index{Root: root, Docs: map[string]*v3trust.Document{v3trusttest.Referrals: doc}}
	linked := func(version string) (v3trust.Verified, error) {
		for _, v := range doc.Versions {
			if v.Version == version {
				return v3trust.Link(doc, version, files[v3trust.ManifestFile(v.ManifestSHA256)])
			}
		}
		return v3trust.Link(doc, version, nil)
	}
	for version, code := range map[string]string{"1.3.0": "version_unsafe", "1.4.0": "addon_revoked", "1.5.0": ""} {
		v, err := linked(version)
		if err != nil {
			t.Fatalf("the version %s of the current key: %v", version, err)
		}
		d := verdict(t, v.Build(), now, x)
		if again, err := v3trust.InstallVerdict(v.Build(), now, x); again != d || err != nil {
			t.Errorf("%s to install: %+v, %v, want %+v", version, again, err, d)
		}
		if code == "" {
			if d != (v3trust.Decision{}) {
				t.Errorf("%s: %+v", version, d)
			}
			continue
		}
		wantRefusal(t, d.Refusal(), code, d.MinSafeVersion)
	}
	_, err = linked("1.6.0")
	wantFault(t, err, "publisher_doc", v3trust.ErrIncomplete)
	_, err = v3trust.VerifyRotation(doc, installed("acme 2"), now, x)
	wantFault(t, err, "publisher_doc", v3trust.ErrIncomplete)
}

// An official addon wants the author's key the build pins besides the catalog's signature (В2):
// that key, or one it rotated to. The catalog alone neither tells the key nor puts one before it.
func TestOfficialAddonsWantThePinnedKey(t *testing.T) {
	r := v3trusttest.Catalog(now)
	one := func(keys []ed25519.PrivateKey, version v3trusttest.Version) v3trusttest.Release {
		r := v3trusttest.Catalog(now)
		r.Addons = []v3trusttest.Addon{{Ref: v3trusttest.Telegram, IID: "telegram", Keys: keys, Versions: []v3trusttest.Version{version}}}
		return r
	}
	pinned, later, evil := v3trusttest.Key("getmikan"), v3trusttest.Key("getmikan 2"), v3trusttest.Key("evil")
	for name, c := range map[string]v3trusttest.Release{
		"the pinned key":        one([]ed25519.PrivateKey{pinned}, v3trusttest.Version{Version: "3.0.0"}),
		"the key it rotated to": one([]ed25519.PrivateKey{pinned, later}, v3trusttest.Version{Version: "3.0.0"}),
	} {
		if v, err := link(c, v3trusttest.Telegram, "3.0.0"); err != nil {
			t.Errorf("%s: %+v, %v", name, v, err)
		}
	}
	revoked := one([]ed25519.PrivateKey{pinned, later}, v3trusttest.Version{Version: "3.0.0"})
	revoked.RevokedKeys = []v3trusttest.Revoked{{What: v3trusttest.Fingerprint(pinned), Reason: "stolen"}}
	for name, c := range map[string]struct {
		r    v3trusttest.Release
		code string
	}{
		"another key":                       {one([]ed25519.PrivateKey{evil}, v3trusttest.Version{Version: "3.0.0"}), "publisher_mismatch"},
		"another key before the pinned one": {one([]ed25519.PrivateKey{evil, pinned}, v3trusttest.Version{Version: "3.0.0", Signer: evil}), "publisher_mismatch"},
		"a chain that never had it":         {one([]ed25519.PrivateKey{evil, later}, v3trusttest.Version{Version: "3.0.0"}), "publisher_mismatch"},
		"a rotation of the revoked key":     {revoked, "publisher_revoked"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := link(c.r, v3trusttest.Telegram, "3.0.0")
			wantRefusal(t, err, c.code, "")
		})
	}

	// While the build pins no key, nothing of the catalog verifies, whoever signed it.
	r.Publisher = nil
	for _, a := range r.Addons {
		for _, v := range a.Versions {
			_, err := link(r, a.Ref, v.Version)
			wantRefusal(t, err, "publisher_mismatch", "")
		}
	}
}

// A release of mikan replaces the key of getmikan when no rotation can (§2.4): the key is lost, or
// it is stolen and revoked, and what it signs leads nowhere. The installations from the catalog go
// over to the key the new build pins, whatever key they belong to, and take the versions it signs.
// Which key that is says the build alone: the catalog, whoever holds its key, cannot.
func TestAReleaseReplacesTheKeyOfGetmikan(t *testing.T) {
	release := func(pinned, signer string, keyNames ...string) v3trusttest.Release {
		r := v3trusttest.Catalog(now)
		r.Publisher = v3trusttest.Key(pinned)
		a := v3trusttest.Addon{Ref: v3trusttest.Telegram, IID: "telegram", Versions: []v3trusttest.Version{{Version: "3.1.0", Signer: v3trusttest.Key(signer)}}}
		for _, name := range keyNames {
			a.Keys = append(a.Keys, v3trusttest.Key(name))
		}
		r.Addons = []v3trusttest.Addon{a}
		return r
	}
	for name, c := range map[string]struct {
		r         v3trusttest.Release
		installed string
		moves     []string // the installation, by VerifyRotation
		takes     []string // the version, by ChainFPs
	}{
		"the key before is lost": {release("getmikan new", "getmikan new", "getmikan new"), "getmikan",
			fingerprints("getmikan", "getmikan new"), fingerprints("getmikan", "getmikan new")},
		"the key before is stolen, and a rotation of it is there": {
			revoke(release("getmikan new", "getmikan new", "getmikan", "getmikan new"), "getmikan"), "getmikan",
			fingerprints("getmikan", "getmikan new"), fingerprints("getmikan", "getmikan new")},
		"a key the one before had rotated to": {release("getmikan new", "getmikan newer", "getmikan new", "getmikan newer"), "getmikan 2",
			fingerprints("getmikan 2", "getmikan new", "getmikan newer"), fingerprints("getmikan 2", "getmikan new", "getmikan newer")},
		"and back to a version of the pinned key": {release("getmikan new", "getmikan new", "getmikan new", "getmikan newer"), "getmikan newer",
			fingerprints("getmikan newer"), fingerprints("getmikan new", "getmikan newer")},
	} {
		t.Run(name, func(t *testing.T) {
			x := c.r.Index(t, now)
			// The key it belongs to is nowhere any more but in its row: nobody asks for it.
			inst := v3trust.Installed{FP: fingerprint(c.installed)}
			if got, err := v3trust.VerifyRotation(x.Docs[v3trusttest.Telegram], inst, now, x); err != nil || !slices.Equal(got, c.moves) {
				t.Errorf("the installation moves along %v, %v, want %v", got, err, c.moves)
			}
			v, err := link(c.r, v3trusttest.Telegram, "3.1.0")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := v3trust.ChainFPs(v, inst, now, x); err != nil || !slices.Equal(got, c.takes) {
				t.Errorf("it takes the version by %v, %v, want %v", got, err, c.takes)
			}
		})
	}

	unpinned := release("getmikan", "getmikan", "getmikan")
	unpinned.Publisher = nil
	for name, c := range map[string]struct {
		r    v3trusttest.Release
		code string
	}{
		"the catalog tells another key":                {release("getmikan", "evil", "evil"), "publisher_mismatch"},
		"the key before signs a rotation to the thief": {release("getmikan new", "evil", "getmikan", "evil"), "publisher_mismatch"},
		"the build pins none":                          {unpinned, "publisher_mismatch"},
		"the build still pins the key that is gone":    {revoke(release("getmikan", "getmikan 2", "getmikan", "getmikan 2"), "getmikan"), "publisher_revoked"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := rotated(t, c.r, v3trusttest.Telegram, "getmikan")
			wantRefusal(t, err, c.code, "")
			_, err = link(c.r, v3trusttest.Telegram, "3.1.0")
			wantRefusal(t, err, c.code, "")
		})
	}

	// A document out of date moves nobody, by the word of the build neither.
	r := release("getmikan new", "getmikan new", "getmikan new")
	x := r.Index(t, now)
	_, err := v3trust.VerifyRotation(x.Docs[v3trusttest.Telegram], installed("getmikan"), now.AddDate(0, 0, 8), x)
	wantRefusal(t, err, "catalog_stale", "catalog_timestamp")
}

// The owner has not made the key of getmikan yet: its constant is empty, and the catalog of this
// very build takes no manifest. Once it is there, it is a key in the form of publisher.key.
func TestTheBuildsOrigins(t *testing.T) {
	catalog, registry := v3trust.Catalog(), v3trust.Registry()
	if !catalog.Key.Equal(release.MustKey(release.CatalogKey)) || !registry.Key.Equal(release.MustKey(release.CommunityKey)) || registry.Publisher != nil {
		t.Error("the origins of the build are not of its keys")
	}
	if catalog.SeqFloor != release.CatalogSeqFloor || registry.SeqFloor != 0 {
		t.Errorf("the floors of the roots are %d and %d, want %d and none", catalog.SeqFloor, registry.SeqFloor, release.CatalogSeqFloor)
	}
	if release.GetmikanKey != "" {
		if pub, err := addontrust.ParsePublisherKey(release.GetmikanKey); err != nil || !catalog.Publisher.Equal(pub) {
			t.Errorf("release.GetmikanKey: %v", err)
		}
		return
	}
	if catalog.Publisher != nil {
		t.Fatal("an empty constant became a key")
	}
	r := v3trusttest.Catalog(now)
	x, files := r.Index(t, now), r.Files()
	x.Root.Origin.Publisher = catalog.Publisher
	doc, listed := x.Docs[v3trusttest.Telegram], 0
	for _, v := range doc.Versions {
		listed++
		_, err := v3trust.Link(doc, v.Version, files[v3trust.ManifestFile(v.ManifestSHA256)])
		wantRefusal(t, err, "publisher_mismatch", "")
	}
	if listed == 0 {
		t.Fatal("the fixture lists no version")
	}
	source := v3trust.Source(3, public("source"))
	if source.SourceID != 3 || !source.Key.Equal(public("source")) {
		t.Errorf("%+v", source)
	}
}

// A rotation is signed as its author wrote it, on one line or on many.
func TestRotationDocsAreSignedAsTheyAre(t *testing.T) {
	r := edited(v3trusttest.Registry(now), "publisher_doc", "acme", func(doc v3trusttest.Doc) {
		first := doc["rotations"].([]v3trusttest.Doc)[0]
		body, _ := base64.StdEncoding.DecodeString(first["doc"].(string))
		var rotation v3trusttest.Doc
		if err := json.Unmarshal(body, &rotation); err != nil {
			t.Fatal(err)
		}
		oneLine, err := json.Marshal(rotation)
		if err != nil {
			t.Fatal(err)
		}
		first["doc"] = base64.StdEncoding.EncodeToString(oneLine)
		first["sig"] = v3trusttest.SigText(addontrust.ContextPublisherRotate, v3trusttest.Key("acme"), oneLine)
	})
	if got, err := rotated(t, r, v3trusttest.Referrals, "acme"); err != nil || len(got) != 3 {
		t.Errorf("%v, %v", got, err)
	}
}

// Which versions an installation takes by the chain (v3auth.Approval.ChainFPs): its own key's,
// those of the keys after it, and those of a key before it only when it belonged to that key
// itself. A key that whoever holds the registry's puts in front is none of them.
func TestChainFPs(t *testing.T) {
	r := v3trusttest.Registry(now)
	x := r.Index(t, now)
	version := func(r v3trusttest.Release, version string) v3trust.Verified {
		t.Helper()
		v, err := link(r, v3trusttest.Referrals, version)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for name, c := range map[string]struct {
		version   string
		installed v3trust.Installed
		want      []string
	}{
		"the same key":                       {"1.4.0", installed("acme 3"), fingerprints("acme 3")},
		"an update from the first key":       {"1.4.0", installed("acme"), fingerprints("acme", "acme 2", "acme 3")},
		"an update to a key in between":      {"1.3.0", installed("acme"), fingerprints("acme", "acme 2", "acme 3")},
		"an update to a key it had once":     {"1.3.0", installed("acme", "acme 2"), fingerprints("acme", "acme 2", "acme 3")},
		"an update from the second key":      {"1.4.0", installed("acme 2", "acme"), fingerprints("acme 2", "acme 3")},
		"a rollback to its first key":        {"1.2.0", installed("acme 3", "acme", "acme 2"), fingerprints("acme", "acme 2", "acme 3")},
		"a rollback by one rotation":         {"1.3.0", installed("acme 3", "acme 2"), fingerprints("acme 2", "acme 3")},
		"a rollback to a key it never had":   {"1.2.0", installed("acme 3"), nil},
		"a rollback, it had another key":     {"1.3.0", installed("acme 3", "acme"), nil},
		"the first key, nobody has it":       {"1.4.0", v3trust.Installed{FP: fingerprint("acme")}, nil},
		"another publisher":                  {"1.4.0", installed("beta"), nil},
		"another publisher, it had this key": {"1.4.0", installed("beta", "acme 3"), nil},
	} {
		got, err := v3trust.ChainFPs(version(r, c.version), c.installed, now, x)
		if c.want == nil {
			t.Run(name, func(t *testing.T) { wantRefusal(t, err, "publisher_mismatch", "") })
			continue
		}
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, %v, want %v", name, got, err, c.want)
		}
	}

	// The registry's key is taken, and its thief puts a key of his own before the author's: every
	// signature of that chain holds, and no installation of the author's takes the version.
	forged := v3trusttest.Registry(now)
	forged.Seq++
	forged.Addons[0].Keys = append([]ed25519.PrivateKey{v3trusttest.Key("evil")}, forged.Addons[0].Keys...)
	forged.Addons[0].Versions = append(forged.Addons[0].Versions, v3trusttest.Version{Version: "9.0.0", Signer: v3trusttest.Key("evil")})
	evil, y := version(forged, "9.0.0"), forged.Index(t, now)
	for _, inst := range []v3trust.Installed{installed("acme"), installed("acme 2", "acme"), installed("acme 3", "acme", "acme 2")} {
		_, err := v3trust.ChainFPs(evil, inst, now, y)
		wantRefusal(t, err, "publisher_mismatch", "")
	}

	// A rotation of a revoked key moves nobody, and a document out of date neither.
	revoked := revoke(r, "acme")
	_, err := v3trust.ChainFPs(version(revoked, "1.4.0"), installed("acme"), now, revoked.Index(t, now))
	wantRefusal(t, err, "publisher_revoked", "")
	_, err = v3trust.ChainFPs(version(r, "1.4.0"), installed("acme"), now.AddDate(0, 0, 8), x)
	wantRefusal(t, err, "catalog_stale", "community_index")

	// The admin's own have no chain: another key is another publisher.
	body, sig := signedLocal("acme/own", nil)
	own, err := v3trust.LinkLocal(body, sig)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v3trust.ChainFPs(own, installed("owner"), now); err != nil || !slices.Equal(got, fingerprints("owner")) {
		t.Errorf("the admin's own: %v, %v", got, err)
	}
	_, err = v3trust.ChainFPs(own, installed("somebody", "owner"), now)
	wantRefusal(t, err, "publisher_mismatch", "")
}

// Another author publishes an addon of the same name (T9), and signs that the first one's key comes
// after his own: the key is public, and every signature of that chain holds. The panel may have
// installed his addon before, or have both side by side: that makes his key no former one of the
// first author's installation, and it takes no version of his. His own installation he moves.
func TestChainOfAnotherAuthorOfTheSameName(t *testing.T) {
	r := v3trusttest.Source(now)
	r.Addons = []v3trusttest.Addon{{Ref: v3trusttest.Tools, Keys: []ed25519.PrivateKey{v3trusttest.Key("rival"), v3trusttest.Key("solo")},
		Versions: []v3trusttest.Version{{Version: "9.0.0", Signer: v3trusttest.Key("rival")}}}}
	rivals, err := link(r, v3trusttest.Tools, "9.0.0")
	if err != nil {
		t.Fatal(err)
	}
	x := r.Index(t, now)
	_, err = v3trust.ChainFPs(rivals, installed("solo"), now, x)
	wantRefusal(t, err, "publisher_mismatch", "")

	moved, err := v3trust.VerifyRotation(x.Docs[v3trusttest.Tools], installed("rival"), now, x)
	if err != nil || !slices.Equal(moved, fingerprints("rival", "solo")) {
		t.Fatalf("the rival's installation moves along %v, %v", moved, err)
	}
	last := len(moved) - 1
	his := v3trust.Installed{FP: moved[last], Former: moved[:last]}
	if got, err := v3trust.ChainFPs(rivals, his, now, x); err != nil || !slices.Equal(got, moved) {
		t.Errorf("back to his version it goes by %v, %v, want %v", got, err, moved)
	}
}
