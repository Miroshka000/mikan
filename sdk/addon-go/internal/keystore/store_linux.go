package keystore

import "fmt"

// secretTool is the client of Secret Service from libsecret. It is a variable for the tests alone.
var secretTool = "secret-tool"

// systemBackend is Secret Service (GNOME Keyring, KWallet) through secret-tool.
type systemBackend struct{}

func (systemBackend) Get(account string) (string, error) {
	out, stderr, code, err := runTool("", secretTool, "lookup", "service", service, "account", account)
	switch {
	case err != nil:
		return "", err
	case code != 0 && stderr == "", code == 0 && out == "":
		// A key there is none of is no failure to secret-tool: it exits with 1 and says nothing.
		return "", ErrNotFound
	case code != 0:
		return "", fmt.Errorf("%w: %s", ErrUnavailable, stderr)
	}
	return out, nil
}

func (systemBackend) Set(account, secret string) error {
	_, _, code, err := runTool(secret, secretTool, "store", "--label=mikan-addon: "+account, "service", service, "account", account)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("%w: secret-tool store has failed with exit code %d", ErrUnavailable, code)
	}
	return nil
}

func (systemBackend) Delete(account string) error {
	_, stderr, code, err := runTool("", secretTool, "clear", "service", service, "account", account)
	switch {
	case err != nil:
		return err
	case code != 0 && stderr != "":
		return fmt.Errorf("%w: %s", ErrUnavailable, stderr)
	}
	return nil
}
