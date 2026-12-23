package spec

import (
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The form of the admin's own bot (web, addon-own-bot-model.ts) writes these manifests: vitest holds the
// form to them, and this test the panel to every choice of permissions and runtime the form has. None of
// them is a matter of the developer mode, and the grant asks for no more than was ticked.
func TestCheckManifestOfOwnBot(t *testing.T) {
	const dir = "../../../../testdata/addons-v3/own-bot/"
	full, external := readManifest(t, dir+"container.json"), readManifest(t, dir+"external.json")
	ticked := full.Permissions[1:] // the first is bot:holder, which the form always asks for
	for _, runtime := range []manifest.Runtime{full.Runtime, external.Runtime} {
		for set := range 1 << len(ticked) {
			m := *full
			m.Runtime, m.Permissions = runtime, slices.Clone(full.Permissions[:1])
			for i, p := range ticked {
				if set&(1<<i) != 0 {
					m.Permissions = append(m.Permissions, p)
				}
			}
			got, e := CheckManifest(&m, installs["local"].env())
			if e != nil {
				t.Fatalf("%s, permissions %b: %v", runtime.Type, set, e)
			}
			if len(got.Grant.Permissions) != len(m.Permissions) || len(got.Grant.Inactive) > 0 || got.DevMode {
				t.Errorf("%s, permissions %b: the grant is %+v", runtime.Type, set, got.Grant)
			}
		}
	}
	if _, e := CheckManifest(external, installs["local external"].env()); e != nil {
		t.Errorf("the form as it opens: %v", e)
	}
}
