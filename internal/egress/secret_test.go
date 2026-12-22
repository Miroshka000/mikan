package egress

import (
	"strings"
	"testing"
)

// The fewer values there are of a kind, the longer one of it has to be.
func TestSecretWeak(t *testing.T) {
	for value, want := range map[string]bool{
		"": true, "s3cr3tT": true, "s3cr3tT0": false, "ключключ": false, "ключклю": true,
		"40719385": true, strings.Repeat("7", SecretValueMinDigits-1): true, strings.Repeat("7", SecretValueMinDigits): false,
		"deadBEEF1": true, "deadBEEF12": false, "deadbeeg": false,
		"  abc   ": true, " 40719385123\t": true, " s3cr3tT0 ": false,
	} {
		if got := SecretWeak(value); got != want {
			t.Errorf("%q: %v", value, got)
		}
	}
}
