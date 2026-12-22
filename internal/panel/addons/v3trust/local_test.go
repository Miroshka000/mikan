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

// A source does not take a namespace the registry gave to another key (§2.1, В7): by the key
// that signed the version, whatever the source's own doc says of its publisher.
func TestCheckPin(t *testing.T) {
	registry := v3trusttest.Registry(now).Index(t, now)
	source := func(version string, signer string, keyNames ...string) v3trust.Verified {
		t.Helper()
		r := v3trusttest.Source(now)
		a := v3trusttest.Addon{Ref: "acme/extra", Versions: []v3trusttest.Version{{Version: version, Signer: v3trusttest.Key(signer)}}}
		for _, name := range keyNames {
			a.Keys = append(a.Keys, v3trusttest.Key(name))
		}
		r.Addons = append(r.Addons, a)
		v, err := link(r, a.Ref, version)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for name, v := range map[string]v3trust.Verified{
		"the registry's key":                       source("1.0.0", "acme 3", "acme 3"),
		"a former key of the registry's chain":     source("1.0.0", "acme 2", "acme 2"),
		"the first key of the registry's chain":    source("1.0.0", "acme", "acme"),
		"a rotation the registry has not seen yet": source("1.0.0", "acme 4", "acme 3", "acme 4"),
	} {
		if err := v3trust.CheckPin(v, registry); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, v := range map[string]v3trust.Verified{
		"another key":                                 source("1.0.0", "evil", "evil"),
		"another key put before the registry's":       source("1.0.0", "evil", "evil", "acme 3"),
		"another key that names the registry's first": source("1.0.0", "evil", "evil", "acme"),
	} {
		t.Run(name, func(t *testing.T) { wantRefusal(t, v3trust.CheckPin(v, registry), "publisher_mismatch", "") })
	}

	// Nobody pinned it: no registry yet, or none of its addons in the namespace.
	foreign := source("1.0.0", "evil", "evil")
	if err := v3trust.CheckPin(foreign, nil); err != nil {
		t.Errorf("no registry: %v", err)
	}
	r := v3trusttest.Registry(now)
	r.Addons = r.Addons[1:]
	if err := v3trust.CheckPin(foreign, r.Index(t, now)); err != nil {
		t.Errorf("a namespace the registry has not: %v", err)
	}
	// The registry has the namespace, and its doc is not at hand: that is no yes.
	bare := &v3trust.Index{Root: registry.Root}
	if err := v3trust.CheckPin(foreign, bare); !errors.Is(err, v3trust.ErrIncomplete) {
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
	if err := v3trust.CheckPin(source("1.0.0", "acme 2", "acme 2"), bare); !errors.Is(err, v3trust.ErrIncomplete) {
		t.Errorf("without the registry's doc of the publisher: %v", err)
	}
	// What did not come from a source has nothing to do with the pin.
	own, err := link(v3trusttest.Registry(now), v3trusttest.Referrals, "1.4.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := v3trust.CheckPin(own, bare); err != nil {
		t.Errorf("the registry's own: %v", err)
	}
}
