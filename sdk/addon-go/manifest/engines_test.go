package manifest

import (
	"fmt"
	"testing"
)

// A range of the addon API is comparisons of 3.N: its lower bound says the panel, its only
// upper bound is <4 (§14.2, Р29). -1 is a range every panel refuses.
func TestOldestMinor(t *testing.T) {
	for text, want := range map[string]int{
		">=3.0 <4":          0,
		">=3.1 <4":          1,
		"<4 >=3.12":         12,
		">=3.0":             0,
		">=3":               0,
		">=3 <4":            0,
		"<4":                0,
		"<4.0":              0,
		"<4.0.0":            0,
		">=3.0<4":           0,
		">= 3.2 < 4":        2,
		"\t>=3.2\n<4 ":      2,
		">=3.0 >=3.2 <4":    2,
		">3.0 <4":           1, // the API has no patches: the first version above 3.0 is 3.1
		">3.0.5 <4":         1,
		">=3.2.0 <4":        2,
		">=3.2.1 <4":        3,
		"^3.1":              1,
		"^3":                0,
		"":                  -1,
		" ":                 -1,
		"3.0":               -1, // =3.0, so below 3.1
		"=3.0":              -1,
		"~3.0":              -1,
		"~3":                -1,
		">=3.0 <3.2":        -1,
		">=3.0 <=3.5":       -1,
		">=3.0 <=4":         -1,
		">=3.0 <4.1":        -1,
		">=3.0 <4.0.1":      -1,
		">=3.0 <5":          -1,
		">=3.0 4":           -1,
		">=2.0 <4":          -1,
		">=4":               -1,
		">=4.0 <4":          -1,
		"^2.9":              -1,
		">3":                -1, // 3.0.1 or 4 by the reader
		">=3.01 <4":         -1,
		">=03.1 <4":         -1,
		">=3.0.0.0 <4":      -1,
		">=3. <4":           -1,
		">=.1 <4":           -1,
		">=3.0 || <4":       -1,
		">=3.x":             -1,
		"=>3.0":             -1,
		">=3.0 - 3.5":       -1,
		">=3.0-beta":        -1,
		"*":                 -1,
		"latest":            -1,
		">=3.99999999999":   -1,
		"\u00a0>=\u00a03.0": -1,
	} {
		got, err := oldestMinor(text)
		if err != nil {
			got = -1
		}
		if got != want {
			t.Errorf("%q: %d (%v), want %d", text, got, err, want)
		}
	}
}

func TestEnginesGivesTheOldestVersion(t *testing.T) {
	m := Manifest{Requires: Requires{AddonAPI: ">=3.7 <4"}}
	if got, err := m.Engines(); err != nil || got != "3.7" {
		t.Errorf("%q (%v), want 3.7", got, err)
	}
	m.Requires.AddonAPI = ">=3.0 <3.2"
	if got, err := m.Engines(); err == nil {
		t.Errorf("%q for a range with another upper bound, want an error", got)
	}
}

// Any range that reads names the version the check takes it by: 3.N on a panel of 3.N passes,
// and the panel before it is outdated.
func TestEnginesAgainstThePanel(t *testing.T) {
	newer := fmt.Sprintf(">=%d.%d <4", protocol, apiMinor+1)
	for text, wantCode := range map[string]string{
		fmt.Sprintf(">=%d.%d <4", protocol, apiMinor): "",
		newer: CodePanelOutdated,
		fmt.Sprintf(">=%d.%d <%d.%d", protocol, apiMinor+1, protocol, 9): CodeInvalid,
	} {
		e := checkVersions(map[string]any{"manifest": number(protocol), "engines": map[string]any{"addon-api": text}})
		if got := codeOf(e); got != wantCode {
			t.Errorf("%q: %q, want %q", text, got, wantCode)
		}
	}
	e := checkVersions(map[string]any{"manifest": number(protocol), "engines": map[string]any{"addon-api": newer}})
	if want := fmt.Sprintf("addon-api %d.%d", protocol, apiMinor+1); e == nil || e.Feature != want || e.Pointer != "/engines/addon-api" {
		t.Errorf("%+v, want the feature %q", e, want)
	}
}
