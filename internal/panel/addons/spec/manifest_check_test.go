package spec

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// allHostFeatures are what the host of the release has: each capability of an open phase.
var allHostFeatures = []string{"addons-v3", "bridge-subnet", "egress", "nft", "stop", "uid"}

// install is a way a manifest comes to the panel: the tier of its source, its runtime and the
// owner's developer mode.
type install struct {
	tier    Tier
	runtime string
	devMode bool
}

// installs are the ways of the matrix by name.
var installs = map[string]install{
	"official":            {tier: TierOfficial, runtime: "container"},
	"verified":            {tier: TierVerified, runtime: "container"},
	"community":           {tier: TierCommunity, runtime: "container"},
	"local":               {tier: TierLocal, runtime: "container"},
	"local external":      {tier: TierLocal, runtime: "external"},
	"local, dev":          {tier: TierLocal, runtime: "container", devMode: true},
	"local external, dev": {tier: TierLocal, runtime: "external", devMode: true},
}

func (in install) env() CheckEnv {
	return CheckEnv{Tier: in.tier, DevMode: in.devMode, PanelFeatures: PanelFeatures(), HostFeatures: allHostFeatures}
}

// members are the least manifest that comes this way.
func (in install) members() map[string]any {
	ns := map[Tier]string{TierOfficial: "getmikan", TierLocal: "local"}[in.tier]
	if ns == "" {
		ns = "acme"
	}
	m := map[string]any{
		"manifest": 3, "ref": ns + "/tool", "version": "1.0.0",
		"name": map[string]any{"en": "Tool"}, "description": map[string]any{"en": "A tool"},
		"engines": map[string]any{"addon-api": ">=3.0 <4"},
		"runtime": map[string]any{"type": "external"},
	}
	if in.runtime == "container" {
		m["runtime"] = map[string]any{"type": "container", "image": "ghcr.io/" + ns + "/tool", "digest": "sha256:" + strings.Repeat("ab", 32)}
	}
	if in.tier != TierLocal {
		m["publisher"] = map[string]any{"ns": ns, "key": testPublisherKey}
	}
	if in.tier == TierVerified {
		m["source"] = map[string]any{"repo": "github.com/acme/tool", "commit": strings.Repeat("ab", 20)}
	}
	return m
}

// testPublisherKey is the key of the fixtures in testdata/addons-v3/manifests.
const testPublisherKey = "ed25519:MCowBQYDK2VwAyEAPUAXw+hDiVqStwqnTRt+vJyYLM8uxJaMwM1V8Sr0Zgw="

// manifestWith reads the least manifest of the way with members, the top-level members of one
// written without the braces, in place of its own.
func manifestWith(t *testing.T, in install, members string) *manifest.Manifest {
	t.Helper()
	doc := in.members()
	if members != "" {
		var over map[string]any
		if err := json.Unmarshal([]byte("{"+members+"}"), &over); err != nil {
			t.Fatalf("%s: %v", members, err)
		}
		maps.Copy(doc, over)
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Parse(b)
	if err != nil {
		t.Fatalf("Parse of %s: %v", members, err)
	}
	return m
}

// verdict is what a test expects of a check: the code and the value of the refusal, or "".
func verdict(e *InstallError) string {
	if e == nil {
		return ""
	}
	return strings.TrimSpace(e.Code + " " + e.Value)
}

func checkWith(t *testing.T, in install, members string) (Checked, string) {
	t.Helper()
	got, e := CheckManifest(manifestWith(t, in, members), in.env())
	if e != nil && e.Reason == "" {
		t.Errorf("%s: a refusal without a reason: %+v", members, e)
	}
	return got, verdict(e)
}

// why is the why of a permission in the tables below.
const why = `"why": {"en": "It is needed"}`

// The rules that ask for a tier, by each way a manifest comes (§2.5, §2.8, §10.4, §11). A way a
// row does not name passes.
func TestCheckManifestByTier(t *testing.T) {
	const (
		mask     = "manifest_invalid /egress/0/host"
		hosts    = "manifest_invalid /egress"
		image    = "manifest_invalid /runtime/image"
		external = "manifest_invalid /runtime/type"
	)
	// unofficial refuses the ways that are neither official nor verified and not local's own by
	// the developer mode, which a container does not have.
	unofficial := func(verdict string) map[string]string {
		return map[string]string{"community": verdict, "local": verdict, "local external": verdict, "local, dev": verdict}
	}
	withDev := func(verdict string) map[string]string {
		out := unofficial(verdict)
		out["local external, dev"] = verdict
		return out
	}
	seventeen := make([]string, 17)
	for i := range seventeen {
		seventeen[i] = fmt.Sprintf(`{"host": "h%d.acme.dev"}`, i)
	}
	for _, tc := range []struct {
		name, members string
		want          map[string]string
	}{
		{"nothing asked", "", nil},
		{"a scope for all", `"permissions": [{"scope": "catalog:read"}]`, nil},
		{"an ov scope", `"permissions": [{"scope": "users.link:read", ` + why + `}]`, unofficial("tier_denied users.link:read")},
		{"an optional ov scope", `"permissions": [{"scope": "traffic.detail:read", "optional": true, ` + why + `}]`, unofficial("tier_denied traffic.detail:read")},
		{"an ov scope of a later phase", `"permissions": [{"scope": "net:via_node", ` + why + `}]`, unofficial("tier_denied net:via_node")},
		{"an ov scope without a developer mode", `"permissions": [{"scope": "node:protocol", ` + why + `}]`, withDev("tier_denied node:protocol")},
		{"data for the nodes", `"contributes": {"node": {"data": true}}`, unofficial("tier_denied contributes.node.data")},
		{"a protocol on the nodes", `"contributes": {"node": {"protocol": {"id": "p", "images": {"amd64": {"image": "x", "digest": "sha256:` + strings.Repeat("ab", 32) + `"}}}}}`,
			withDev("tier_denied contributes.node.protocol")},
		{"own servers in the subscription", `"contributes": {"transform": {"servers": true}}`, unofficial("tier_denied contributes.transform.servers")},
		{"a policy of the subscription", `"contributes": {"transform": {"policy": true}}`, nil},
		{"a format", `"contributes": {"transform": {"formats": [{"id": "f", "module": "sha256:` + strings.Repeat("ab", 32) + `"}]}}`, unofficial("tier_denied contributes.transform.formats")},
		{"an anti-fraud hook", `"contributes": {"hooks": [{"point": "before.trial"}]}, "permissions": [{"scope": "hooks:before.trial", ` + why + `}]`, nil},
		{"a hook of the ov", `"contributes": {"hooks": [{"point": "before.trial"}, {"point": "before.invoice"}]}`, unofficial("tier_denied contributes.hooks")},
		{"an anti-fraud hook with a way out", `"contributes": {"hooks": [{"point": "before.trial"}]}, "egress": [{"host": "api.acme.dev"}]`, unofficial("tier_denied contributes.hooks")},
		{"an anti-fraud hook's scope with a way out", `"permissions": [{"scope": "hooks:before.trial", ` + why + `}], "egress": [{"host": "api.acme.dev"}]`, unofficial("tier_denied hooks:before.trial")},
		{"a mask", `"egress": [{"host": "*.acme.dev"}]`, withDev(mask)},
		{"17 hosts", `"egress": [` + strings.Join(seventeen, ",") + `]`, withDev(hosts)},
		{"16 hosts", `"egress": [` + strings.Join(seventeen[1:], ",") + `]`, nil},
		{"a payment adapter", `"contributes": {"payment": {"currencies": ["RUB"], "api_hosts": ["api.pay.dev"], "checkout_hosts": ["pay.dev"]}}`,
			map[string]string{"verified": "tier_denied contributes.payment", "community": "tier_denied contributes.payment", "local": "tier_denied contributes.payment",
				"local external": "tier_denied contributes.payment", "local, dev": "tier_denied contributes.payment", "local external, dev": "tier_denied contributes.payment"}},
		{"a process", `"runtime": {"type": "external"}`, map[string]string{"official": external, "verified": external, "community": external}},
		{"WebAssembly", `"runtime": {"type": "wasm", "module": "sha256:` + strings.Repeat("ab", 32) + `"}`,
			map[string]string{"official": "host_outdated wasm", "verified": "host_outdated wasm", "community": "host_outdated wasm", "local": "host_outdated wasm",
				"local external": "host_outdated wasm", "local, dev": "host_outdated wasm", "local external, dev": "host_outdated wasm"}},
		{"another's image", runtimeImage("ghcr.io/acme/tool"), map[string]string{"official": image}},
		{"an image next to getmikan's", runtimeImage("ghcr.io/getmikan-evil/tool"), map[string]string{"official": image}},
		{"an image of getmikan's", runtimeImage("ghcr.io/getmikan/tool"), nil},
		{"an image of Docker Hub", runtimeImage("acme/tool"), map[string]string{"official": image}},
		{"an image of this server's registry", runtimeImage("localhost:5000/tool"), map[string]string{"official": image, "verified": image, "community": image}},
		{"an image of the network's registry", runtimeImage("10.0.0.5:5000/tool"), map[string]string{"official": image, "verified": image, "community": image}},
	} {
		for name, in := range installs {
			if _, got := checkWith(t, in, tc.members); got != tc.want[name] {
				t.Errorf("%s, %s: got %q, want %q", tc.name, name, got, tc.want[name])
			}
		}
	}
}

// runtimeImage is the runtime of a container with the image.
func runtimeImage(image string) string {
	return `"runtime": {"type": "container", "image": "` + image + `", "digest": "sha256:` + strings.Repeat("ab", 32) + `"}`
}

// What the admin gives of a manifest of the developer mode ends with the mode by a scope or by a
// contribution of it (§2.8), and outlives it without either.
func TestNeedsDevMode(t *testing.T) {
	link := Grant{Permissions: []Permission{{Scope: "users:read"}, {Scope: "users.link:read"}}}
	for name, c := range map[string]struct {
		checked Checked
		given   Grant
		want    bool
	}{
		"a scope of the mode":           {Checked{DevMode: true}, link, true},
		"a contribution of the mode":    {Checked{DevMode: true}, Grant{Contributes: []string{"transform.servers"}}, true},
		"neither":                       {Checked{DevMode: true}, Grant{Permissions: link.Permissions[:1], Contributes: []string{"events.subscribe"}}, false},
		"a manifest that asks for none": {Checked{}, link, false},
	} {
		if got := c.checked.NeedsDevMode(c.given, TierLocal); got != c.want {
			t.Errorf("%s: %t", name, got)
		}
	}
}
