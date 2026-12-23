package manifest

import (
	"os"
	"testing"
)

// The examples in the three languages have manifests the panel would take.
func TestExamples(t *testing.T) {
	for _, dir := range []string{"addon-go/examples/holder-bot", "addon-typescript/examples/holder-bot", "addon-python/examples/holder_bot"} {
		raw, err := os.ReadFile("../../" + dir + "/mikan.addon.json")
		if err != nil {
			t.Fatal(err)
		}
		if m, err := Parse(raw); err != nil || !m.Contributes.Bot.Holder {
			t.Errorf("%s: %v", dir, err)
		}
	}
}
