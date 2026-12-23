package keystore

import "fmt"

// securityTool is the keychain's own tool. It is a variable for the tests alone.
var securityTool = "/usr/bin/security"

// exitItemNotFound is how security exits when the keychain has no such item: the low byte of
// errSecItemNotFound.
const exitItemNotFound = 44

// systemBackend is the login keychain through security.
type systemBackend struct{}

func (systemBackend) Get(account string) (string, error) {
	out, stderr, code, err := runTool("", securityTool, "find-generic-password", "-s", service, "-a", account, "-w")
	if err != nil {
		return "", err
	}
	return out, keychainError(code, stderr)
}

// Set gives the key to security -i on its stdin: as an argument of add-generic-password every
// process of the computer would see it. The command's line has a namespace, a fingerprint and
// base64, none of which has a quote or a backslash. The exit code of -i is not that of its
// commands, so Store.set reads the key back.
func (systemBackend) Set(account, secret string) error {
	line := fmt.Sprintf("add-generic-password -U -s \"%s\" -a \"%s\" -w \"%s\"\n", service, account, secret)
	_, _, code, err := runTool(line, securityTool, "-i")
	if err != nil {
		return err
	}
	return keychainError(code, "security -i has failed")
}

func (systemBackend) Delete(account string) error {
	_, stderr, code, err := runTool("", securityTool, "delete-generic-password", "-s", service, "-a", account)
	if err != nil {
		return err
	}
	return keychainError(code, stderr)
}

func keychainError(code int, reason string) error {
	switch code {
	case 0:
		return nil
	case exitItemNotFound:
		return ErrNotFound
	}
	return fmt.Errorf("%w: %s (exit code %d)", ErrUnavailable, reason, code)
}
