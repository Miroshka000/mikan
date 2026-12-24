//go:build linux && addonssdk

package driver

import (
	"strings"
	"testing"

	"mikan/test/addons-net/panelapi"
)

// The example as somebody else publishes it: prepare.sh has signed its manifest with mikan-addon. The panel
// takes it by that signature alone, shows whose key it is, and the program with the same manifest works.
func TestSignedAddon(t *testing.T) {
	manifest, sig := fileOf(t, "signed/mikan.addon.json"), fileOf(t, "signed/mikan.addon.json.sig")
	for what, a := range map[string]panelapi.Approval{
		"no signature":             {Manifest: manifest},
		"a manifest changed since": {Manifest: strings.Replace(manifest, "0.1.0", "0.1.1", 1), Sig: sig},
	} {
		if _, err := here.panel.Approve(t.Context(), a); !panelapi.IsRefusal(err, "manifest_signature") {
			t.Errorf("%s: %v", what, err)
		}
	}
	iid := approve(t, panelapi.Approval{Manifest: manifest, Sig: sig, TakeHolder: true})
	if c := cardOf(t, iid); c.PublisherFP == "" || !strings.Contains(fileOf(t, "publisher.txt"), c.PublisherFP) {
		t.Errorf("the card has the key %q, which is not the one mikan-addon has shown", c.PublisherFP)
	}
	begin(t, credentials(t, iid), "signed", "./holder-bot")
	awaitRunning(t, iid)
	linked(t)
}
