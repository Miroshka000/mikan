package v3host_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3host"
)

// examples are files as their writers write them; the host reads and writes the same ones into
// the types of installer/src/addon/gen.rs.
const examples = "../../../../testdata/addons-v3/host"

// Each example reads strictly into its type, with no field left over, and comes back the same:
// a field of another name or an optional one that is always written would show here.
func TestExamplesReadAndWrite(t *testing.T) {
	for name, form := range map[string]struct {
		into any
		max  int
	}{
		"want.json":      {&v3host.Want{}, v3host.WantMaxBytes},
		"stop.json":      {&v3host.StopRequest{}, v3host.StopMaxBytes},
		"stops.json":     {&v3host.Stops{}, v3host.StopsMaxBytes},
		"handshake.json": {&v3host.Handshake{}, v3host.HandshakeMaxBytes},
		"health.json":    {&v3host.Health{}, v3host.HealthMaxBytes},
	} {
		raw := example(t, name)
		if err := addontrust.DecodeStrict(raw, form.max, form.into); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		sameJSON(t, name, form.into, raw)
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
	v3 := map[string]any{"installs": &state.Installs, "host_features": &state.HostFeatures, "bridge": &state.Bridge, "want_gen": &state.WantGen}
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
	external := state.Installs["own-bot"]
	if external.Addr != v3host.ExternalAddr || external.Digest != v3host.ExternalDigestPrefix+external.ManifestSHA256 {
		t.Errorf("the external installation has addr %s and digest %s", external.Addr, external.Digest)
	}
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
