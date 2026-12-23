package egress

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"mikan/internal/netaddr"
	"mikan/internal/panel/safefetch"
)

// ErrAddress is a connection AddrPolicy did not let through (CodeAddress). The error of a dial
// through Names or safefetch.Dialer wraps it.
var ErrAddress = errors.New("egress: a closed address")

// errHidden is an ErrAddress an addon must not learn of by trying: the address is a node's, the
// panel's or this server's (Names). That the rest is closed everybody knows.
var errHidden = fmt.Errorf("%w", ErrAddress)

var (
	sixToFour = netip.MustParsePrefix("2002::/16")
	// globalUnicast is all of IPv6 the internet has addresses in. netaddr.Global knows the
	// ranges closed by name; outside this one there are more, such as 200::/7, where the
	// overlay network of Yggdrasil puts the peers of a server that runs it.
	globalUnicast = netip.MustParsePrefix("2000::/3")
)

// plain is the address a connection to a comes to: the IPv4 one inside a mapped, NAT64 or 6to4
// one, as netaddr.Global judges it. Every address of this package is compared in this form.
func plain(a netip.Addr) netip.Addr {
	if a = netaddr.Unwrap(a); !sixToFour.Contains(a) {
		return a
	}
	b := a.As16()
	return netip.AddrFrom4([4]byte(b[2:6]))
}

// AddrPolicy judges the addresses a name of p leads to as they are dialled (Names.Dial). It lets
// an address on the internet through, and none that is this server's by l, closed by p or
// Telegram's: ErrAddress for the rest, and for every address without a policy, when nobody knows
// the nodes.
func AddrPolicy(p *Policy, l *Local) safefetch.Policy {
	return func(a netip.Addr) error {
		if p == nil {
			return closedBecause("there is no policy")
		}
		if a.Zone() != "" {
			return closedBecause("it has a zone")
		}
		a = plain(a)
		switch {
		case l.allowed(a):
			return nil
		case !global(a):
			return closedBecause("it is not on the internet")
		case p.closed.addrs[a]:
			return hiddenBecause("it is a node's or the panel's")
		case telegramAddr(a):
			return closedBecause("it is Telegram's")
		}
		return l.check(a)
	}
}

func closedBecause(why string) error { return fmt.Errorf("%w: %s", ErrAddress, why) }

func hiddenBecause(why string) error { return fmt.Errorf("%w: %s", errHidden, why) }

// global: a, in its plain form, is an address of a host on the internet and no cloud's metadata.
func global(a netip.Addr) bool {
	return netaddr.Global(a) && !netaddr.Metadata(a) && (a.Is4() || globalUnicast.Contains(a))
}

func telegramAddr(a netip.Addr) bool {
	return slices.ContainsFunc(TelegramNetworks, func(n netip.Prefix) bool { return n.Contains(a) })
}
