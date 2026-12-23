package v3auth

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

// tokenVectors are tokens of given secrets as the host makes them, with the sha256 its state has of
// each. The host's own tests (installer/src/addon/v3/creds/token.rs) run the same file.
const tokenVectors = "../../../../testdata/addons-v3/host/tokens.json"

// The panel takes each token the host makes for what it is and for nothing else, and looks it up by
// the hash the host has written. With another form or another hash on either side no addon would get
// in.
func TestTokenVectors(t *testing.T) {
	raw, err := os.ReadFile(tokenVectors)
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Tokens []struct {
			Name   string `json:"name"`
			Kind   string `json:"kind"`
			Secret string `json:"secret"`
			Token  string `json:"token"`
			SHA256 string `json:"sha256"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]struct {
		prefix string
		hash   func(token string) (string, bool)
		seen   int
	}{
		"bootstrap": {prefix: BootstrapPrefix, hash: func(token string) (string, bool) { return credentialHash(token, BootstrapPrefix) }},
		"bot_token": {prefix: "0" + BotTokenMarker, hash: botTokenHash},
	}
	for _, c := range vectors.Tokens {
		kind, ok := kinds[c.Kind]
		if !ok {
			t.Fatalf("%s: no kind %q", c.Name, c.Kind)
		}
		kind.seen++
		kinds[c.Kind] = kind
		secret, err := hex.DecodeString(c.Secret)
		if err != nil || len(secret) != tokenBytes {
			t.Fatalf("%s: a secret of %d bytes, %v", c.Name, len(secret), err)
		}
		if want := kind.prefix + base64.RawURLEncoding.EncodeToString(secret); c.Token != want {
			t.Errorf("%s of %q: %q, want %q", c.Kind, c.Name, c.Token, want)
		}
		for name, other := range kinds {
			hash, ok := other.hash(c.Token)
			if ok != (name == c.Kind) || ok && hash != c.SHA256 {
				t.Errorf("%s of %q read as a %s: %t, hash %q, want %q", c.Kind, c.Name, name, ok, hash, c.SHA256)
			}
		}
	}
	for name, kind := range kinds {
		if kind.seen == 0 {
			t.Errorf("no vector of a %s", name)
		}
	}
}
