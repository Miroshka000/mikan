package v3consent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"
	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3trust"
)

const manifests = "../../../../testdata/addons-v3/manifests/valid/"

// testKey is the publisher's key of the fixtures.
const testKey = "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="

// allHostFeatures are what the host of the release has.
var allHostFeatures = []string{"addons-v3", "bridge-subnet", "egress", "nft", "stop", "uid"}

// doc is a manifest before it is written out.
type doc map[string]any

// members reads the members of a JSON object written without its braces.
func members(t *testing.T, text string) doc {
	t.Helper()
	var d doc
	if err := json.Unmarshal([]byte("{"+text+"}"), &d); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return d
}

// with is d with the members of text in place of its own.
func (d doc) with(t *testing.T, text string) doc {
	t.Helper()
	out := maps.Clone(d)
	maps.Copy(out, members(t, text))
	return out
}

func (d doc) bytes(t *testing.T) []byte {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fixture reads a manifest of testdata/addons-v3/manifests/valid.
func fixture(t *testing.T, name string) doc {
	t.Helper()
	b, err := os.ReadFile(manifests + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return members(t, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(b)), "{"), "}"))
}

// tool is the least manifest that comes from kind.
func tool(kind v3auth.SourceKind) doc {
	ns := map[v3auth.SourceKind]string{v3auth.SourceCatalog: "getmikan", v3auth.SourceLocal: "local"}[kind]
	if ns == "" {
		ns = "acme"
	}
	d := doc{"manifest": 3, "ref": ns + "/tool", "version": "1.0.0", "name": doc{"en": "Tool"}, "description": doc{"en": "A tool"},
		"engines": doc{"addon-api": ">=3.0 <4"}, "runtime": doc{"type": "external"}}
	if kind != v3auth.SourceLocal {
		d["publisher"] = doc{"ns": ns, "key": testKey}
		d["runtime"] = doc{"type": "container", "image": "ghcr.io/" + ns + "/tool", "digest": "sha256:" + strings.Repeat("ab", 32)}
	}
	return d
}

// asking is tool with permissions: each is a scope, or the members of one without its braces.
func asking(t *testing.T, permissions ...string) doc {
	t.Helper()
	list := make([]doc, len(permissions))
	for i, p := range permissions {
		if !strings.HasPrefix(p, `"`) {
			p = `"scope": "` + p + `"`
		}
		list[i] = members(t, p)
		list[i]["why"] = doc{"en": "It needs it"}
	}
	d := tool(v3auth.SourceRegistry)
	d["permissions"] = list
	return d
}

// verified is d as its chain of trust gives it.
func verified(t *testing.T, kind v3auth.SourceKind, d doc) v3trust.Verified {
	t.Helper()
	body := d.bytes(t)
	m, err := manifest.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	v := v3trust.Verified{Kind: kind, Tier: v3trust.TierOf(kind), Ref: m.Ref, Version: m.Version, Manifest: m, Body: body, Source: m.Source,
		ManifestSHA256: hex.EncodeToString(sum[:]), Digest: m.Runtime.Digest}
	if v.Digest == "" {
		v.Digest = "sha256:" + v.ManifestSHA256
	}
	if m.Publisher != nil {
		key, err := addontrust.ParsePublisherKey(m.Publisher.Key)
		if err != nil {
			t.Fatal(err)
		}
		v.PublisherFP = addontrust.Fingerprint(key)
	}
	return v
}

// fixtureSource is a source of a version as a document gives it.
func fixtureSource() *manifest.Source {
	return &manifest.Source{Repo: "github.com/acme/referrals", Commit: strings.Repeat("ab", 20)}
}

// lookAt is the window's input for d from kind on a panel with three tariffs.
func lookAt(t *testing.T, kind v3auth.SourceKind, d doc) WindowInput {
	t.Helper()
	return WindowInput{Version: verified(t, kind, d), HostFeatures: allHostFeatures, KVLimitMiB: 256,
		Tariffs: []ConsentOption{{ID: 1, Name: "Месяц"}, {ID: 2, Name: "Год"}, {ID: 5, Name: "Пробный"}}}
}

// choosing is in with the choices written as JSON.
func choosing(t *testing.T, in WindowInput, choices string) WindowInput {
	t.Helper()
	in.Choices = ConsentChoices{}
	if choices == "" {
		return in
	}
	dec := json.NewDecoder(strings.NewReader(choices))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in.Choices); err != nil {
		t.Fatalf("%s: %v", choices, err)
	}
	return in
}

func build(t *testing.T, in WindowInput) ConsentWindow {
	t.Helper()
	w, err := Build(in, spec.LangEn)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// approve is the grant the admin approves by the window of in, and its level.
func approve(t *testing.T, in WindowInput) (v3auth.GrantRecord, spec.Danger) {
	t.Helper()
	grant, danger, err := Apply(build(t, in))
	if err != nil {
		t.Fatal(err)
	}
	return grant, danger
}

// installed is d as it runs from kind, approved with the choices.
func installed(t *testing.T, kind v3auth.SourceKind, d doc, choices string) *Installed {
	t.Helper()
	in := choosing(t, lookAt(t, kind, d), choices)
	grant, _ := approve(t, in)
	grant.Slot, grant.Rev, grant.State = v3auth.SlotCurrent, 4, v3auth.GrantActive
	return &Installed{Version: in.Version.Version, Grant: grant, Manifest: in.Version.Body}
}

// update is the window's input for d over the installation.
func update(t *testing.T, kind v3auth.SourceKind, was *Installed, d doc) WindowInput {
	t.Helper()
	in := lookAt(t, kind, d)
	in.Installed = was
	return in
}

func scopeOf(t *testing.T, w ConsentWindow, scope string) ConsentScope {
	t.Helper()
	i := slices.IndexFunc(w.Scopes, func(s ConsentScope) bool { return s.Scope == scope })
	if i < 0 {
		t.Fatalf("no scope %s in the window", scope)
	}
	return w.Scopes[i]
}

// refusedChoice is the choice err refuses, the test failed for any other error.
func refusedChoice(t *testing.T, err error) *ChoiceError {
	t.Helper()
	var refused *ChoiceError
	if !errors.As(err, &refused) {
		t.Fatalf("error %v, want a refused choice", err)
	}
	return refused
}
