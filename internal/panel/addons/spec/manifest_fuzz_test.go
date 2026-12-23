package spec

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Whatever manifest passes, by any way it may come, its grant holds only what the tier may have
// and this panel gives, and no request of the addon goes to Telegram.
func FuzzCheckManifest(f *testing.F) {
	fixtures, err := filepath.Glob("../../../../testdata/addons-v3/manifests/valid/*.json")
	if err != nil || len(fixtures) == 0 {
		f.Fatalf("no fixtures (%v)", err)
	}
	for _, path := range fixtures {
		b, err := os.ReadFile(path)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	for _, in := range installs {
		b, err := json.Marshal(in.members())
		if err != nil {
			f.Fatal(err)
		}
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		m, err := manifest.Parse(b)
		if err != nil {
			return
		}
		for name, in := range installs {
			env := in.env()
			got, e := CheckManifest(m, env)
			if e != nil {
				if _, ok := Errors[e.Code]; !ok || e.Reason == "" {
					t.Errorf("%s: %+v is no refusal of the contract", name, e)
				}
				continue
			}
			checkSoundGrant(t, name, env, m, got)
		}
	})
}

func checkSoundGrant(t *testing.T, name string, env CheckEnv, m *manifest.Manifest, got Checked) {
	t.Helper()
	g := got.Grant
	for _, p := range g.Permissions {
		if err := Eligible(p, env.Tier, env.DevMode, m.Runtime.Type, env.HostBuilt); err != nil || !scopeOpen(Scopes[p.Scope]) {
			t.Errorf("%s holds %s (%v)", name, p.Scope, err)
		}
		if p.Scope == "users.link:read" && env.Tier == TierLocal && !got.DevMode {
			t.Errorf("%s holds %s beyond the developer mode", name, p.Scope)
		}
		if needed := MissingScope(p.Scope, func(scope string) bool { return asksScope(g, scope) }); needed != "" {
			t.Errorf("%s holds %s without %s", name, p.Scope, needed)
		}
	}
	for _, path := range g.Contributes {
		if contributionPhase(path, env.Tier) > OpenPhase {
			t.Errorf("%s contributes %s of a later phase", name, path)
		}
	}
	if most, ok := EgressHostsMax[env.Tier]; ok && len(g.Egress) > most {
		t.Errorf("%s has %d hosts", name, len(g.Egress))
	}
	hosts := slices.Clone(g.Payment.API)
	for _, r := range g.Egress {
		hosts = append(hosts, strings.TrimPrefix(r.Host, EgressMaskPrefix))
	}
	for _, s := range g.Secrets {
		hosts = append(hosts, s.Hosts...)
		if s.delivery() == DeliveryRef && s.hasHosts() != (s.Inject != "") {
			t.Errorf("%s: the secret %s has hosts %t and stands at %q", name, s.Name, s.hasHosts(), s.Inject)
		}
	}
	for _, h := range hosts {
		if _, err := ReachableHost(h); err != nil {
			t.Errorf("%s goes to %s", name, h)
		}
	}
	if (g.PublisherFP == "") != (env.Tier == TierLocal && strings.HasPrefix(m.Ref, "local/")) {
		t.Errorf("%s: %s has the fingerprint %q", name, m.Ref, g.PublisherFP)
	}
}
