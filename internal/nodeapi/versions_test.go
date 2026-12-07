package nodeapi

import "testing"

// A node is counted on for what a release brought only when it said it runs that release or
// a later one; it is held back from it only when it said it runs an older one.
func TestVersionGates(t *testing.T) {
	const first = "0.5.2.1-rc.12"
	for _, c := range []struct {
		v          string
		has, lacks bool
	}{
		{"", false, false},             // not reported yet
		{"dev", true, false},           // a developer's build
		{"0.5.2.1-rc.11", false, true}, // older
		{"0.5.2.1-rc.12", true, false}, // the release
		{"0.5.2.1", true, false},       // the release after the pre-releases
		{"0.5.2.0", false, true},       // an older release
		{"0.5.3.0-rc.1", true, false},  // a later pre-release
	} {
		if got := VersionHas(c.v, first); got != c.has {
			t.Errorf("VersionHas(%q): %v, want %v", c.v, got, c.has)
		}
		if got := VersionLacks(c.v, first); got != c.lacks {
			t.Errorf("VersionLacks(%q): %v, want %v", c.v, got, c.lacks)
		}
	}
}
