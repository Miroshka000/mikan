package v3trust_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// The documents come from the network and from strangers. The fuzz targets sign whatever bytes
// they are given, so the reader behind the signature gets them: nothing may panic, and what is
// taken keeps the rules the rest of the panel goes by.

// refusalKinds are what a document is refused as, one of them always.
var refusalKinds = []error{v3trust.ErrSignature, v3trust.ErrFormat, v3trust.ErrMalformed, v3trust.ErrRolledBack, v3trust.ErrTerm,
	v3trust.ErrHash, v3trust.ErrOtherRoot, v3trust.ErrIncomplete}

func checkFault(t *testing.T, err error) {
	t.Helper()
	var fault *v3trust.DocumentError
	var refusal *spec.InstallError
	switch {
	case errors.As(err, &refusal):
		return
	case !errors.As(err, &fault):
		t.Fatalf("%v is neither a fault of a document nor a refusal", err)
	case len(fault.Reason) > 600:
		t.Fatalf("a reason of %d bytes", len(fault.Reason))
	}
	for _, kind := range refusalKinds {
		if errors.Is(err, kind) {
			return
		}
	}
	t.Fatalf("%v is of no kind", err)
}

var fuzzOrigins = []struct {
	kind    v3auth.SourceKind
	context addontrust.Context
	term    time.Duration
}{
	{v3auth.SourceCatalog, addontrust.ContextCatalogIndex, 180 * 24 * time.Hour},
	{v3auth.SourceRegistry, addontrust.ContextCommunityIndex, 7 * 24 * time.Hour},
	{v3auth.SourceThirdParty, addontrust.ContextSourceIndex, 30 * 24 * time.Hour},
}

// FuzzVerifyRoot reads any bytes as the root of each origin, and as the catalog's freshness.
func FuzzVerifyRoot(f *testing.F) {
	for _, r := range releases() {
		files := r.Files()
		f.Add(files[v3trusttest.RootFile], false)
		if stamp := files[v3trusttest.TimestampFile]; stamp != nil {
			f.Add(stamp, true)
		}
	}
	key, freshKey := v3trusttest.Key("catalog"), v3trusttest.Key("catalog freshness")
	catalog, err := verifyRoot(v3trusttest.Catalog(now))
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, b []byte, freshness bool) {
		if freshness {
			sig := []byte(v3trusttest.SigText(addontrust.ContextCatalogTimestamp, freshKey, b))
			stamp, err := v3trust.VerifyTimestamp(catalog, b, sig, v3trust.Seen{}, now)
			if err != nil {
				checkFault(t, err)
				return
			}
			if stamp.Seq < 1 || stamp.Seq > now.Add(skew).Unix() || stamp.Expires.After(now.AddDate(0, 0, 7).Add(skew)) {
				t.Fatalf("taken: %+v", stamp)
			}
			return
		}
		for _, o := range fuzzOrigins {
			origin := v3trust.Origin{Kind: o.kind, SourceID: 1, Key: v3trusttest.Public(key), SeqFloor: 10}
			sig := []byte(v3trusttest.SigText(o.context, key, b))
			root, err := v3trust.VerifyRoot(origin, b, sig, v3trust.Seen{}, now)
			if err != nil {
				if root != nil {
					t.Fatal("a root beside the error")
				}
				checkFault(t, err)
				continue
			}
			checkRoot(t, root, o.term)
			if _, err := v3trust.VerifyRoot(origin, b, sig, root.Seen(), now); err != nil {
				t.Fatalf("the same bytes again: %v", err)
			}
		}
	})
}

// checkRoot is what the panel counts on in a root it has taken.
func checkRoot(t *testing.T, root *v3trust.Root, term time.Duration) {
	t.Helper()
	if root.Seq < root.Origin.SeqFloor || root.Expires.After(now.Add(term+skew)) {
		t.Fatalf("seq %d, expires %s", root.Seq, root.Expires)
	}
	refs, iids := map[string]bool{}, map[string]bool{}
	for _, e := range root.Entries {
		official := strings.HasPrefix(e.Ref, "getmikan/")
		if refs[e.Ref] || iids[e.IID] || len(e.DocSHA256) != 64 || strings.ContainsAny(e.Doc, "/\\") ||
			(root.Origin.Kind == v3auth.SourceCatalog) != (e.IID != "") || root.Origin.Kind == v3auth.SourceCatalog && !official {
			t.Fatalf("entry %+v", e)
		}
		refs[e.Ref] = true
		if e.IID != "" {
			iids[e.IID] = true
		}
		if got, ok := root.Entry(e.Ref); !ok || got.Doc != e.Doc {
			t.Fatalf("the entry of %s is %+v", e.Ref, got)
		}
	}
}

// FuzzVerifyDocument reads any bytes as the doc of an addon, of its publisher or as a rotation
// inside it, each held by what stands above it, and judges a build by whatever was taken.
func FuzzVerifyDocument(f *testing.F) {
	for _, name := range []string{v3trusttest.Referrals, v3trusttest.Notes} {
		doc, files, err := document(v3trusttest.Registry(now), name)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(files[doc.Entry.Doc], byte(0))
		if doc.PublisherDoc != "" {
			f.Add(files[doc.PublisherDoc], byte(1))
		}
	}
	official, files, err := document(v3trusttest.Catalog(now), v3trusttest.Telegram)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(files[official.Entry.Doc], byte(3))
	f.Add(v3trusttest.Write(v3trusttest.Doc{"format": 3, "ns": "acme", "old_fp": v3trusttest.Fingerprint(v3trusttest.Key("acme")),
		"new_key": v3trusttest.KeyText(v3trusttest.Key("acme 3")), "seq": 1, "at": v3trusttest.Time(now)}), byte(2))
	f.Fuzz(func(t *testing.T, b []byte, level byte) {
		switch level % 4 {
		case 0:
			fuzzAddonDoc(t, smallest(v3trusttest.Registry(now)), v3trusttest.Referrals, b)
		case 1:
			fuzzPublisherDoc(t, b)
		case 2:
			fuzzPublisherDoc(t, rotationInside(b))
		case 3:
			fuzzAddonDoc(t, smallest(v3trusttest.Catalog(now)), v3trusttest.Telegram, b)
		}
	})
}

// smallest is r with its first addon and one version of it: each input makes and signs it anew.
func smallest(r v3trusttest.Release) v3trusttest.Release {
	r.Addons = r.Addons[:1]
	r.Addons[0].Versions = r.Addons[0].Versions[:1]
	return r
}

// fuzzAddonDoc puts b in the place of the doc of ref, the one addon of r.
func fuzzAddonDoc(t *testing.T, r v3trusttest.Release, ref string, b []byte) {
	r.Edit = func(_, _ string, doc v3trusttest.Doc) {
		if entries, isRoot := doc["addons"].([]v3trusttest.Doc); isRoot {
			entries[0]["doc_sha256"] = v3trusttest.SHA256(b)
		}
	}
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := v3trust.VerifyDocument(root, ref, b)
	if err != nil {
		checkFault(t, err)
		return
	}
	if doc.Entry.Ref != ref || doc.Key == nil || len(doc.Versions) == 0 || (doc.PublisherDoc == "") != (doc.PublisherSHA256 == "") ||
		strings.ContainsAny(doc.PublisherDoc, "/\\") {
		t.Fatalf("taken: %+v", doc)
	}
	// An index out of date suspends nothing by it, in force it never fails, and to an install it says
	// the same in force and out of date.
	x := &v3trust.Index{Root: root, Docs: map[string]*v3trust.Document{ref: doc}}
	build := v3trust.Build{Kind: r.Kind, Ref: ref, Version: "1.2.0", SignerFP: fingerprint("acme")}
	if _, err := v3trust.Verdict(build, now, x); err != nil {
		t.Fatal(err)
	}
	late := now.AddDate(1, 0, 0)
	if d, err := v3trust.Verdict(build, late, x); d != (v3trust.Decision{}) || err != nil {
		t.Fatalf("out of date it says %+v, %v", d, err)
	}
	in, _ := v3trust.InstallVerdict(build, now, x)
	if out, err := v3trust.InstallVerdict(build, late, x); out != in || err == nil {
		t.Fatalf("to an install it says %+v, and out of date %+v, %v", in, out, err)
	}
}

// rotationInside is a publisher's doc of one rotation, b, signed by the first key of acme.
func rotationInside(b []byte) []byte {
	sig := v3trusttest.SigText(addontrust.ContextPublisherRotate, v3trusttest.Key("acme"), b)
	return v3trusttest.Write(v3trusttest.Doc{"format": 3, "ns": "acme", "key": v3trusttest.KeyText(v3trusttest.Key("acme 3")),
		"rotations": []v3trusttest.Doc{{"doc": b, "sig": sig}}})
}

// fuzzPublisherDoc puts b in the place of the publisher's doc.
func fuzzPublisherDoc(t *testing.T, b []byte) {
	r := smallest(v3trusttest.Registry(now))
	r.Edit = func(kind, id string, doc v3trusttest.Doc) {
		if kind == "addon_doc" && id == v3trusttest.Referrals {
			doc["publisher"].(v3trusttest.Doc)["doc_sha256"] = v3trusttest.SHA256(b)
		}
	}
	files := r.Files()
	root, err := verifyRootOf(r, files, v3trust.Seen{}, now)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ := root.Entry(v3trusttest.Referrals)
	doc, err := v3trust.VerifyDocument(root, v3trusttest.Referrals, files[entry.Doc])
	if err != nil {
		t.Fatal(err)
	}
	known, err := v3trust.VerifyPublisher(doc, b, now)
	if err != nil {
		checkFault(t, err)
		return
	}
	// Whoever the chain leads from, it leads to the doc's own key, and nobody but the holder of a
	// key before it can have made it so.
	x := &v3trust.Index{Root: root, Docs: map[string]*v3trust.Document{v3trusttest.Referrals: known}}
	for _, from := range []v3trust.Installed{installed("acme"), installed("acme 2"), installed("evil")} {
		fps, err := v3trust.VerifyRotation(known, from, now, x)
		if err != nil {
			checkFault(t, err)
			continue
		}
		if fps[0] != from.FP || fps[len(fps)-1] != addontrust.Fingerprint(known.Key) {
			t.Fatalf("from %s: %v", from.FP, fps)
		}
	}
}
