package v3host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3host"
)

// examples are files as their writers write them; the host reads and writes the same ones into
// the types of installer/src/addon/gen.rs.
const examples = "../../../../testdata/addons-v3/host"

// Each example reads strictly into its type, with no field left over, and comes back the same: a
// field of another name or an optional one that is always written would show here. The entries of
// a file of the host are read one by one, as the panel reads them.
func TestExamplesReadAndWrite(t *testing.T) {
	var (
		want      v3host.Want
		stop      v3host.StopRequest
		stops     v3host.Stops
		handshake v3host.Handshake
		health    v3host.Health
	)
	for name, form := range map[string]struct {
		into any
		max  int
	}{
		"want.json":      {&want, v3host.WantMaxBytes},
		"stop.json":      {&stop, v3host.StopMaxBytes},
		"stops.json":     {&stops, v3host.StopsMaxBytes},
		"handshake.json": {&handshake, v3host.HandshakeMaxBytes},
		"health.json":    {&health, v3host.HealthMaxBytes},
	} {
		raw := example(t, name)
		if err := addontrust.DecodeStrict(raw, form.max, form.into); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		sameJSON(t, name, form.into, raw)
	}
	for name, format := range map[string]int{"want": want.Format, "stop": stop.Format, "stops": stops.Format, "handshake": handshake.Format, "health": health.Format} {
		if format != v3host.FileFormat {
			t.Errorf("%s.json: format %d, want %d", name, format, v3host.FileFormat)
		}
	}
	if marks := entries[v3host.Stop](t, "stops.json", stops.Stops); marks["own-bot"].By != v3host.StoppedByCLI {
		t.Errorf("stops.json own-bot: %+v", marks["own-bot"])
	}
	if checked := entries[v3host.HealthInstall](t, "health.json", health.Installs); checked["crm"].Restarts10m != v3host.CrashloopRestarts {
		t.Errorf("health.json crm: %+v", checked["crm"])
	}
}

// The panel's kinds of a source are the file's: want.json shows an installation of each, and the
// host refuses an entry of any other.
func TestSourceKindsOfWant(t *testing.T) {
	var want v3host.Want
	if err := addontrust.DecodeStrict(example(t, "want.json"), v3host.WantMaxBytes, &want); err != nil {
		t.Fatal(err)
	}
	shown := map[v3auth.SourceKind]bool{}
	for _, in := range want.Installs {
		shown[in.SourceKind] = true
	}
	for _, kind := range []v3auth.SourceKind{v3auth.SourceCatalog, v3auth.SourceRegistry, v3auth.SourceThirdParty, v3auth.SourceLocal} {
		if !shown[kind] {
			t.Errorf("want.json: no installation from %s", kind)
		}
	}
}

// The state has the keys of protocols 1 and 2 beside those of v3, so it is read key by key; each
// of the v3 keys comes back as it was.
func TestStateExampleReadsAndWrites(t *testing.T) {
	raw := example(t, "state.json")
	var keys map[string]json.RawMessage
	if err := addontrust.DecodeStrict(raw, v3host.StateMaxBytes, &keys); err != nil {
		t.Fatal(err)
	}
	var state v3host.StateV3
	v3 := map[string]any{"installs": &state.Installs, "host_features": &state.HostFeatures, "bridge": &state.Bridge, "want_gen": &state.WantGen, "builds": &state.Builds}
	for key, into := range v3 {
		if err := addontrust.DecodeStrict(keys[key], v3host.StateMaxBytes, into); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	for key := range keys {
		if _, ok := v3[key]; !ok && key != "adapters" && key != "request" && key != "host_version" {
			t.Errorf("state.json has %s, no key of any protocol", key)
		}
	}
	written, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]json.RawMessage
	if err := json.Unmarshal(written, &back); err != nil {
		t.Fatal(err)
	}
	if len(back) != len(v3) {
		t.Fatalf("%d keys written, want %d", len(back), len(v3))
	}
	for key, value := range back {
		sameJSON(t, "state.json "+key, value, keys[key])
	}
	entries[v3host.LocalBuild](t, "state.json", state.Builds)
	installs := entries[v3host.StateInstall](t, "state.json", state.Installs)
	external := installs["own-bot"]
	if external.Addr != v3host.ExternalAddr || external.Digest != v3host.ExternalDigestPrefix+external.ManifestSHA256 {
		t.Errorf("the external installation has addr %s and digest %s", external.Addr, external.Digest)
	}
	// Refused before it got an address: nothing that goes with one, but the outcome.
	if refused := installs["exporter"]; refused.Addr != "" || refused.Epoch != 0 || refused.Last == nil || refused.Last.Code != v3host.CodeWantInvalid {
		t.Errorf("the refused installation is %+v", refused)
	}
}

// entries reads each entry of a file of the host strictly into T and holds what T writes to it.
func entries[T any](t *testing.T, name string, raw map[string]json.RawMessage) map[string]T {
	t.Helper()
	if len(raw) == 0 {
		t.Fatalf("%s: no entries", name)
	}
	out := make(map[string]T, len(raw))
	for iid, entry := range raw {
		var v T
		if err := addontrust.DecodeStrict(entry, v3host.StateMaxBytes, &v); err != nil {
			t.Errorf("%s %s: %v", name, iid, err)
			continue
		}
		sameJSON(t, name+" "+iid, v, entry)
		out[iid] = v
	}
	return out
}

func example(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(examples, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// sameJSON says whether v writes the JSON want, whatever the order of the keys and the spaces.
func sameJSON(t *testing.T, name string, v any, want []byte) {
	t.Helper()
	got, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var a, b any
	if err := json.Unmarshal(got, &a); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if err := json.Unmarshal(want, &b); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("%s comes back as\n%s", name, got)
	}
}
