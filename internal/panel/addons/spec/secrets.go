package spec

import (
	"maps"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// UsableSecrets are the secrets of a manifest that work, by name. One that waits for its phase
// (secretWaits) stands in no grant and the admin was not asked about it, so nothing outside this
// package takes it for declared: he cannot enter it, no request has it, and what he entered under its
// name for a version before is swept away. Whoever needs the secrets of a manifest asks here and not
// Manifest.Secrets.
func UsableSecrets(m *manifest.Manifest) map[string]manifest.Secret {
	usable := maps.Clone(m.Secrets)
	maps.DeleteFunc(usable, func(_ string, s manifest.Secret) bool { return secretWaits(s) })
	return usable
}

// secretWaits: the panel logs in by OAuth 2 and keeps the tokens from phase 2 on.
func secretWaits(s manifest.Secret) bool { return s.OAuth2 != nil }
