package v3trust_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// signedLocal is a manifest signed by its own key, with its .sig file.
func signedLocal(ref string, change func(doc v3trusttest.Doc)) (body, sig []byte) {
	key := v3trusttest.Key("owner")
	doc := v3trusttest.Manifest(ref, "1.0.0", key)
	if change != nil {
		change(doc)
	}
	body = v3trusttest.Write(doc)
	return body, []byte(v3trusttest.SigText(addontrust.ContextManifest, key, body) + "\n")
}

func unsigned(doc v3trusttest.Doc) { delete(doc, "publisher") }

// What the admin uploads himself is local, signed or not (§2.5, Р32). Unsigned it is local/<name>
// alone and has no fingerprint; a process has the digest of its manifest (Р13).
func TestLinkLocal(t *testing.T) {
	body, sig := signedLocal("acme/own", nil)
	v, err := v3trust.LinkLocal(body, sig)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != v3auth.SourceLocal || v.Tier != addonauth.TierLocal || v.Ref != "acme/own" || v.PublisherFP != v3trusttest.Fingerprint(v3trusttest.Key("owner")) ||
		len(v.Sig) != 64 || v.Digest != v3trusttest.Digest("acme/own", "1.0.0") || v.ManifestSHA256 != v3trusttest.SHA256(body) || v.Doc != nil {
		t.Errorf("signed: %+v", v)
	}

	body, _ = signedLocal("local/own", unsigned)
	v, err = v3trust.LinkLocal(body, nil)
	if err != nil || v.PublisherFP != "" || v.Signer != nil || v.Sig != nil || v.Tier != addonauth.TierLocal || v.Build().SignerFP != "" {
		t.Errorf("unsigned: %+v, %v", v, err)
	}
	body, _ = signedLocal("local/own", func(doc v3trusttest.Doc) {
		unsigned(doc)
		doc["runtime"] = v3trusttest.Doc{"type": "external"}
	})
	if v, err = v3trust.LinkLocal(body, []byte{}); err != nil || v.Digest != "sha256:"+v3trusttest.SHA256(body) {
		t.Errorf("a process: digest %s, %v", v.Digest, err)
	}
}

func TestLinkLocalRefuses(t *testing.T) {
	signed, sig := signedLocal("acme/own", nil)
	foreign := []byte(v3trusttest.SigText(addontrust.ContextManifest, v3trusttest.Key("somebody"), signed))
	otherKind := []byte(v3trusttest.SigText(addontrust.ContextPublisherRotate, v3trusttest.Key("owner"), signed))
	unsignedLocal, _ := signedLocal("local/own", unsigned)
	unsignedAcme, _ := signedLocal("acme/own", unsigned)
	official, officialSig := signedLocal("getmikan/telegram", nil)
	reserved, reservedSig := signedLocal("local/own", nil)
	payment, paymentSig := signedLocal("acme/own", func(doc v3trusttest.Doc) {
		doc["contributes"] = v3trusttest.Doc{"payment": v3trusttest.Doc{"currencies": []string{"RUB"}, "api_hosts": []string{"api.pay.example"}, "checkout_hosts": []string{"pay.example"}}}
	})
	for name, c := range map[string]struct {
		body, sig   []byte
		code, value string
	}{
		"unsigned outside of local/":     {unsignedAcme, nil, "manifest_signature", ""},
		"a key named and no signature":   {signed, nil, "manifest_signature", ""},
		"another's signature":            {signed, foreign, "manifest_signature", ""},
		"signed as a rotation":           {signed, otherKind, "manifest_signature", ""},
		"changed after the signature":    {bytes.Replace(signed, []byte("1.0.0"), []byte("1.0.1"), 1), sig, "manifest_signature", ""},
		"no signature in the file":       {signed, []byte("\n"), "manifest_signature", ""},
		"a signature and no key":         {unsignedLocal, sig, "manifest_signature", ""},
		"signed as getmikan":             {official, officialSig, "ns_reserved", "getmikan"},
		"signed in local":                {reserved, reservedSig, "ns_reserved", "local"},
		"a payment provider":             {payment, paymentSig, "tier_denied", "contributes.payment"},
		"no manifest":                    {[]byte("[]"), nil, "manifest_invalid", ""},
		"larger than a manifest may be":  {append(bytes.Clone(unsignedLocal), bytes.Repeat([]byte(" "), 1<<16)...), nil, "manifest_invalid", ""},
		"a key twice, read two ways":     {bytes.Replace(unsignedLocal, []byte(`"ref"`), []byte(`"ref": "local/x", "ref"`), 1), nil, "manifest_invalid", "/ref"},
		"a key in another case, as well": {bytes.Replace(unsignedLocal, []byte(`"ref"`), []byte(`"Ref": "local/x", "ref"`), 1), nil, "manifest_invalid", "/ref"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := v3trust.LinkLocal(c.body, c.sig)
			wantRefusal(t, err, c.code, c.value)
		})
	}
}

// extraRef is an addon in a namespace of the registry that the registry does not list, and
// extraVersion the one version of it a source has.
const extraRef, extraVersion = "acme/extra", "9.0.0"

// withExtra is the source r with extraRef too: signed by signer, its publisher with the keys of
// keyNames.
func withExtra(r v3trusttest.Release, signer string, keyNames ...string) v3trusttest.Release {
	a := v3trusttest.Addon{Ref: extraRef, Versions: []v3trusttest.Version{{Version: extraVersion, Signer: v3trusttest.Key(signer)}}}
	for _, name := range keyNames {
		a.Keys = append(a.Keys, v3trusttest.Key(name))
	}
	r.Addons = append(r.Addons, a)
	return r
}

// extra is the version withExtra lists, verified.
func extra(t *testing.T, r v3trusttest.Release, signer string, keyNames ...string) v3trust.Verified {
	t.Helper()
	v, err := link(withExtra(r, signer, keyNames...), extraRef, extraVersion)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// A source does not take a namespace the registry gave to another key (§2.1, В7): by the key
// that signed the version, whatever the source's own doc says of its publisher.
func TestCheckPin(t *testing.T) {
	registry, catalog := v3trusttest.Registry(now).Index(t, now), v3trusttest.Catalog(now).Index(t, now)
	for name, v := range map[string]v3trust.Verified{
		"the registry's key":                       extra(t, v3trusttest.Source(now), "acme 3", "acme 3"),
		"a former key of the registry's chain":     extra(t, v3trusttest.Source(now), "acme 2", "acme 2"),
		"the first key of the registry's chain":    extra(t, v3trusttest.Source(now), "acme", "acme"),
		"a rotation the registry has not seen yet": extra(t, v3trusttest.Source(now), "acme 4", "acme 3", "acme 4"),
	} {
		if err := v3trust.CheckPin(v, registry, catalog); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, v := range map[string]v3trust.Verified{
		"another key":                                 extra(t, v3trusttest.Source(now), "evil", "evil"),
		"another key put before the registry's":       extra(t, v3trusttest.Source(now), "evil", "evil", "acme 3"),
		"another key that names the registry's first": extra(t, v3trusttest.Source(now), "evil", "evil", "acme"),
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, v3trust.CheckPin(v, registry, catalog), "publisher_mismatch", "")
		})
	}

	// Nobody pinned it: no registry yet, or none of its addons in the namespace.
	foreign := extra(t, v3trusttest.Source(now), "evil", "evil")
	if err := v3trust.CheckPin(foreign, nil, catalog); err != nil {
		t.Errorf("no registry: %v", err)
	}
	// One that could not be read may have given the namespace to another.
	wantRefusal(t, v3trust.CheckPin(foreign, v3trust.Unread(v3trusttest.Registry(now).Origin()), catalog), "catalog_stale", "community_index")
	r := v3trusttest.Registry(now)
	r.Addons = r.Addons[1:]
	if err := v3trust.CheckPin(foreign, r.Index(t, now), nil); err != nil {
		t.Errorf("a namespace the registry has not: %v", err)
	}
	// The registry has the namespace, and its doc is not at hand: that is no yes.
	bare := &v3trust.Index{Root: registry.Root}
	if err := v3trust.CheckPin(foreign, bare, nil); !errors.Is(err, v3trust.ErrIncomplete) {
		t.Errorf("without the registry's doc: %v", err)
	}
	// Nor is a doc without its publisher's: the signer may be a former key of the registry's.
	r = v3trusttest.Registry(now)
	files := r.Files()
	entry, _ := registry.Root.Entry(v3trusttest.Referrals)
	unread, err := v3trust.VerifyDocument(registry.Root, v3trusttest.Referrals, files[entry.Doc])
	if err != nil {
		t.Fatal(err)
	}
	bare.Docs = map[string]*v3trust.Document{v3trusttest.Referrals: unread}
	if err := v3trust.CheckPin(extra(t, v3trusttest.Source(now), "acme 2", "acme 2"), bare, nil); !errors.Is(err, v3trust.ErrIncomplete) {
		t.Errorf("without the registry's doc of the publisher: %v", err)
	}
	// Nor is the source's doc without its publisher's: the chain there may lead to the signer.
	r = withExtra(v3trusttest.Source(now), "acme 4", "acme 3", "acme 4")
	files = r.Files()
	root, err := verifyRoot(r)
	if err != nil {
		t.Fatal(err)
	}
	entry, _ = root.Entry(extraRef)
	if unread, err = v3trust.VerifyDocument(root, extraRef, files[entry.Doc]); err != nil {
		t.Fatal(err)
	}
	v, err := v3trust.Link(unread, extraVersion, files[v3trust.ManifestFile(unread.Versions[0].ManifestSHA256)])
	if err != nil {
		t.Fatal(err)
	}
	if err := v3trust.CheckPin(v, registry, catalog); !errors.Is(err, v3trust.ErrIncomplete) {
		t.Errorf("without the source's doc of the publisher: %v", err)
	}
	// What did not come from a source has nothing to do with the pin.
	own, err := link(v3trusttest.Registry(now), v3trusttest.Referrals, "1.4.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := v3trust.CheckPin(own, bare, nil); err != nil {
		t.Errorf("the registry's own: %v", err)
	}
}

// outOfDate is r when nobody has signed it anew for days.
func outOfDate(r v3trusttest.Release) v3trusttest.Release {
	r.Expires = now.AddDate(0, 0, -2)
	r.Timestamp.Expires = r.Expires
	return r
}

// A key that is revoked hands the namespace the registry gave it to no other (§2.6): its thief signs
// a rotation to his own key and lists it in a source, where the registry does not look. Whoever has
// a say on what comes from a source revokes it there: the registry that pins the key, the catalog
// and the source itself. The root need not be in force: a registry out of date pins the key as well.
func TestCheckPinOfARevokedKey(t *testing.T) {
	registry, catalog, source := v3trusttest.Registry(now), v3trusttest.Catalog(now), v3trusttest.Source(now)
	for name, c := range map[string]struct {
		registry, catalog, source v3trusttest.Release
		keys                      []string // of the publisher in the source
		ok                        bool
	}{
		"by the registry":             {revoke(registry, "acme 3"), catalog, source, []string{"acme 3", "thief"}, false},
		"by a registry out of date":   {outOfDate(revoke(registry, "acme 3")), catalog, source, []string{"acme 3", "thief"}, false},
		"by the catalog":              {registry, revoke(catalog, "acme 3"), source, []string{"acme 3", "thief"}, false},
		"by a catalog out of date":    {registry, outOfDate(revoke(catalog, "acme 3")), source, []string{"acme 3", "thief"}, false},
		"by the source":               {registry, catalog, revoke(source, "acme 3"), []string{"acme 3", "thief"}, false},
		"a key further on":            {registry, revoke(catalog, "acme 4"), source, []string{"acme 3", "acme 4", "thief"}, false},
		"a key before the registry's": {revoke(registry, "acme 2"), catalog, source, []string{"acme 2", "acme 3", "thief"}, true},
		"nobody has revoked it yet":   {registry, catalog, source, []string{"acme 3", "thief"}, true},
	} {
		t.Run(name, func(t *testing.T) {
			v := extra(t, c.source, "thief", c.keys...)
			err := v3trust.CheckPin(v, c.registry.Index(t, now), c.catalog.Index(t, now))
			if c.ok {
				if err != nil {
					t.Error(err)
				}
				return
			}
			wantRefusal(t, err, "publisher_revoked", "")
		})
	}
	for name, r := range map[string]v3trusttest.Release{"registry": outOfDate(registry), "catalog": outOfDate(catalog)} {
		if err := r.Index(t, now).CheckFresh(now); err == nil {
			t.Errorf("the %s is in force, the test proves nothing of one out of date", name)
		}
	}
	// A panel that has never had the catalog goes by the others.
	wantRefusal(t, v3trust.CheckPin(extra(t, source, "thief", "acme 3", "thief"), revoke(registry, "acme 3").Index(t, now), nil), "publisher_revoked", "")
}
