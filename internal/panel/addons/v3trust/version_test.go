package v3trust

import (
	"slices"
	"strings"
	"testing"
)

// The order of SemVer 2.0 (§11), its own example among it. Each version of a line comes before
// every one of the lines after it; those of one line are equal in order.
func TestCompareVersions(t *testing.T) {
	order := [][]string{
		{"0.0.0-0"}, {"0.0.0"}, {"0.0.1"}, {"0.9.9"},
		{"1.0.0-0"}, {"1.0.0-1", "1.0.0-01"}, {"1.0.0-9"}, {"1.0.0-10"}, {"1.0.0-10.a"}, {"1.0.0--"}, {"1.0.0-A"},
		{"1.0.0-alpha", "1.0.0-alpha+1"}, {"1.0.0-alpha.1"}, {"1.0.0-alpha.beta"}, {"1.0.0-beta"}, {"1.0.0-beta.2"}, {"1.0.0-beta.11"}, {"1.0.0-rc.1"},
		{"1.0.0", "1.0.0+build", "1.0.0+build-2.0"}, {"1.0.1-rc.1"}, {"1.0.1"}, {"1.2.0"}, {"1.10.0"}, {"2.0.0"}, {"10.0.0"},
		{"18446744073709551615.0.0"}, {"18446744073709551616.0.0"}, {strings.Repeat("9", 59) + ".0.0"},
	}
	sign := func(n int) int { return max(-1, min(1, n)) }
	for i, line := range order {
		for j, other := range order {
			for _, a := range line {
				for _, b := range other {
					want := sign(i - j)
					if got := sign(compareVersions(a, b)); got != want {
						t.Errorf("%s against %s: %d, want %d", a, b, got, want)
					}
				}
			}
		}
		for _, v := range line {
			if checkVersion("", v) != nil {
				t.Errorf("%s is no version of the schemas", v)
			}
		}
	}
	shuffled := []string{"1.0.0", "1.0.0-rc.1", "0.9.9", "1.0.0-beta.11"}
	slices.SortFunc(shuffled, compareVersions)
	if want := []string{"0.9.9", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0"}; !slices.Equal(shuffled, want) {
		t.Errorf("%v, want %v", shuffled, want)
	}
}

// A reason is bounded: it may quote a key of the document as long as the document.
func TestReasonsAreBounded(t *testing.T) {
	if got := clip(strings.Repeat("я", reasonMax)); len(got) > reasonMax+len("…") || !strings.HasSuffix(got, "…") || strings.ContainsRune(got, '\uFFFD') {
		t.Errorf("%d bytes: %q", len(got), got[len(got)-10:])
	}
	if got := clip("short"); got != "short" {
		t.Errorf("%q", got)
	}
}
