package v3install

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Of what the admin set for another publisher's build this one gets what its form takes, but no host: the
// window he approved names none of his settings.
func TestSettingsOfAnotherPublisherOpenNoHost(t *testing.T) {
	var form manifest.Settings
	if err := json.Unmarshal([]byte(`{"type": "object", "properties": {
		"days": {"type": "integer", "maximum": 14, "title": {"en": "D"}}, "note": {"type": "string", "title": {"en": "N"}},
		"crm": {"type": "string", "format": "url", "x-mikan-egress": true, "title": {"en": "C"}},
		"help": {"type": "string", "format": "host", "x-mikan-links": true, "title": {"en": "H"}}}}`), &form); err != nil {
		t.Fatal(err)
	}
	values := map[string]any{"days": json.Number("21"), "note": "kept", "gone": "x", "crm": "https://crm.acme.dev/", "help": "help.acme.dev"}
	if got := slices.Sorted(maps.Keys(carried(&form, values))); !slices.Equal(got, []string{"note"}) {
		t.Errorf("carried %q", got)
	}
	if got := carried(nil, values); len(got) != 0 {
		t.Errorf("without a form: %q", got)
	}
}
