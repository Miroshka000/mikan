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

// rotated verifies r whole and follows the publisher of ref from the key of a name.
func rotated(t *testing.T, r v3trusttest.Release, ref, from string) ([]string, error) {
	t.Helper()
	x := r.Index(t, now)
	return v3trust.VerifyRotation(x.Docs[ref], public(from), now, x)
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
	_, err := v3trust.VerifyRotation(doc, nil, now, x)
	wantRefusal(t, err, "publisher_mismatch", "")

	for name, want := range map[string]bool{"acme": false, "acme 2": true, "acme 3": true, "beta": false} {
		if key := doc.KeyOf(v3trusttest.Fingerprint(v3trusttest.Key(name))); (key != nil) != want || want && !key.Equal(public(name)) {
			t.Errorf("the chain has the key %s: %t, want %t", name, key != nil, want)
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
// revoke it is as in Verdict, and an index out of date revokes nothing, but moves nothing either.
func TestRotationFromARevokedKey(t *testing.T) {
	revoke := func(r v3trusttest.Release, names ...string) v3trusttest.Release {
		for _, fp := range fingerprints(names...) {
			r.RevokedKeys = append(slices.Clone(r.RevokedKeys), v3trusttest.Revoked{What: fp, Reason: "stolen"})
		}
		return r
	}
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
	doc := x.Docs[v3trusttest.Referrals]
	follow := func(others ...*v3trust.Index) error {
		_, err := v3trust.VerifyRotation(doc, public("acme"), now, append(others, x)...)
		return err
	}
	wantRefusal(t, follow(revoke(v3trusttest.Catalog(now), "acme").Index(t, now)), "publisher_revoked", "")
	if err := follow(nil, revoke(v3trusttest.Source(now), "acme").Index(t, now)); err != nil {
		t.Errorf("a source has no say on the registry's: %v", err)
	}

	late := now.AddDate(0, 0, 7)
	_, err := v3trust.VerifyRotation(doc, public("acme"), late, x)
	wantRefusal(t, err, "catalog_stale", "community_index")
	_, err = v3trust.VerifyRotation(doc, public("acme"), now)
	wantFault(t, err, "community_index", v3trust.ErrIncomplete)
	next := v3trusttest.Registry(now)
	next.Seq++
	_, err = v3trust.VerifyRotation(doc, public("acme"), now, next.Index(t, now))
	wantFault(t, err, "community_index", v3trust.ErrIncomplete)
	mirror := v3trusttest.Source(now)
	mirror.SourceID++
	source := v3trusttest.Source(now).Index(t, now).Docs[v3trusttest.Referrals]
	_, err = v3trust.VerifyRotation(source, public("acme"), now, mirror.Index(t, now))
	wantFault(t, err, "source_index", v3trust.ErrIncomplete)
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
	_, err = v3trust.VerifyRotation(doc, public("acme"), now, x)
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
// those of the keys after it, and those of a key before it only when this panel has held a
// manifest by that key. A key that whoever holds the registry's puts in front is none of them.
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
	fp := func(name string) string { return v3trusttest.Fingerprint(v3trusttest.Key(name)) }
	for name, c := range map[string]struct {
		version, installed string
		held               []string
		want               []string
	}{
		"the same key":                    {"1.4.0", "acme 3", nil, fingerprints("acme 3")},
		"an update from the first key":    {"1.4.0", "acme", []string{"acme"}, fingerprints("acme", "acme 2", "acme 3")},
		"an update to the key before":     {"1.3.0", "acme", []string{"acme"}, fingerprints("acme", "acme 2", "acme 3")},
		"an update to a key once held":    {"1.3.0", "acme", []string{"acme 2", "acme"}, fingerprints("acme", "acme 2", "acme 3")},
		"an update from the second key":   {"1.4.0", "acme 2", nil, fingerprints("acme 2", "acme 3")},
		"a rollback to a key once held":   {"1.2.0", "acme 3", []string{"acme 3", "acme"}, fingerprints("acme", "acme 2", "acme 3")},
		"a rollback by one rotation":      {"1.3.0", "acme 3", []string{"acme 2"}, fingerprints("acme 2", "acme 3")},
		"a rollback to a key never held":  {"1.2.0", "acme 3", []string{"acme 3"}, nil},
		"a rollback, held by another key": {"1.3.0", "acme 3", []string{"acme"}, nil},
		"the first key, nobody has it":    {"1.4.0", "acme", nil, nil},
		"another publisher":               {"1.4.0", "beta", []string{"beta"}, nil},
	} {
		held := make([]ed25519.PublicKey, len(c.held))
		for i, k := range c.held {
			held[i] = public(k)
		}
		got, err := v3trust.ChainFPs(version(r, c.version), fp(c.installed), held, now, x)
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
	for _, installed := range []string{"acme", "acme 2", "acme 3"} {
		_, err := v3trust.ChainFPs(evil, fp(installed), []ed25519.PublicKey{public("acme"), public("acme 2"), public("acme 3")}, now, y)
		wantRefusal(t, err, "publisher_mismatch", "")
	}

	// A rotation of a revoked key moves nobody, and a document out of date neither.
	r.RevokedKeys = []v3trusttest.Revoked{{What: fp("acme"), Reason: "stolen"}}
	_, err := v3trust.ChainFPs(version(r, "1.4.0"), fp("acme"), []ed25519.PublicKey{public("acme")}, now, r.Index(t, now))
	wantRefusal(t, err, "publisher_revoked", "")
	_, err = v3trust.ChainFPs(version(v3trusttest.Registry(now), "1.4.0"), fp("acme"), []ed25519.PublicKey{public("acme")}, now.AddDate(0, 0, 8), x)
	wantRefusal(t, err, "catalog_stale", "community_index")

	// What is no key proves nothing, wherever it came from.
	_, err = v3trust.ChainFPs(version(v3trusttest.Registry(now), "1.4.0"), fp("acme"), []ed25519.PublicKey{nil, public("acme")[:31]}, now, x)
	wantRefusal(t, err, "publisher_mismatch", "")

	// The admin's own have no chain: another key is another publisher.
	body, sig := signedLocal("acme/own", nil)
	own, err := v3trust.LinkLocal(body, sig)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v3trust.ChainFPs(own, fp("owner"), nil, now); err != nil || !slices.Equal(got, fingerprints("owner")) {
		t.Errorf("the admin's own: %v, %v", got, err)
	}
	_, err = v3trust.ChainFPs(own, fp("somebody"), []ed25519.PublicKey{public("somebody")}, now)
	wantRefusal(t, err, "publisher_mismatch", "")
}
