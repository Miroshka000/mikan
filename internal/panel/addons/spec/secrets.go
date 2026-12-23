package spec

import (
	"encoding/json"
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

// SecretTerms are what a manifest has the panel do with a secret: where it goes, how, and whether the
// addon sees it. They are kept with the value, in a form SecretKeeps reads, as those the admin entered
// it for or agreed to since.
func SecretTerms(s manifest.Secret) (string, error) {
	terms, err := termsOf(s)
	if err != nil {
		return "", err
	}
	text, err := json.Marshal(terms)
	return string(text), err
}

// SecretKeeps says whether a value kept with terms is one for s: s does nothing with it the admin was not
// asked about (GrantDiff). A version that takes a secret back after one without it shows it as a new one,
// so its window tells nothing of a value there already, and wider terms get none.
func SecretKeeps(terms string, s manifest.Secret) (bool, error) {
	var kept secretTerms
	if err := json.Unmarshal([]byte(terms), &kept); err != nil {
		return false, err
	}
	asked, err := termsOf(s)
	if err != nil {
		return false, err
	}
	var d GrantDiff
	d.secrets([]Secret{Secret(kept)}, []Secret{Secret(asked)})
	return !d.Widens(), nil
}

// secretTerms are a Secret as it is kept, without a name.
type secretTerms struct {
	Name         string   `json:"-"`
	Hosts        []string `json:"hosts,omitempty"`
	HostSettings []string `json:"host_settings,omitempty"`
	Inject       string   `json:"inject,omitempty"`
	Delivery     string   `json:"delivery"`
}

func termsOf(s manifest.Secret) (secretTerms, error) {
	terms := secretTerms{Delivery: Secret{Delivery: s.Delivery}.delivery()}
	for _, h := range s.Hosts {
		if h.Setting != "" {
			terms.HostSettings = append(terms.HostSettings, h.Setting)
			continue
		}
		host, err := manifest.NormalizeHost(h.Const)
		if err != nil {
			return secretTerms{}, err
		}
		terms.Hosts = append(terms.Hosts, host)
	}
	if s.Inject == nil {
		return terms, nil
	}
	inject, err := json.Marshal(s.Inject)
	terms.Inject = string(inject)
	return terms, err
}
