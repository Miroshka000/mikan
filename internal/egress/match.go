package egress

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// Rule is a host of an installation's list with the ports open at it.
type Rule struct {
	// Host is a name or a mask, MaskPrefix and the base: which addons may have masks is judged
	// at the consent, not here.
	Host string `json:"host"`
	// Ports are the ports; none is DefaultPort alone.
	Ports []int `json:"ports,omitempty"`
}

// normalize gives the rule in the form covers compares: the host as NormalizeHost writes it, the
// ports named.
func (r Rule) normalize() (Rule, error) {
	base, mask := strings.CutPrefix(r.Host, MaskPrefix)
	host, err := manifest.NormalizeHost(base)
	if err != nil {
		return Rule{}, fmt.Errorf("the host %q of a rule: %w", r.Host, err)
	}
	if mask {
		host = MaskPrefix + host
	}
	if len(r.Ports) == 0 {
		return Rule{Host: host, Ports: []int{DefaultPort}}, nil
	}
	for _, p := range r.Ports {
		if p < 1 || p > 65535 {
			return Rule{}, fmt.Errorf("the port %d of %s", p, host)
		}
	}
	return Rule{Host: host, Ports: slices.Clone(r.Ports)}, nil
}

// covers says whether the rule has host, a normalized name: a mask stands for the names of
// exactly MaskLabels labels more than its base.
func (r Rule) covers(host string) bool {
	base, mask := strings.CutPrefix(r.Host, MaskPrefix)
	if !mask {
		return r.Host == host
	}
	for range MaskLabels {
		_, rest, ok := strings.Cut(host, ".")
		if !ok {
			return false
		}
		host = rest
	}
	return host == base
}

// match looks for the rule that lets host and port through. The code is CodeOK, CodePort when
// the list has the host with other ports, CodeHost when it does not have it. mask is the mask
// that let it through, "" when an exact rule did.
func match(rules []Rule, host string, port int) (mask string, code Code) {
	code = CodeHost
	for _, r := range rules {
		if !r.covers(host) {
			continue
		}
		switch {
		case !slices.Contains(r.Ports, port):
			if code == CodeHost {
				code = CodePort
			}
		case r.Host == host:
			return "", CodeOK
		default:
			mask, code = r.Host, CodeOK
		}
	}
	return mask, code
}
