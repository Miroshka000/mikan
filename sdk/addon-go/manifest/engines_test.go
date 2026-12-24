package manifest

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// A range of the addon API is comparisons of 3.N: its lower bound says the panel, its only
// upper bound is <4 (§14.2, Р29). null is a range every panel refuses. The host reads the same ones.
func TestOldestMinor(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/addons-v3/api-ranges.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Ranges map[string]*int `json:"ranges"`
	}
	if err := json.Unmarshal(raw, &table); err != nil || len(table.Ranges) == 0 {
		t.Fatalf("api-ranges.json: %d ranges (%v)", len(table.Ranges), err)
	}
	for text, minor := range table.Ranges {
		want := -1
		if minor != nil {
			want = *minor
		}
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
