package addons

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"mikan/internal/netaddr"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/safefetch"
)

// The registries an unofficial addon's image may come from: public ones whose name leads to
// public addresses.

// registryLookup bounds the look-up of a registry before an install.
const registryLookup = 3 * time.Second

// CheckRegistry looks up the registry an unofficial addon's image names, right before the
// host is asked to pull it: a name that was public when the source was read may lead to this
// server, its network or a cloud's metadata service by now, and the root host would pull from
// there. Every address must be public (safefetch.PublicAddr), else ErrSourceAddress, as for a
// registry written as no public host; one that resolves to nothing is ErrSourceUnreachable.
// Docker Hub, named by no registry, is not looked up. resolve nil is the system's resolver.
func CheckRegistry(ctx context.Context, image string, resolve func(ctx context.Context, host string) ([]netip.Addr, error)) error {
	host := spec.RegistryHost(image)
	switch {
	case host == "":
		return nil
	case !netaddr.PublicHost(host):
		return fmt.Errorf("%w: registry %s", ErrSourceAddress, host)
	}
	addrs, err := lookupRegistry(ctx, host, resolve)
	if err != nil {
		return err
	}
	for _, a := range addrs {
		if !safefetch.PublicAddr(a) {
			return fmt.Errorf("%w: registry %s leads to %s", ErrSourceAddress, host, a)
		}
	}
	return nil
}

// lookupRegistry is where host leads: itself when it is an address, else what resolve says,
// at least one address.
func lookupRegistry(ctx context.Context, host string, resolve func(ctx context.Context, host string) ([]netip.Addr, error)) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{a}, nil
	}
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, registryLookup)
	defer cancel()
	addrs, err := resolve(ctx, host)
	if err == nil && len(addrs) == 0 {
		err = errors.New("no address")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: registry %s: %v", ErrSourceUnreachable, host, err)
	}
	return addrs, nil
}
