package v3trust_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// Every version the fixtures list verifies from the root down, and what comes out says by whose
// key it runs, of which tier and by which digest.
func TestChainHolds(t *testing.T) {
	tiers := map[string]addonauth.Tier{"catalog": addonauth.TierOfficial, "registry": addonauth.TierCommunity, "source": addonauth.TierCommunity}
	for name, r := range releases() {
		x := r.Index(t, now)
		if err := x.CheckFresh(now); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		for _, a := range r.Addons {
			for _, listed := range a.Versions {
				v, err := link(r, a.Ref, listed.Version)
				if err != nil {
					t.Errorf("%s: %s %s: %v", name, a.Ref, listed.Version, err)
					continue
				}
				signer := listed.Signer
				if signer == nil {
					signer = a.Keys[len(a.Keys)-1]
				}
				if v.Kind != r.Kind || v.SourceID != r.SourceID || v.Tier != tiers[name] || v.IID != a.IID || v.Ref != a.Ref || v.Version != listed.Version ||
					v.PublisherFP != v3trusttest.Fingerprint(signer) || !v.Signer.Equal(v3trusttest.Public(signer)) ||
					v.Digest != v3trusttest.Digest(a.Ref, listed.Version) || v.ManifestSHA256 != v3trusttest.SHA256(v.Body) ||
					v.Manifest.Ref != a.Ref || v.Source == nil || v.Source.Repo != "github.com/"+a.Ref || v.Doc == nil {
					t.Errorf("%s: %s %s: %+v", name, a.Ref, listed.Version, v)
				}
				if err := addontrust.Verify(addontrust.ContextManifest, v.Signer, v.Body, v.Sig); err != nil {
					t.Errorf("%s: %s %s: the signature given on: %v", name, a.Ref, listed.Version, err)
				}
			}
		}
	}
}

// The registry's verified is community until phase 4 opens the tier (§2.5, Р5).
func TestVerifiedCountsAsCommunity(t *testing.T) {
	r := v3trusttest.Registry(now)
	r.Addons[1].Tier = "verified"
	v, err := link(r, v3trusttest.Notes, "2.0.0")
	if err != nil || v.Tier != addonauth.TierCommunity {
		t.Errorf("tier %s, %v", v.Tier, err)
	}
	noSource := edited(r, "addon_doc", v3trusttest.Notes, func(doc v3trusttest.Doc) {
		delete(doc["versions"].([]v3trusttest.Doc)[0], "source")
	})
	_, err = link(noSource, v3trusttest.Notes, "2.0.0")
	wantFault(t, err, "addon_doc", v3trust.ErrMalformed)
}

// A root is taken in its own context alone: the same bytes signed by the right key as another
// kind of document, without a context, by another key, or changed after the signature.
func TestVerifyRootSignature(t *testing.T) {
	documents := map[string]string{"catalog": "catalog_index", "registry": "community_index", "source": "source_index"}
	for name, r := range releases() {
		files := r.Files()
		body, sig := files[v3trusttest.RootFile], files[v3trusttest.RootFile+v3trust.SignatureSuffix]
		check := func(what string, o v3trust.Origin, b, sig []byte) {
			t.Helper()
			if _, err := v3trust.VerifyRoot(o, b, sig, v3trust.Seen{}, now); !errors.Is(err, v3trust.ErrSignature) {
				t.Errorf("%s: %s: %v", name, what, err)
			} else {
				wantFault(t, err, documents[name], v3trust.ErrSignature)
			}
		}
		for _, ctx := range []addontrust.Context{addontrust.ContextManifest, addontrust.ContextCatalogIndex, addontrust.ContextCatalogTimestamp,
			addontrust.ContextCommunityIndex, addontrust.ContextSourceIndex, addontrust.ContextPublisherRotate} {
			other := []byte(v3trusttest.SigText(ctx, r.Key, body))
			if bytes.Equal(other, bytes.TrimSpace(sig)) {
				continue // its own
			}
			check("signed as "+string(ctx), r.Origin(), body, other)
		}
		another := r.Origin()
		another.Key = v3trusttest.Public(v3trusttest.Key("somebody"))
		check("another key", another, body, sig)
		another.Key = nil
		check("no key", another, body, sig)
		check("changed bytes", r.Origin(), bytes.Replace(body, []byte(`"seq"`), []byte(` "seq"`), 1), sig)
		check("no signature", r.Origin(), body, nil)
		check("text after the signature", r.Origin(), body, append(bytes.Clone(sig), "x"...))
	}
	local := v3trust.Origin{Kind: v3auth.SourceLocal, Key: v3trusttest.Public(v3trusttest.Key("catalog"))}
	if _, err := v3trust.VerifyRoot(local, nil, nil, v3trust.Seen{}, now); err == nil {
		t.Error("local has a root")
	}
}

// seq never goes back, and under one number there is one document: another root of the same seq is
// as good as an older one.
func TestVerifyRootSeen(t *testing.T) {
	for name, r := range releases() {
		root, err := verifyRoot(r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := verifyRootOf(r, r.Files(), root.Seen(), now); err != nil {
			t.Errorf("%s: the same root again: %v", name, err)
		}
		next := r
		next.Seq++
		if _, err := verifyRootOf(next, next.Files(), root.Seen(), now); err != nil {
			t.Errorf("%s: the next root: %v", name, err)
		}
		older, other := r, r
		older.Seq--
		other.RevokedRefs = nil
		other.Expires = other.Expires.Add(time.Hour)
		for what, bad := range map[string]v3trusttest.Release{"an older root": older, "the same seq with other bytes": other} {
			if _, err := verifyRootOf(bad, bad.Files(), root.Seen(), now); !errors.Is(err, v3trust.ErrRolledBack) {
				t.Errorf("%s: %s: %v", name, what, err)
			}
		}
	}
}

// A build of mikan knows a root of the catalog and takes none below it, whatever the panel has
// seen: a new server, which has seen none, does not begin with an old root and what it still lists.
func TestVerifyRootFloor(t *testing.T) {
	r := v3trusttest.Catalog(now)
	files := r.Files()
	for _, seen := range []v3trust.Seen{{}, {Seq: r.Seq - 1, SHA256: v3trusttest.SHA256(nil)}, {Seq: r.Seq, SHA256: v3trusttest.SHA256(files[v3trusttest.RootFile])}} {
		for floor, taken := range map[int64]bool{0: true, r.Seq - 1: true, r.Seq: true, r.Seq + 1: false} {
			o := r.Origin()
			o.SeqFloor = floor
			_, err := v3trust.VerifyRoot(o, files[v3trusttest.RootFile], files[v3trusttest.RootFile+v3trust.SignatureSuffix], seen, now)
			if taken && err != nil {
				t.Errorf("root %d by a build that knows %d, after %d: %v", r.Seq, floor, seen.Seq, err)
			}
			if !taken {
				wantFault(t, err, "catalog_index", v3trust.ErrRolledBack)
			}
		}
	}
}

// Each kind of root ends within its own term: 180 days for the catalog, 7 for the registry and 30
// for a source, with an hour for the server's clock. A root past its end is read all the same.
func TestVerifyRootTerm(t *testing.T) {
	terms := map[string]int{"catalog": 180, "registry": 7, "source": 30}
	for name, r := range releases() {
		end := now.AddDate(0, 0, terms[name]).Add(skew)
		r.Expires = end
		if _, err := verifyRoot(r); err != nil {
			t.Errorf("%s: at the very end of the term: %v", name, err)
		}
		r.Expires = end.Add(time.Second)
		if _, err := verifyRoot(r); !errors.Is(err, v3trust.ErrTerm) {
			t.Errorf("%s: a second past the term: %v", name, err)
		}
		r.Expires = now.AddDate(-1, 0, 0)
		if _, err := verifyRoot(r); err != nil {
			t.Errorf("%s: a root that ended: %v", name, err)
		}
	}
}

// An index is in force until its end and the hour for the clock; the catalog's needs a freshness
// of this very root besides. What ended is named as catalog_stale has it.
func TestCheckFresh(t *testing.T) {
	documents := map[string]string{"catalog": "catalog_timestamp", "registry": "community_index", "source": "source_index"}
	for name, r := range releases() {
		x := r.Index(t, now)
		end := r.Expires
		if name == "catalog" {
			end = r.Timestamp.Expires
		}
		if !x.FreshUntil().Equal(end) {
			t.Errorf("%s: fresh until %s, want %s", name, x.FreshUntil(), end)
		}
		if err := x.CheckFresh(end.Add(skew)); err != nil {
			t.Errorf("%s: within the clock's hour: %v", name, err)
		}
		wantRefusal(t, x.CheckFresh(end.Add(skew+time.Second)), v3trust.CodeCatalogStale, documents[name])
	}
	r := v3trusttest.Catalog(now)
	x := r.Index(t, now)
	wantRefusal(t, x.CheckFresh(r.Expires.Add(skew+time.Second)), v3trust.CodeCatalogStale, "catalog_index")
	r.Expires = now.AddDate(0, 0, 1)
	if short := r.Index(t, now); !short.FreshUntil().Equal(r.Expires) {
		t.Errorf("fresh until %s, past the root's end %s", short.FreshUntil(), r.Expires)
	}

	next := v3trusttest.Catalog(now)
	next.Seq++
	other := next.Index(t, now)
	for what, stamp := range map[string]*v3trust.Timestamp{"no freshness": nil, "the freshness of another root": other.Timestamp} {
		mixed := &v3trust.Index{Root: x.Root, Timestamp: stamp, Docs: x.Docs}
		if err := mixed.CheckFresh(now); err == nil || !mixed.FreshUntil().IsZero() {
			t.Errorf("%s: %v, fresh until %s", what, err, mixed.FreshUntil())
		} else {
			wantRefusal(t, err, v3trust.CodeCatalogStale, "catalog_timestamp")
		}
	}
}

// The freshness is signed with a key the root names, points at this root, never goes back and ends
// within seven days.
func TestVerifyTimestamp(t *testing.T) {
	r := v3trusttest.Catalog(now)
	files := r.Files()
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(r v3trusttest.Release, seen v3trust.Seen) (*v3trust.Timestamp, error) {
		files := r.Files()
		return v3trust.VerifyTimestamp(root, files[v3trusttest.TimestampFile], files[v3trusttest.TimestampFile+v3trust.SignatureSuffix], seen, now)
	}
	stamp, err := verify(r, v3trust.Seen{})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := verify(r, stamp.Seen()); err != nil || !again.Expires.Equal(r.Timestamp.Expires) {
		t.Errorf("the same freshness again: %+v, %v", again, err)
	}

	newer, older, other, long, foreign := r, r, r, r, r
	newer.Timestamp.Seq++
	older.Timestamp.Seq--
	other.Timestamp.Expires = other.Timestamp.Expires.Add(-time.Hour)
	long.Timestamp.Seq++
	long.Timestamp.Expires = now.AddDate(0, 0, 7).Add(skew + time.Second)
	foreign.Seq++
	if _, err := verify(newer, stamp.Seen()); err != nil {
		t.Errorf("a newer one: %v", err)
	}
	for what, c := range map[string]struct {
		r    v3trusttest.Release
		kind error
	}{
		"an older one": {older, v3trust.ErrRolledBack}, "the same seq with other bytes": {other, v3trust.ErrRolledBack},
		"past seven days": {long, v3trust.ErrTerm}, "of another root": {foreign, v3trust.ErrOtherRoot},
		"of a root with other bytes": {edited(r, "catalog_timestamp", "", func(d v3trusttest.Doc) { d["index_sha256"] = v3trusttest.SHA256(nil) }), v3trust.ErrOtherRoot},
		"of a root of another seq":   {edited(r, "catalog_timestamp", "", func(d v3trusttest.Doc) { d["index_seq"] = 1 }), v3trust.ErrOtherRoot},
	} {
		if _, err := verify(c.r, stamp.Seen()); !errors.Is(err, c.kind) {
			t.Errorf("%s: %v, want %v", what, err, c.kind)
		}
	}

	body := files[v3trusttest.TimestampFile]
	for what, sig := range map[string]string{
		"the catalog's key":       v3trusttest.SigText(addontrust.ContextCatalogTimestamp, r.Key, body),
		"signed as a root":        v3trusttest.SigText(addontrust.ContextCatalogIndex, r.Timestamp.Key, body),
		"a key of nobody":         v3trusttest.SigText(addontrust.ContextCatalogTimestamp, v3trusttest.Key("nobody"), body),
		"the signature of a root": string(files[v3trusttest.RootFile+v3trust.SignatureSuffix]),
	} {
		_, err := v3trust.VerifyTimestamp(root, body, []byte(sig), v3trust.Seen{}, now)
		if !errors.Is(err, v3trust.ErrSignature) {
			t.Errorf("%s: %v", what, err)
		}
	}

	// The root of the registry names no such keys: nothing is its freshness.
	registry, err := verifyRoot(v3trusttest.Registry(now))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v3trust.VerifyTimestamp(registry, body, files[v3trusttest.TimestampFile+v3trust.SignatureSuffix], v3trust.Seen{}, now); !errors.Is(err, v3trust.ErrSignature) {
		t.Errorf("a freshness of the registry: %v", err)
	}
}

// The seq of a freshness is when it was signed, unix seconds, and none is taken from further ahead
// of the clock than its hour: whoever has the online key for a while cannot use up the numbers of
// the years to come, and the freshness of the next day is newer than any he could sign.
func TestVerifyTimestampFromAheadOfTheClock(t *testing.T) {
	r := v3trusttest.Catalog(now)
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(seq int64, seen v3trust.Seen, at time.Time) (*v3trust.Timestamp, error) {
		r.Timestamp.Seq = seq
		files := r.Files()
		return v3trust.VerifyTimestamp(root, files[v3trusttest.TimestampFile], files[v3trusttest.TimestampFile+v3trust.SignatureSuffix], seen, at)
	}
	last := now.Add(skew).Unix()
	stamp, err := verify(last, v3trust.Seen{}, now)
	if err != nil {
		t.Fatalf("at the very end of the clock's hour: %v", err)
	}
	for _, seq := range []int64{last + 1, now.AddDate(3, 0, 0).Unix(), 1<<53 - 1} {
		_, err := verify(seq, v3trust.Seen{}, now)
		wantFault(t, err, "catalog_timestamp", v3trust.ErrTerm)
	}
	if _, err := verify(last+1, v3trust.Seen{}, now.Add(time.Second)); err != nil {
		t.Errorf("once the clock has got there: %v", err)
	}
	tomorrow := now.AddDate(0, 0, 1)
	if _, err := verify(tomorrow.Unix(), stamp.Seen(), tomorrow); err != nil {
		t.Errorf("of the next day: %v", err)
	}
}

// Of several keys of freshness any one signs, as when one takes the place of another.
func TestVerifyTimestampTakesEachKeyOfTheRoot(t *testing.T) {
	for _, first := range []string{"catalog freshness", "catalog freshness 2"} {
		r := edited(v3trusttest.Catalog(now), "catalog_index", "", func(doc v3trusttest.Doc) {
			doc["timestamp_keys"] = []string{v3trusttest.KeyText(v3trusttest.Key("catalog freshness")), v3trusttest.KeyText(v3trusttest.Key("catalog freshness 2"))}
		})
		r.Timestamp.Key = v3trusttest.Key(first)
		if err := r.Index(t, now).CheckFresh(now); err != nil {
			t.Errorf("%s: %v", first, err)
		}
	}
}

// A doc is the one its entry names by sha256, of the entry's ref; the chain does not take one of
// a root it is not in, nor a manifest the doc does not have.
func TestHashesHoldTheChain(t *testing.T) {
	r := v3trusttest.Registry(now)
	files := r.Files()
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := root.Entry(v3trusttest.Notes)
	other, _ := root.Entry(v3trusttest.Referrals)
	_, err = v3trust.VerifyDocument(root, v3trusttest.Notes, append(bytes.Clone(files[entry.Doc]), '\n'))
	wantFault(t, err, "addon_doc", v3trust.ErrHash)
	_, err = v3trust.VerifyDocument(root, v3trusttest.Notes, files[other.Doc])
	wantFault(t, err, "addon_doc", v3trust.ErrHash)
	if _, err := v3trust.VerifyDocument(root, "nobody/nothing", files[entry.Doc]); !errors.Is(err, v3trust.ErrNotListed) {
		t.Errorf("a ref the root does not list: %v", err)
	}

	// The root is wrong about the doc: it names that of another addon by its hash.
	swapped := maps.Clone(files)
	mixed := edited(r, "community_index", "", func(doc v3trusttest.Doc) {
		doc["addons"].([]v3trusttest.Doc)[1]["doc_sha256"] = other.DocSHA256
	})
	maps.Copy(swapped, mixed.Files())
	root, err = verifyRoot(mixed)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v3trust.VerifyDocument(root, v3trusttest.Notes, files[other.Doc])
	wantFault(t, err, "addon_doc", v3trust.ErrMalformed)

	doc, files, err := document(r, v3trusttest.Referrals)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v3trust.VerifyPublisher(doc, append(bytes.Clone(files[doc.PublisherDoc]), '\n'), now)
	wantFault(t, err, "publisher_doc", v3trust.ErrHash)
	first := files[v3trust.ManifestFile(doc.Versions[0].ManifestSHA256)]
	_, err = v3trust.Link(doc, "1.3.0", first)
	wantFault(t, err, "manifest", v3trust.ErrHash)
	if _, err := v3trust.Link(doc, "9.9.9", first); !errors.Is(err, v3trust.ErrNotListed) {
		t.Errorf("a version the doc does not list: %v", err)
	}
	notes, notesFiles, err := document(r, v3trusttest.Notes)
	if err != nil {
		t.Fatal(err)
	}
	_, err = v3trust.VerifyPublisher(notes, notesFiles[notes.Entry.Doc], now)
	wantFault(t, err, "publisher_doc", v3trust.ErrHash)
}

// The manifest is of the very ref, version and digest the doc lists it for, signed by a key of
// the publisher; the chain says which of them does not hold.
func TestLinkRefuses(t *testing.T) {
	beta := v3trusttest.Key("beta")
	manifestOf := func(change func(doc v3trusttest.Doc)) v3trusttest.Release {
		return edited(v3trusttest.Registry(now), "manifest", v3trusttest.Notes+"@2.0.0", change)
	}
	docOf := func(change func(version v3trusttest.Doc)) v3trusttest.Release {
		return edited(v3trusttest.Registry(now), "addon_doc", v3trusttest.Notes, func(doc v3trusttest.Doc) {
			change(doc["versions"].([]v3trusttest.Doc)[2])
		})
	}
	for name, c := range map[string]struct {
		r           v3trusttest.Release
		code, value string
	}{
		"of another addon of the author": {manifestOf(func(d v3trusttest.Doc) { d["ref"] = "beta/other" }), "manifest_invalid", "/ref"},
		"of another version":             {manifestOf(func(d v3trusttest.Doc) { d["version"] = "2.0.1" }), "manifest_invalid", "/version"},
		"of another image": {manifestOf(func(d v3trusttest.Doc) {
			d["runtime"].(v3trusttest.Doc)["digest"] = v3trusttest.Digest("beta/notes", "1.0.0")
		}), "manifest_invalid", "/runtime/digest"},
		"another digest in the doc": {docOf(func(v v3trusttest.Doc) { v["digest"] = v3trusttest.Digest("beta/notes", "1.0.0") }), "manifest_invalid", "/runtime/digest"},
		"a process":                 {manifestOf(func(d v3trusttest.Doc) { d["runtime"] = v3trusttest.Doc{"type": "external"} }), "manifest_invalid", "/runtime/type"},
		"a broken manifest":         {manifestOf(func(d v3trusttest.Doc) { delete(d, "name") }), "manifest_invalid", "/name"},
		"a newer panel's":           {manifestOf(func(d v3trusttest.Doc) { d["engines"] = v3trusttest.Doc{"addon-api": ">=3.7 <4"} }), "panel_outdated", "addon-api 3.7"},
		"no key in the manifest":    {manifestOf(func(d v3trusttest.Doc) { delete(d, "publisher") }), "manifest_signature", ""},
		"a signature of another file": {docOf(func(v v3trusttest.Doc) {
			v["manifest_sig"] = v3trusttest.SigText(addontrust.ContextManifest, beta, []byte("{}"))
		}), "manifest_signature", ""},
		"signed as another document": {docOf(func(v v3trusttest.Doc) {
			v["manifest_sig"] = v3trusttest.SigText(addontrust.ContextSourceIndex, beta, v3trusttest.Write(v3trusttest.Manifest(v3trusttest.Notes, "2.0.0", beta)))
		}), "manifest_signature", ""},
		"a payment provider": {manifestOf(func(d v3trusttest.Doc) {
			d["contributes"] = v3trusttest.Doc{"payment": v3trusttest.Doc{"currencies": []string{"RUB"}, "api_hosts": []string{"api.pay.example"}, "checkout_hosts": []string{"pay.example"}}}
		}), "tier_denied", "contributes.payment"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := link(c.r, v3trusttest.Notes, "2.0.0")
			wantRefusal(t, err, c.code, c.value)
		})
	}

	// The key the manifest names is not the publisher's: the signature under it holds, the chain
	// does not.
	r := v3trusttest.Registry(now)
	r.Addons[1].Versions[2].Signer = v3trusttest.Key("somebody")
	_, err := link(r, v3trusttest.Notes, "2.0.0")
	wantRefusal(t, err, "publisher_mismatch", "")
}

// A module of phase 3 is known by its own hash; what becomes of it the panel's check says.
func TestLinkKnowsAModuleByItsHash(t *testing.T) {
	digest := v3trusttest.Digest(v3trusttest.Notes, "2.0.0")
	r := edited(v3trusttest.Registry(now), "manifest", v3trusttest.Notes+"@2.0.0", func(d v3trusttest.Doc) {
		d["runtime"] = v3trusttest.Doc{"type": "wasm", "module": digest}
	})
	if v, err := link(r, v3trusttest.Notes, "2.0.0"); err != nil || v.Digest != digest {
		t.Errorf("digest %s, %v", v.Digest, err)
	}
}

// getmikan comes from the catalog alone, and the namespaces nobody has from nowhere (§2.1): the
// registry or a source that lists one is refused for it, and the rest of its addons is not.
func TestReservedNamespaces(t *testing.T) {
	for name, r := range map[string]v3trusttest.Release{"registry": v3trusttest.Registry(now), "source": v3trusttest.Source(now)} {
		for _, ns := range []string{"getmikan", "mikan", "core", "local", "legacy"} {
			r.Addons[1] = v3trusttest.Addon{Ref: ns + "/telegram", Keys: r.Addons[1].Keys[:1], Versions: []v3trusttest.Version{{Version: "1.0.0"}}}
			_, err := link(r, ns+"/telegram", "1.0.0")
			wantRefusal(t, err, "ns_reserved", ns)
			if _, err := link(r, r.Addons[0].Ref, r.Addons[0].Versions[0].Version); err != nil {
				t.Errorf("%s with %s: its other addon: %v", name, ns, err)
			}
		}
	}
	r := v3trusttest.Catalog(now)
	r.Addons[0].Ref = "acme/telegram"
	if _, err := verifyRoot(r); !errors.Is(err, v3trust.ErrMalformed) {
		t.Errorf("another author in the catalog: %v", err)
	}
}

// Some fields are one origin's alone: the catalog names keys of freshness, iids and what the bot
// gets by itself, the registry the author's repository. In the documents of another origin they
// are unknown fields, however well they are formed.
func TestFieldsOfOneOriginAlone(t *testing.T) {
	keys := []string{v3trusttest.KeyText(v3trusttest.Key("catalog freshness"))}
	auto := v3trusttest.Doc{"scopes": []any{"bot:holder"}}
	for name, c := range map[string]struct {
		kind  string
		id    string
		field string
		value any
		entry bool // the field is of the first entry of the root
		has   []string
	}{
		"timestamp_keys": {kind: "root", field: "timestamp_keys", value: keys, has: []string{"catalog"}},
		"iid":            {kind: "root", field: "iid", value: "own", entry: true, has: []string{"catalog"}},
		"tier":           {kind: "root", field: "tier", value: "community", entry: true, has: []string{"registry"}},
		"auto_install":   {kind: "addon_doc", field: "auto_install", value: auto, has: []string{"catalog"}},
		"repo":           {kind: "addon_doc", field: "repo", value: "github.com/acme/referrals", has: []string{"registry"}},
		"repo_id":        {kind: "addon_doc", field: "repo_id", value: 5, has: []string{"registry"}},
		"owner_id":       {kind: "addon_doc", field: "owner_id", value: 5, has: []string{"registry"}},
		"publisher's id": {kind: "publisher_doc", field: "owner_id", value: 5, has: []string{"registry"}},
	} {
		roots := map[string]string{"catalog": "catalog_index", "registry": "community_index", "source": "source_index"}
		refs := map[string]string{"catalog": v3trusttest.Telegram, "registry": v3trusttest.Referrals, "source": v3trusttest.Referrals}
		for origin, r := range releases() {
			kind, id := c.kind, refs[origin]
			switch kind {
			case "root":
				kind, id = roots[origin], ""
			case "publisher_doc":
				id, _, _ = strings.Cut(id, "/")
			}
			_, _, err := document(edited(r, kind, id, func(doc v3trusttest.Doc) {
				if c.entry {
					doc = doc["addons"].([]v3trusttest.Doc)[0]
				}
				doc[c.field] = c.value
			}), refs[origin])
			has := false
			for _, o := range c.has {
				has = has || o == origin
			}
			if has && err != nil {
				t.Errorf("%s of the %s: %v", name, origin, err)
			}
			if !has {
				wantFault(t, err, kind, v3trust.ErrMalformed)
			}
		}
	}
}

// The largest documents the schemas allow are read, and one byte over the limit of trust.yaml is
// refused before anything else of it.
func TestLargestDocuments(t *testing.T) {
	r := v3trusttest.Source(now)
	pad := func(size int) v3trusttest.Release {
		return edited(r, "source_index", "", func(doc v3trusttest.Doc) {
			revoked := func(entries int) int {
				list := make([]v3trusttest.Doc, entries)
				for i := range list {
					list[i] = v3trusttest.Doc{"ref": "evil/stealer", "reason": strings.Repeat("x", 500), "at": v3trusttest.Time(now)}
				}
				doc["revoked_refs"] = list
				return len(v3trusttest.Write(doc))
			}
			one := revoked(1)
			spare := size - revoked(1+(size-one)/(revoked(2)-one))
			text := doc["addons"].([]v3trusttest.Doc)[0]["summary"].(v3trusttest.Doc)["description"].(v3trusttest.Doc)
			text["en"] = text["en"].(string) + strings.Repeat("x", spare)
		})
	}
	const limit = 1 << 20
	if body := pad(limit).Files()[v3trusttest.RootFile]; len(body) != limit {
		t.Fatalf("%d bytes, want %d", len(body), limit)
	}
	if _, err := verifyRoot(pad(limit)); err != nil {
		t.Errorf("a megabyte: %v", err)
	}
	_, err := verifyRoot(pad(limit + 1))
	wantFault(t, err, "source_index", v3trust.ErrMalformed)
}

// A list of entries that hold nothing is refused at the first of them, not read whole: an entry of
// two bytes would take a hundred of memory, and a source gives many such documents at once.
func TestEmptyEntriesAreRefusedAtTheFirst(t *testing.T) {
	const size, allocated = 1 << 20, 8 << 20
	r := v3trusttest.Source(now)
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	ref, files := root.Entries[0].Ref, r.Files()
	doc, index := files[root.Entries[0].Doc], files[v3trusttest.RootFile]
	verifyDocument := func(b []byte) error {
		root.Entries[0].DocSHA256 = v3trusttest.SHA256(b)
		_, err := v3trust.VerifyDocument(root, ref, b)
		return err
	}
	verifyIndex := func(b []byte) error {
		sig := v3trusttest.SigText(addontrust.ContextSourceIndex, r.Key, b)
		_, err := v3trust.VerifyRoot(r.Origin(), b, []byte(sig), v3trust.Seen{}, now)
		return err
	}
	for _, c := range []struct {
		kind                  string
		body                  []byte
		field, value, pointer string
		verify                func(b []byte) error
	}{
		{"addon_doc", doc, "versions", `[%s]`, "/versions/0", verifyDocument},
		{"addon_doc", doc, "revoked", `[%s]`, "/revoked/0", verifyDocument},
		{"addon_doc", doc, "auto_install", `{"scopes":[%s]}`, "/auto_install", verifyDocument},
		{"source_index", index, "addons", `[%s]`, "/addons/0", verifyIndex},
		{"source_index", index, "revoked_keys", `[%s]`, "/revoked_keys/0", verifyIndex},
		{"source_index", index, "revoked_refs", `[%s]`, "/revoked_refs/0", verifyIndex},
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(c.body, &fields); err != nil {
			t.Fatal(err)
		}
		entries := strings.Repeat("{},", (size-len(c.body)-100)/3) + "{}"
		fields[c.field] = json.RawMessage(fmt.Sprintf(c.value, entries))
		b, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		err = c.verify(b)
		runtime.ReadMemStats(&after)
		wantFault(t, err, c.kind, v3trust.ErrMalformed)
		if !strings.Contains(fmt.Sprint(err), strconv.Quote(c.pointer)) {
			t.Errorf("%s: %v, want the refusal at %s", c.field, err, c.pointer)
		}
		if got := after.TotalAlloc - before.TotalAlloc; got > allocated {
			t.Errorf("%s: %d bytes of it took %d of memory, want at most %d", c.field, len(b), got, allocated)
		}
	}
}

// The rules of the $comment of the trust schemas, which no schema holds: what a document says
// must agree with what stands above it, and no list has two answers to one question.
func TestDocumentRules(t *testing.T) {
	registry := func(kind, id string, change func(doc v3trusttest.Doc)) v3trusttest.Release {
		return edited(v3trusttest.Registry(now), kind, id, change)
	}
	root := func(change func(doc v3trusttest.Doc)) v3trusttest.Release {
		return registry("community_index", "", change)
	}
	addon := func(change func(doc v3trusttest.Doc)) v3trusttest.Release {
		return registry("addon_doc", v3trusttest.Referrals, change)
	}
	entries := func(doc v3trusttest.Doc) []v3trusttest.Doc { return doc["addons"].([]v3trusttest.Doc) }
	publisher := func(doc v3trusttest.Doc) v3trusttest.Doc { return doc["publisher"].(v3trusttest.Doc) }
	for name, c := range map[string]struct {
		r        v3trusttest.Release
		document string
	}{
		"a ref twice": {root(func(d v3trusttest.Doc) { d["addons"] = append(entries(d), entries(d)[0]) }), "community_index"},
		"an iid twice": {edited(v3trusttest.Catalog(now), "catalog_index", "", func(d v3trusttest.Doc) {
			entries(d)[1]["iid"] = entries(d)[0]["iid"]
		}), "catalog_index"},
		"the doc of another addon":      {root(func(d v3trusttest.Doc) { entries(d)[0]["doc"] = entries(d)[1]["doc"] }), "community_index"},
		"a day the calendar has not":    {root(func(d v3trusttest.Doc) { d["expires"] = "2027-02-29T00:00:00Z" }), "community_index"},
		"of another ref":                {addon(func(d v3trusttest.Doc) { d["ref"] = "acme/other" }), "addon_doc"},
		"of another namespace":          {addon(func(d v3trusttest.Doc) { publisher(d)["ns"] = "beta" }), "addon_doc"},
		"the doc of another publisher":  {addon(func(d v3trusttest.Doc) { publisher(d)["doc"] = "publisher.beta.json" }), "addon_doc"},
		"a publisher's doc and no hash": {addon(func(d v3trusttest.Doc) { delete(publisher(d), "doc_sha256") }), "addon_doc"},
		"a version twice": {addon(func(d v3trusttest.Doc) {
			versions := d["versions"].([]v3trusttest.Doc)
			d["versions"] = append(versions, versions[0])
		}), "addon_doc"},
		"a key that is no point": {addon(func(d v3trusttest.Doc) {
			publisher(d)["key"] = "ed25519:MCowBQYDK2VwAyEAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		}), "addon_doc"},
		"a null for the safe version": {addon(func(d v3trusttest.Doc) { d["min_safe_version"] = nil }), "addon_doc"},
		"a null for the source":       {addon(func(d v3trusttest.Doc) { d["versions"].([]v3trusttest.Doc)[0]["source"] = nil }), "addon_doc"},
		"a null for the iid":          {root(func(d v3trusttest.Doc) { entries(d)[0]["iid"] = nil }), "community_index"},
		"a null after a quote in a text": {root(func(d v3trusttest.Doc) {
			entries(d)[0]["summary"].(v3trusttest.Doc)["description"] = v3trusttest.Doc{"en": `a "quote" and a \`}
			entries(d)[1]["iid"] = nil
		}), "community_index"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := document(c.r, v3trusttest.Referrals)
			wantFault(t, err, c.document, v3trust.ErrMalformed)
		})
	}

	// The word stands in a text as any other.
	text := root(func(d v3trusttest.Doc) {
		entries(d)[0]["summary"].(v3trusttest.Doc)["description"] = v3trusttest.Doc{"en": `null, "null" and \"null\\`}
	})
	if _, _, err := document(text, v3trusttest.Referrals); err != nil {
		t.Errorf("null in a text: %v", err)
	}
}

// What is revoked twice is revoked for the first reason: the second takes nothing back.
func TestRevokedTwice(t *testing.T) {
	r := v3trusttest.Registry(now)
	r.RevokedRefs = []v3trusttest.Revoked{{What: "evil/stealer", Reason: "first"}, {What: "evil/stealer", Reason: "second"}}
	root, err := verifyRoot(r)
	if err != nil || len(root.RevokedRefs) != 1 || root.RevokedRefs["evil/stealer"].Reason != "first" {
		t.Errorf("%+v, %v", root, err)
	}
}

// A source that still publishes the index of protocol 2 is told apart: signed as v2 signs, over
// the bytes alone, no key of v3 signed it, and signed for v3 it is of no format this panel reads.
func TestIndexOfV2(t *testing.T) {
	key := v3trusttest.Key("source")
	origin := v3trust.Source(v3trusttest.SourceID, v3trusttest.Public(key))
	index := []byte(`{"version": 1, "updated": "2026-12-01T00:00:00Z", "title": "Bots", "adapters": [{"id": "subs", "protocol": 2}]}`)
	_, err := v3trust.VerifyRoot(origin, index, []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, index))), v3trust.Seen{}, now)
	wantFault(t, err, "source_index", v3trust.ErrSignature)
	_, err = v3trust.VerifyRoot(origin, index, []byte(v3trusttest.SigText(addontrust.ContextSourceIndex, key, index)), v3trust.Seen{}, now)
	wantFault(t, err, "source_index", v3trust.ErrFormat)
}

// A payment provider comes from the catalog alone, whoever signed it elsewhere (§2.5).
func TestPaymentProvidersAreOfficial(t *testing.T) {
	if v, err := link(v3trusttest.Catalog(now), v3trusttest.YooKassa, "3.0.0"); err != nil || v.Manifest.Contributes.Payment == nil {
		t.Errorf("of the catalog: %v", err)
	}
	for name, r := range map[string]v3trusttest.Release{"registry": v3trusttest.Registry(now), "source": v3trusttest.Source(now)} {
		r.Addons[0].Versions[0].Payment = true
		_, err := link(r, r.Addons[0].Ref, r.Addons[0].Versions[0].Version)
		t.Run(name, func(t *testing.T) { wantRefusal(t, err, "tier_denied", "contributes.payment") })
	}
}
