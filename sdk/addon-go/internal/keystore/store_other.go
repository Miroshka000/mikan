//go:build !darwin && !linux && !windows

package keystore

// systemBackend is none: the CLI knows no key store of this operating system.
type systemBackend struct{}

func (systemBackend) Get(string) (string, error) { return "", ErrUnavailable }
func (systemBackend) Set(string, string) error   { return ErrUnavailable }
func (systemBackend) Delete(string) error        { return ErrUnavailable }
