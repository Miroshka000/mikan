package netfetch

import "errors"

// errSecretAddress has nothing of the address: it is a secret.
var errSecretAddress = errors.New("netfetch: not an address a request goes to")

// AddressHost is the host of an address that is a secret itself (inject.url), as Secret.Hosts has
// hosts. What it refuses Prepare refuses as well, so the form says so as the admin enters it.
func AddressHost(address string) (string, error) {
	var d draft
	if d.setURL(address) != nil || d.normalizeHost() != nil {
		return "", errSecretAddress
	}
	if _, err := d.addressParts(address); err != nil {
		return "", errSecretAddress
	}
	return d.host, nil
}
