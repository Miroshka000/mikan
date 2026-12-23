package keystore

import (
	"crypto/ed25519"
	"fmt"
	"os"
	"strings"
)

// EnvKey holds the publisher's key in CI: a PEM of PKCS #8, as openssl genpkey writes it. It goes
// before the store of the operating system.
const EnvKey = "MIKAN_PUBLISHER_KEY"

// FromEnv says whether Open takes the key of EnvKey. An empty variable is an unset one: so CI
// gives a secret the repository does not have.
func FromEnv() bool { return strings.TrimSpace(os.Getenv(EnvKey)) != "" }

func fromEnv() (key ed25519.PrivateKey, set bool, err error) {
	if !FromEnv() {
		return nil, false, nil
	}
	key, err = ParsePEM([]byte(os.Getenv(EnvKey)))
	if err != nil {
		return nil, true, fmt.Errorf("%s: %w", EnvKey, err)
	}
	return key, true, nil
}

// Environ is os.Environ without EnvKey, for the processes the CLI starts: none of them needs the
// key.
func Environ() []string {
	env := []string{} // nil would give a process the environment as it is
	for _, entry := range os.Environ() {
		// Windows takes a name in any case of its letters.
		if name, _, _ := strings.Cut(entry, "="); !strings.EqualFold(name, EnvKey) {
			env = append(env, entry)
		}
	}
	return env
}
