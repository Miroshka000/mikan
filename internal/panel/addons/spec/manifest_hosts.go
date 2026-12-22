package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"
)

// errTelegramHost: with the bot's own token and a way out an addon would pass by the panel's
// proxy of the Bot API and its rules (§10.4).
var errTelegramHost = errors.New("the names of Telegram are closed: the holder of the bot goes through the panel's proxy of the Bot API")

// formPointer comes before the name of a field of the form itself in its pointer in a manifest.
const formPointer = "/settings/properties/"

// hostNames reads the hosts of a list at the pointer.
func hostNames(at string, hosts []string, read func(string) (string, error)) ([]string, *InstallError) {
	var out []string
	for i, h := range hosts {
		name, err := read(h)
		if err != nil {
			return nil, invalid(fmt.Sprintf("%s/%d", at, i), "%v", err)
		}
		out = append(out, name)
	}
	return out, nil
}

// ReachableHost reads the name of a host an addon's requests go to, of its manifest or its settings.
func ReachableHost(s string) (string, error) {
	name, err := manifest.NormalizeHost(s)
	if err != nil {
		return "", err
	}
	if slices.ContainsFunc(TelegramSuffixes, func(t string) bool { return name == t || strings.HasSuffix(name, "."+t) }) {
		return "", errTelegramHost
	}
	return name, nil
}

// egress takes the hosts the addon goes to (§10.4): the manifest's and those of the settings.
func (c *manifestCheck) egress() *InstallError {
	if most, ok := EgressHostsMax[c.env.Tier]; ok && len(c.m.Egress) > most {
		return invalid("/egress", "the tier %s has at most %d hosts of egress", c.env.Tier, most)
	}
	for i, r := range c.m.Egress {
		host, err := egressHost(r.Host, c.env.Tier)
		if err != nil {
			return invalid(fmt.Sprintf("/egress/%d/host", i), "%v", err)
		}
		if e := openPorts(fmt.Sprintf("/egress/%d/ports", i), r.Ports); e != nil {
			return e
		}
		c.asked.Egress = append(c.asked.Egress, EgressRule{Host: host, Ports: slices.Clone(r.Ports)})
	}
	return c.settingsHosts()
}

// openPorts refuses a port of the list at the pointer that is closed on every host.
func openPorts(at string, ports []int) *InstallError {
	for i, port := range ports {
		if slices.Contains(EgressClosedPorts, port) {
			return invalid(fmt.Sprintf("%s/%d", at, i), "the port %d is closed: what listens there reads plain text, and an addon speaks TLS from the first byte", port)
		}
	}
	return nil
}

// settingsHosts takes the extensions of the settings fields that add a host the admin enters
// (§3.3), with the ports of those that add one to egress. Each field goes by its own place in the
// form: what a version opens of one is no less new for what the fields beside it open already.
func (c *manifestCheck) settingsHosts() *InstallError {
	ports := map[string][]int{}
	for at, f := range c.m.Settings.All() { // goes by the fields of the form in order
		field := strings.TrimPrefix(at, formPointer)
		if f.Egress {
			if e := openPorts(at+"/x-mikan-egress-ports", f.EgressPorts); e != nil {
				return e
			}
			ports[field] = slices.Sorted(slices.Values(f.EgressPorts))
		}
		if f.Links {
			c.asked.SettingsLinks = append(c.asked.SettingsLinks, field)
		}
	}
	if len(ports) > 0 {
		c.asked.SettingsPorts = ports
		c.asked.SettingsExtensions = append(c.asked.SettingsExtensions, ExtensionEgress)
	}
	if len(c.asked.SettingsLinks) > 0 {
		c.asked.SettingsExtensions = append(c.asked.SettingsExtensions, ExtensionLinks)
	}
	return nil
}

// egressHost reads a host of egress, for some tiers with a mask, which stands for one label over
// its base. A mask over a public suffix would open the sites of strangers.
func egressHost(s string, tier Tier) (string, error) {
	base, masked := strings.CutPrefix(s, EgressMaskPrefix)
	name, err := ReachableHost(base)
	if err != nil || !masked {
		return name, err
	}
	if !slices.Contains(EgressMaskTiers, tier) {
		return "", fmt.Errorf("a mask is for official and verified addons, the tier %s names each host", tier)
	}
	if suffix, _ := publicsuffix.PublicSuffix(name); suffix == name {
		return "", fmt.Errorf("%s is a public suffix: a mask over it opens the sites of others", name)
	}
	return EgressMaskPrefix + name, nil
}

// inEgress says whether the addon goes to the host by a rule of egress or, being a payment
// adapter, by its api_hosts.
func (c *manifestCheck) inEgress(host string) bool {
	_, base, _ := strings.Cut(host, ".")
	return slices.Contains(c.asked.Payment.API, host) || slices.ContainsFunc(c.asked.Egress, func(r EgressRule) bool {
		return r.Host == host || r.Host == EgressMaskPrefix+base
	})
}

// secrets takes the secrets of the manifest (§9.3).
func (c *manifestCheck) secrets() *InstallError {
	for _, name := range slices.Sorted(maps.Keys(c.m.Secrets)) {
		s := c.m.Secrets[name]
		asked, e := c.askedSecret("/secrets/"+name, s)
		if e != nil {
			return e
		}
		if s.OAuth2 != nil {
			// The panel logs in and keeps the tokens from phase 2 on: until then nobody can enter it.
			c.closed = append(c.closed, Inactive{Point: "secrets." + name, Reason: InactivePhase})
			continue
		}
		asked.Name = name
		c.asked.Secrets = append(c.asked.Secrets, asked)
	}
	return nil
}

// askedSecret reads the secret at the pointer: its hosts are hosts of egress, and one the addon
// has by reference says both where it goes and where in the request it stands, or neither, when
// the panel only checks signatures with it.
func (c *manifestCheck) askedSecret(at string, s manifest.Secret) (Secret, *InstallError) {
	out := Secret{Delivery: s.Delivery}
	for i, v := range s.Hosts {
		if v.Setting != "" {
			out.HostSettings = append(out.HostSettings, v.Setting)
			continue
		}
		host, err := c.secretHost(v.Const)
		if err != nil {
			return out, invalid(fmt.Sprintf("%s/hosts/%d", at, i), "%v", err)
		}
		out.Hosts = append(out.Hosts, host)
	}
	byRef := out.delivery() == DeliveryRef
	if s.Inject == nil {
		if byRef && out.hasHosts() {
			return out, invalid(at+"/inject", "a secret that goes to hosts says where in the request it stands")
		}
		return out, nil
	}
	if !out.hasHosts() && (byRef || s.Inject.URL) {
		return out, invalid(at+"/hosts", "a secret that stands in a request says which hosts it goes to")
	}
	if e := checkInject(at+"/inject", s.Inject); e != nil {
		return out, e
	}
	inject, err := json.Marshal(s.Inject)
	if err != nil {
		return out, invalid(at+"/inject", "%v", err)
	}
	out.Inject = string(inject)
	return out, nil
}

// secretHost reads a host a secret goes to.
func (c *manifestCheck) secretHost(s string) (string, error) {
	host, err := ReachableHost(s)
	switch {
	case err != nil:
		return "", err
	case slices.ContainsFunc(c.env.PanelHosts, func(own string) bool {
		name, err := manifest.NormalizeHost(own)
		return err == nil && name == host
	}):
		return "", fmt.Errorf("%s is the panel's own name, no secret goes there", host)
	case !c.inEgress(host):
		return "", fmt.Errorf("%s is not in egress", host)
	}
	return host, nil
}

// checkInject checks what the schema lets through of the place of a secret at the pointer: the
// headers the panel sets itself, and characters that end or hide a part of the request.
func checkInject(at string, in *manifest.Inject) *InstallError {
	header := strings.ToLower(in.Header)
	if slices.Contains(DeniedInjectHeaders, header) ||
		slices.ContainsFunc(DeniedInjectHeaderPrefixes, func(p string) bool { return strings.HasPrefix(header, p) }) {
		return invalid(at+"/header", "the panel sets %s itself", in.Header)
	}
	if strings.ContainsFunc(in.Format, hidden) {
		return invalid(at+"/format", "a control or invisible character")
	}
	if in.Basic != nil && (strings.Contains(in.Basic.User.Const, ":") || strings.ContainsFunc(in.Basic.User.Const, hidden)) {
		return invalid(at+"/basic/user", "a user name has no colon and no control characters")
	}
	return nil
}
