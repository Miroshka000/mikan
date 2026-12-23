package v3host_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3host"
)

// A record is told of whole and fit to be shown, or not at all: the developer mode goes by it, and by it
// the admin sees what the image is made of.
func TestReaderTellsOfSoundBuilds(t *testing.T) {
	h := newHostFiles(t)
	state := exampleState(t)
	id := func(hex string) string { return "sha256:" + strings.Repeat(hex, 32) }
	record := func(change map[string]any) map[string]any {
		b := map[string]any{"ref": "local/crm", "context_sha256": strings.Repeat("ab", 32), "from": []string{"FROM scratch"}, "built_at": 1797920000000}
		for key, value := range change {
			b[key] = value
		}
		return b
	}
	many := slices.Repeat([]string{"FROM scratch"}, v3host.LocalBuildLinesMax+1)
	builds := map[string]any{
		id("01"): record(map[string]any{"built_at": 1797920000001}),
		id("02"): record(map[string]any{"from": []string{"FROM a\u202eb\u0007 <b>x</b>"}, "external": []string{"ADD https://acme.dev/x /x"}}),
		id("11"): record(map[string]any{"from": []string{}}),
		id("12"): record(map[string]any{"from": many}),
		id("13"): record(map[string]any{"external": many}),
		id("14"): record(map[string]any{"external": []string{"\u202e"}}),
		id("15"): record(map[string]any{"from": []string{"FROM " + strings.Repeat("a", v3host.LocalBuildLineMaxBytes)}}),
		id("16"): record(map[string]any{"context_sha256": "abc"}),
		id("17"): record(map[string]any{"ref": ""}),
		id("18"): "a record",
		"latest": record(nil),
	}
	state["builds"] = builds
	h.writeJSON(v3host.StateFile, state)
	h.refresh()

	got := h.reader.Builds()
	if len(got) != 2 || got[0].ImageID != id("01") || got[1].ImageID != id("02") {
		t.Fatalf("builds %+v, want the two sound ones, the newest first", got)
	}
	if from := got[1].From; !slices.Equal(from, []string{"FROM ab <b>x</b>"}) || len(got[1].External) != 1 {
		t.Errorf("the lines %q and %q", from, got[1].External)
	}
	for imageID := range builds {
		if _, ok := h.reader.Build(imageID); ok != (imageID == id("01") || imageID == id("02")) {
			t.Errorf("%s on record: %t", imageID, ok)
		}
	}
	delete(state, "builds")
	h.writeJSON(v3host.StateFile, state)
	h.refresh()
	if _, ok := h.reader.Build(id("01")); ok || len(h.reader.Builds()) != 0 {
		t.Error("a build is there with no record of it")
	}
}

// The manifest of a build is read by the ID of its image and nothing else.
func TestReaderReadsBuiltManifests(t *testing.T) {
	h := newHostFiles(t)
	file := func(hex string) string { return v3host.BuiltDir + "/" + strings.Repeat(hex, 32) + v3host.BuiltExt }
	const text = `{"manifest": 3}`
	h.write(file("01"), []byte(text))
	h.write(file("02"), []byte(strings.Repeat(" ", v3host.BuiltMaxBytes+1)))
	h.write(file("03"), []byte("\xff"))
	h.write(v3host.BuiltDir+"/x"+v3host.BuiltExt, []byte(text))
	for imageID, want := range map[string]string{"sha256:" + strings.Repeat("01", 32): text, "sha256:" + strings.Repeat("02", 32): "",
		"sha256:" + strings.Repeat("03", 32): "", "sha256:" + strings.Repeat("04", 32): "", "sha256:x": "", "sha256:../state": ""} {
		if got, err := h.reader.BuiltManifest(imageID); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q, %v", imageID, got, err)
		}
	}
}

// addons/spec tells the images built here by the prefix of host.yaml.
func TestNamedHostBuiltGoesByThePrefix(t *testing.T) {
	for image, want := range map[string]bool{v3host.LocalImagePrefix + "crm": true, "ghcr.io/" + v3host.LocalImagePrefix + "crm": false} {
		if got := spec.NamedHostBuilt(manifest.Runtime{Type: manifest.RuntimeContainer, Image: image}); got != want {
			t.Errorf("%s: %t, want %t", image, got, want)
		}
	}
}
