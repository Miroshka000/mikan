package main

import (
	"fmt"
	"os"
	"slices"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The bot asks for its ceiling and nothing else: less would leave the installation without a scope it
// needs, more would wait for the admin's consent.
func TestManifestAsksForItsCeiling(t *testing.T) {
	m, err := manifest.Parse(manifestJSON)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../spec/addons/official/telegram.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var official struct {
		Addon struct {
			Ref    string   `yaml:"ref"`
			Points []string `yaml:"points"`
		} `yaml:"addon"`
		Ceiling []struct {
			Scope   string   `yaml:"scope"`
			Objects []string `yaml:"objects"`
			Fields  []string `yaml:"fields"`
		} `yaml:"ceiling"`
	}
	if err := yaml.Unmarshal(raw, &official); err != nil {
		t.Fatal(err)
	}
	var want, got []string
	for _, c := range official.Ceiling {
		objects := ""
		if len(c.Objects) > 0 {
			objects = c.Objects[0]
		}
		want = append(want, fmt.Sprint(c.Scope, " ", objects, " ", c.Fields))
	}
	for _, p := range m.Permissions {
		got = append(got, fmt.Sprint(p.Scope, " ", p.Objects, " ", p.Fields))
		if p.Optional {
			t.Errorf("%s is optional", p.Scope)
		}
	}
	slices.Sort(want)
	slices.Sort(got)
	if m.Ref != official.Addon.Ref || !slices.Equal(got, want) {
		t.Errorf("%s asks for\n%q, want\n%q", m.Ref, got, want)
	}
	if len(m.Egress)+len(m.Secrets) > 0 || !slices.Equal(m.Contributes.Paths, official.Addon.Points) {
		t.Errorf("the bot contributes %q and is to hold the bot alone, and goes nowhere else", m.Contributes.Paths)
	}
}
