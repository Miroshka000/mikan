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

// A value of the query is cut out on its own and has to be as long as a secret of its kind. A shorter
// number passes next to a key alone, which no word of the address is; a number in the path passes.
func TestAddressWeak(t *testing.T) {
	for address, want := range map[string]bool{
		"https://sms.example.com/send.php?login=shop&psw=40719385": true, "https://a.example.com/x?%34071%39385": true,
		"https://a.example.com/x?k=deadBEEF1": true, "https://a.example.com/x?k=s3cr3tT0&u=42#40719385": false,
		"https://hooks.example.com/hooks/catch/12345678/bq3vw5c/": false,
		"https://gw.example.com/open?pin=4071":                    true, "https://gw.example.com/open?login=shop&pin=4071": true,
		"https://gw.example.com/send.php?4071": true, "https://gw.example.com/webhooks?pin=%34%30bE": true, "https://gw.example.com?pin=4071": true,
		"https://a.example.com/hook/s3cr3tT0ken?u=42": false, "https://a.example.com/hook/abcdefghijklmnopqrst?u=42": false, "https://a.example.com/x?u=42&k=s3cr3tT0": false,
		"https://a.example.com/x?wait=true&k=&": false, "https://a.example.com/x?k=x7Yb2Qa": false,
	} {
		if got := AddressWeak(address); got != want {
			t.Errorf("%s: %v", address, got)
		}
	}
}
