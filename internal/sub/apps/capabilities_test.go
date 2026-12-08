package apps

import "testing"

// The gates on a core's version: a core is counted on only when it is known to have what it
// gets, and a mihomo gate says nothing of another family's core of a higher number.
func TestCapabilities(t *testing.T) {
	mihomo := func(v Version) App { return App{Family: FamilyMihomo, Core: v} }
	happ := App{Family: FamilyXray, Core: Version{26, 9, 9}}
	cases := []struct {
		name string
		got  bool
		want bool
	}{
		{"zero App, no core", App{}.MihomoHas(MRSSince), false},
		{"mihomo of no version", mihomo(Version{}).MihomoHas(MRSSince), false},
		{"mihomo older", mihomo(Version{1, 18, 6}).MihomoHas(MRSSince), false},
		{"mihomo at the release", mihomo(MRSSince).MihomoHas(MRSSince), true},
		{"xray of a higher number", happ.MihomoHas(MRSSince), false},
		{"a rule every core parses", App{}.TakesRule("DOMAIN-SUFFIX"), true},
		{"a younger rule, core unknown", mihomo(Version{}).TakesRule("DOMAIN-WILDCARD"), false},
		{"a younger rule, core older", mihomo(Version{1, 19, 11}).TakesRule("DOMAIN-WILDCARD"), false},
		{"a younger rule, core new", mihomo(Version{1, 19, 12}).TakesRule("DOMAIN-WILDCARD"), true},
		{"a younger rule, xray", happ.TakesRule("DOMAIN-REGEX"), false},
		{"fragment mask, xray new", App{Family: FamilyXray, Core: Version{26, 7, 11}}.TakesFragmentMask(), true},
		{"fragment mask, xray older", App{Family: FamilyXray, Core: Version{26, 7, 10}}.TakesFragmentMask(), false},
		{"fragment mask, xray unknown", App{Family: FamilyXray}.TakesFragmentMask(), false},
		{"fragment mask, mihomo", mihomo(Version{26, 7, 11}).TakesFragmentMask(), false},
		{"sing-box config, official app", App{Family: FamilySingBox, Whole: true, Core: Version{1, 12, 0}}.RunsSingBoxConfig(), true},
		{"sing-box config, older core", App{Family: FamilySingBox, Whole: true, Core: Version{1, 11, 15}}.RunsSingBoxConfig(), false},
		{"sing-box config, core unknown", App{Family: FamilySingBox, Whole: true}.RunsSingBoxConfig(), false},
		{"sing-box config, another app", App{Family: FamilySingBox, Core: Version{1, 13, 0}}.RunsSingBoxConfig(), false},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: %v, want %v", c.name, c.got, c.want)
		}
	}
}
