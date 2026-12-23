package egress

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Closed is what is closed to every installation whatever its list says, besides Telegram: the
// panel, which an addon reaches through its own listener alone, and the nodes.
type Closed struct {
	// Panel are the panel's names, today's and the former ones: the admin panel, the
	// subscriptions, the site and the addons' domain. Local closes the addresses they lead to.
	Panel []string `json:"panel,omitempty"`
	// Nodes are the names of the nodes. Their addresses are in Addrs: the panel resolves them.
	Nodes []string `json:"nodes,omitempty"`
	// Addrs are the addresses of the nodes and the panel's public one, which a server behind a
	// NAT has on no interface.
	Addrs []string `json:"addrs,omitempty"`
}

// closedSet is Closed as it is asked.
type closedSet struct {
	lists Closed // names normalized, addresses as plain gives them
	names map[string]bool
	addrs map[netip.Addr]bool
}

func (c Closed) compile() (closedSet, error) {
	set := closedSet{names: map[string]bool{}, addrs: map[netip.Addr]bool{}}
	var err error
	if set.lists.Panel, err = set.addNames(c.Panel); err != nil {
		return closedSet{}, err
	}
	if set.lists.Nodes, err = set.addNames(c.Nodes); err != nil {
		return closedSet{}, err
	}
	for _, s := range c.Addrs {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return closedSet{}, fmt.Errorf("the closed address %q: %w", s, err)
		}
		a = plain(a)
		set.addrs[a] = true
		set.lists.Addrs = append(set.lists.Addrs, a.String())
	}
	return set, nil
}

// addNames closes the names and gives them normalized.
func (s closedSet) addNames(names []string) ([]string, error) {
	var out []string
	for _, name := range names {
		host, err := manifest.NormalizeHost(name)
		if err != nil {
			return nil, fmt.Errorf("the closed name %q: %w", name, err)
		}
		s.names[host] = true
		out = append(out, host)
	}
	return out, nil
}

// name says whether a normalized name is closed, and to whom it belongs.
func (s closedSet) name(host string) Code {
	switch {
	case telegramName(host):
		return CodeTelegram
	case s.names[host]:
		return CodePanel
	}
	return CodeOK
}

// telegramName: host is a name of Telegram or lies below one.
func telegramName(host string) bool {
	return slices.ContainsFunc(TelegramSuffixes, func(s string) bool {
		return host == s || strings.HasSuffix(host, "."+s)
	})
}
