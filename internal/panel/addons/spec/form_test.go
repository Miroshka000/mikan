package spec

import (
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// The form keeps the author's order and values, and only its words are cleaned: a property may
// be named as a keyword is.
func TestFormOf(t *testing.T) {
	m := manifestWith(t, installs["community"], `"settings": {"type": "object", "required": ["zeta"], "properties": {
		"zeta": {"type": "string", "default": "a\u200bb", "title": {"en": "Z\u202eeta", "ru": "\u200b"}, "description": {"en": "One\ntwo"}},
		"title": {"enum": ["x\u200b", 7.50], "title": {"en": "Ti\u200btle"}},
		"alpha": {"type": "array", "title": {"en": "<b>"}, "items": {"type": "object", "title": {"en": "I\u200btem"}, "properties": {
			"description": {"type": "string", "title": {"en": "In\u2066side"}}}}}}}`)
	// The least manifest is written by encoding/json, which sorts: the author's order is Raw's.
	m.Settings.Raw = []byte(`{"type": "object", "required": ["zeta"], "properties": {
		"zeta": {"type": "string", "default": "a\u200bb", "title": {"en": "Z\u202eeta", "ru": "\u200b"}, "description": {"en": "One\ntwo"}},
		"title": {"enum": ["x\u200b", 7.50], "title": {"en": "Ti\u200btle"}},
		"alpha": {"type": "array", "title": {"en": "<b>"}, "items": {"type": "object", "title": {"en": "I\u200btem"}, "properties": {
			"description": {"type": "string", "title": {"en": "In\u2066side"}}}}}}}`)
	got, err := FormOf(m.Settings)
	want := `{"type":"object","required":["zeta"],"properties":{` +
		`"zeta":{"type":"string","default":"a\u200bb","title":{"en":"Zeta"},"description":{"en":"One two"}},` +
		`"title":{"enum":["x\u200b", 7.50],"title":{"en":"Title"}},` +
		`"alpha":{"type":"array","title":{"en":"\u003cb\u003e"},"items":{"type":"object","title":{"en":"Item"},"properties":{` +
		`"description":{"type":"string","title":{"en":"Inside"}}}}}}}`
	if err != nil || string(got) != want {
		t.Errorf("%v\n got %s\nwant %s", err, got, want)
	}
	if got, err := FormOf(nil); got != nil || err != nil {
		t.Errorf("no form: %s, %v", got, err)
	}
	// A pattern is the server's to match (pattern of manifest.schema.json); a field or a value named
	// so is no pattern.
	got, err = FormOf(&manifest.Settings{Raw: []byte(`{"properties": {
		"pattern": {"type": "string", "pattern": "^(a+)+$", "default": "a"},
		"list": {"items": {"pattern": "^\\@", "type": "object", "default": {"pattern": "b"}}}}}`)})
	want = `{"properties":{"pattern":{"type":"string","default":"a"},"list":{"items":{"type":"object","default":{"pattern": "b"}}}}}`
	if err != nil || string(got) != want {
		t.Errorf("%v\n got %s\nwant %s", err, got, want)
	}
	for _, raw := range []string{"", "[]", `{"title": 5}`, `{"title": {"en": "a"}`} {
		if got, err := FormOf(&manifest.Settings{Raw: []byte(raw)}); err == nil {
			t.Errorf("%q is a form: %s", raw, got)
		}
	}
}

// The form of a fixture still parses as the form of a manifest: cleaning loses nothing of it.
func TestFormOfStaysAForm(t *testing.T) {
	form, err := FormOf(fixtureManifest(t, "full").Settings)
	if err != nil {
		t.Fatal(err)
	}
	again := manifestWith(t, installs["community"], `"settings": `+string(form))
	if len(again.Settings.Properties) != len(fixtureManifest(t, "full").Settings.Properties) || !strings.Contains(string(form), `"maxLength":1000`) {
		t.Errorf("the form is %s", form)
	}
}
