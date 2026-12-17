package api

import (
	"testing"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/secure"
)

// A key the panel mints has the shape credscan refuses by itself (§10.5): the format lives
// here, the scanner keeps its own copy of it.
func TestMintedAPIKeyHasCredscansShape(t *testing.T) {
	key := apiKeyPrefix + secure.Token(apiKeyLen)
	if f := credscan.Scan(key, credscan.PanelSecrets{}); f == nil || f.Kind != credscan.KindAPIKey {
		t.Fatalf("finding %+v, want %s", f, credscan.KindAPIKey)
	}
}
