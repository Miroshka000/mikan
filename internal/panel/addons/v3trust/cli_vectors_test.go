package v3trust_test

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Miroshka000/mikan/sdk/addon-go/addontrust"

	"mikan/internal/panel/addons/v3trust"
	"mikan/internal/panel/addons/v3trust/v3trusttest"
)

// The panel follows the rotations mikan-addon rotate has made (sdk/addon-go/internal/cli), from
// each key to the current one.
func TestVerifyRotationOfTheCLI(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "addons-v3", "rotate-cli.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		NS        string
		Keys      []string
		Rotations []v3trusttest.Doc
	}
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	keys, fps := make([]ed25519.PublicKey, len(v.Keys)), make([]string, len(v.Keys))
	for i, text := range v.Keys {
		if keys[i], err = addontrust.ParsePublisherKey(text); err != nil {
			t.Fatal(err)
		}
		fps[i] = addontrust.Fingerprint(keys[i])
	}
	last := v.Keys[len(v.Keys)-1]
	r := edited(v3trusttest.Registry(now), "publisher_doc", v.NS, func(doc v3trusttest.Doc) {
		doc["key"], doc["rotations"] = last, v.Rotations
	})
	r = edited(r, "addon_doc", v3trusttest.Referrals, func(doc v3trusttest.Doc) {
		doc["publisher"].(v3trusttest.Doc)["key"] = last
	})
	x := r.Index(t, now)
	for i, key := range keys {
		got, err := v3trust.VerifyRotation(x.Docs[v3trusttest.Referrals], v3trust.Installed{FP: fps[i], Key: key}, now, x)
		if err != nil || !slices.Equal(got, fps[i:]) {
			t.Errorf("from key %d: %v, %v, want %v", i, got, err, fps[i:])
		}
	}
}
