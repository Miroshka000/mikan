package addonspec

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// featureName is the grammar of a feature name, as engines.features of the manifest has it.
var featureName = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// addonAPIMinor is a minor of the addon API: 3.N.
var addonAPIMinor = regexp.MustCompile(`^3\.(0|[1-9][0-9]*)$`)

func TestFeatures(t *testing.T) {
	c := load(t)
	f := c.Features
	if !addonAPIMinor.MatchString(f.AddonAPI) {
		t.Errorf("features.yaml addon_api %q is not 3.N", f.AddonAPI)
	}
	for _, name := range f.Features.Keys {
		ft, w := f.Features.Items[name], "features.yaml "+name
		if !featureName.MatchString(name) {
			t.Errorf("%s: the name does not fit engines.features", w)
		}
		if ft.Side != FeatureSidePanel && ft.Side != FeatureSideSDK {
			t.Errorf("%s: side %q", w, ft.Side)
		}
		if !slices.Contains(intPhases, ft.Phase) || !addonAPIMinor.MatchString(ft.Since) || versionAfter(ft.Since, f.AddonAPI) {
			t.Errorf("%s: phase %d, since %q after addon_api %s", w, ft.Phase, ft.Since, f.AddonAPI)
		}
		if ft.Title["ru"] == "" || ft.Title["en"] == "" || ft.Summary["ru"] == "" || ft.Summary["en"] == "" {
			t.Errorf("%s: title and summary need ru and en", w)
		}
		if _, clash := c.HostFeatures.Features.Get(name); clash {
			t.Errorf("%s: also a host feature; a name means one thing", w)
		}
	}
}

// versionAfter reports whether minor a comes after minor b.
func versionAfter(a, b string) bool {
	pa, errA := versionParts(a)
	pb, errB := versionParts(b)
	return errA == nil && errB == nil && slices.Compare(pa, pb) > 0
}

// The panel features the SDK examples ask for in engines.features are panel features of
// features.yaml; an SDK-side name there would refuse the install on every panel.
func TestExampleEnginesFeaturesAreKnown(t *testing.T) {
	c := load(t)
	paths, err := filepath.Glob(sdkExamples)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		v, err := decodeJSON(readFile(t, p))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		engines, _ := v.(map[string]any)["engines"].(map[string]any)
		names, _ := engines["features"].([]any)
		for _, n := range names {
			ft, ok := c.Features.Features.Get(n.(string))
			if !ok || ft.Side != FeatureSidePanel {
				t.Errorf("%s: engines.features names %v, which is no panel feature", p, n)
			}
		}
	}
}

// needed_for of a host feature names runtime.<type> of the schema or contributes.<path> of
// points.yaml: the panel refuses what needs a missing feature by these names (§14.2).
func TestHostFeaturesNeededFor(t *testing.T) {
	c := load(t)
	s := parseSchema(t, "manifest.schema.json", c.ManifestSchema)
	runtimes, err := s.resolve("/$defs/runtime/properties/type/enum")
	if err != nil {
		t.Fatal(err)
	}
	paths := contributionPaths(t, c)
	for _, name := range c.HostFeatures.Features.Keys {
		for _, need := range c.HostFeatures.Features.Items[name].NeededFor {
			kind, rest, _ := strings.Cut(need, ".")
			_, isPath := paths[rest]
			if !(kind == "runtime" && slices.Contains(runtimes.([]any), any(rest)) || kind == "contributes" && isPath) {
				t.Errorf("host_features.yaml %s: needed_for %q is neither runtime.<type> nor contributes.<path>", name, need)
			}
		}
	}
}
