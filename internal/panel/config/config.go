package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

const (
	// DefaultDataDir is where the panel and the node keep their files in the containers;
	// MIKAN_DATA_DIR moves it. The node binary shares it, which is why it lives in a
	// package that imports nothing of the panel.
	DefaultDataDir = "/data"
	// DefaultNodeSocket is the unix socket the panel reaches its own node by;
	// MIKAN_NODE_SOCKET moves it.
	DefaultNodeSocket = "/run/mikan/node.sock"
	// AddLocalNodeCommand is the installer's command that gives a panel installed alone
	// (MIKAN_LOCAL_NODE=off) a node on its server: what the panel tells the admin to run.
	AddLocalNodeCommand = "mikan local-node add"
)

type Config struct {
	DataDir    string
	Listen     string
	NodeSocket string
	LogLevel   slog.Level
	TrustProxy bool
	// TrustedProxies are the networks of the proxies in front of the panel that are not on
	// its server or its private network (MIKAN_TRUSTED_PROXIES, addresses and networks split
	// by commas): with MIKAN_TRUST_PROXY their X-Forwarded-For is believed too.
	TrustedProxies []netip.Prefix
	// Dev serves plain HTTP for UI development; only a loopback address is accepted.
	Dev bool
	// AutotuneScale shortens the automatic moves' timings (tests: 0.01); 1 in production.
	AutotuneScale float64
	// TelegramAPI is the Bot API the bot talks to; a fake one in tests.
	TelegramAPI string
	// SupportOff: MIKAN_SUPPORT_ACCESS=off turns support access off for good on this server,
	// whatever the panel's setting says.
	SupportOff bool
	// SupportBotURL is the support bot (MIKAN_SUPPORT_BOT_URL, for tests and development);
	// "" is the official one.
	SupportBotURL string
	// LocalNodeOff: MIKAN_LOCAL_NODE=off is a panel installed without a node of its own
	// (the installer's "panel only"): no node 1 is made or run, and there is no socket.
	LocalNodeOff bool
	// AddonsListen is the addon listener of protocol v3 (MIKAN_ADDONS_LISTEN, host:port): the
	// gateway of the addons' bridge, inside AddonsSubnet, or a loopback address in development
	// (spec §5.3, §6.1). "": off. AddonListeners are the addresses it takes.
	AddonsListen string
	// AddonsSubnet is the subnet of the addons' bridge (MIKAN_ADDONS_SUBNET, spec §10.1), whose
	// addresses get none of the trust a private one has (addons/v3net). The zero Prefix: none.
	AddonsSubnet netip.Prefix
	// AddonsCatalogV3 and AddonsRegistryV3 are read in place of mikan's own catalog and registry of
	// addons v3, with their own keys, by a panel run for development alone (MIKAN_DEV): what a
	// server installs hangs on the keys of the build and nothing a server's settings say.
	AddonsCatalogV3, AddonsRegistryV3 AddonsSite
}

// AddonsSite is a catalog or a registry of addons v3 of the developer's own: the address of its
// index.v3.json and the key that signs it, as the documents of addons write a key (ed25519:…).
type AddonsSite struct {
	URL, Key string
	// Publisher is the key the official addons of a catalog are signed with.
	Publisher string
}

func FromEnv() (Config, error) {
	c := Config{
		DataDir:    env("MIKAN_DATA_DIR", DefaultDataDir),
		Listen:     env("MIKAN_PANEL_LISTEN", "0.0.0.0:2053"),
		NodeSocket: env("MIKAN_NODE_SOCKET", DefaultNodeSocket),
	}
	if err := c.LogLevel.UnmarshalText([]byte(env("MIKAN_LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("MIKAN_LOG_LEVEL: %w", err)
	}
	var err error
	if c.TrustProxy, err = boolEnv("MIKAN_TRUST_PROXY"); err != nil {
		return c, err
	}
	if c.TrustedProxies, err = prefixesEnv("MIKAN_TRUSTED_PROXIES"); err != nil {
		return c, err
	}
	if c.Dev, err = boolEnv("MIKAN_DEV"); err != nil {
		return c, err
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return c, fmt.Errorf("MIKAN_PANEL_LISTEN: %w", err)
	}
	c.TelegramAPI = os.Getenv("MIKAN_TG_API")
	c.SupportBotURL = os.Getenv("MIKAN_SUPPORT_BOT_URL")
	switch v := os.Getenv("MIKAN_SUPPORT_ACCESS"); v {
	case "", "on":
	case "off":
		c.SupportOff = true
	default:
		return c, fmt.Errorf("MIKAN_SUPPORT_ACCESS: want on or off, got %q", v)
	}
	c.AutotuneScale = 1
	if v := os.Getenv("MIKAN_AUTOTUNE_SCALE"); v != "" {
		if c.AutotuneScale, err = strconv.ParseFloat(v, 64); err != nil || c.AutotuneScale <= 0 || c.AutotuneScale > 1 {
			return c, fmt.Errorf("MIKAN_AUTOTUNE_SCALE: want a number in (0, 1], got %q", v)
		}
	}
	// Any other value keeps the node: a typo must not take the VPN off the panel's server.
	c.LocalNodeOff = os.Getenv("MIKAN_LOCAL_NODE") == "off"
	// "off" runs the panel without a node (UI development on a machine without mihomo).
	if c.NodeSocket == "off" || c.LocalNodeOff {
		c.NodeSocket = ""
	}
	if c.AddonsSubnet, err = addonsSubnetEnv("MIKAN_ADDONS_SUBNET"); err != nil {
		return c, err
	}
	if c.AddonsListen, err = addonsListenEnv("MIKAN_ADDONS_LISTEN", c.AddonsSubnet); err != nil {
		return c, err
	}
	if c.Dev && !loopback(c.Listen) {
		return c, fmt.Errorf("MIKAN_DEV=1 allowed only with a loopback MIKAN_PANEL_LISTEN, got %q", c.Listen)
	}
	err = c.addonsSitesEnv()
	return c, err
}

// addonsSitesEnv reads the sites of addons v3 of a panel run for development: MIKAN_ADDONS_CATALOG_V3
// and MIKAN_ADDONS_REGISTRY_V3 with the keys in _KEY and, of the catalog, _PUBLISHER.
func (c *Config) addonsSitesEnv() error {
	for _, site := range []struct {
		name string
		to   *AddonsSite
		of   map[string]*string // the rest of the site by the ending of its variable
	}{
		{"MIKAN_ADDONS_CATALOG_V3", &c.AddonsCatalogV3, map[string]*string{"_KEY": &c.AddonsCatalogV3.Key, "_PUBLISHER": &c.AddonsCatalogV3.Publisher}},
		{"MIKAN_ADDONS_REGISTRY_V3", &c.AddonsRegistryV3, map[string]*string{"_KEY": &c.AddonsRegistryV3.Key}},
	} {
		site.to.URL = strings.TrimSpace(os.Getenv(site.name))
		for ending, value := range site.of {
			*value = strings.TrimSpace(os.Getenv(site.name + ending))
			if (*value == "") != (site.to.URL == "") {
				return fmt.Errorf("%s and %s%s are set together", site.name, site.name, ending)
			}
		}
		if site.to.URL != "" && !c.Dev {
			return fmt.Errorf("%s is allowed only with MIKAN_DEV=1", site.name)
		}
	}
	return nil
}

// AddonListeners are the addresses the addon listener takes: AddonsListen and, when that is the
// bridge's gateway, 127.0.0.1 on the same port, for the addons that run on the server itself
// (spec §5.3). nil: off.
func (c Config) AddonListeners() []netip.AddrPort {
	listen, err := netip.ParseAddrPort(c.AddonsListen)
	if err != nil {
		return nil // "", off: FromEnv keeps nothing else that does not parse
	}
	if listen.Addr().IsLoopback() {
		return []netip.AddrPort{listen}
	}
	return []netip.AddrPort{listen, netip.AddrPortFrom(netip.AddrFrom4([4]byte{127, 0, 0, 1}), listen.Port())}
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

// prefixesEnv reads networks split by commas: "203.0.113.0/24, 2001:db8::/32"; an address
// alone is the network of itself.
func prefixesEnv(key string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(os.Getenv(key), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if a, err := netip.ParseAddr(part); err == nil {
			a = a.Unmap()
			out = append(out, netip.PrefixFrom(a, a.BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not an address or a network", key, part)
		}
		out = append(out, netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked())
	}
	return out, nil
}

func boolEnv(key string) (bool, error) {
	v := os.Getenv(key)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: %w", key, err)
	}
	return b, nil
}

func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// The addons' bridge is a network of /24 to /28, as the host makes it.
const (
	addonsSubnetMinBits = 24
	addonsSubnetMaxBits = 28
)

// addonsSubnetEnv reads the subnet of the addons' bridge: one private IPv4 network of the size
// the host gives it. A wider one would take the trust of a private address from the admin's own
// networks as well: from a proxy in front of the panel, from a receiver of its webhooks.
func addonsSubnetEnv(key string) (netip.Prefix, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return netip.Prefix{}, nil
	}
	p, err := netip.ParsePrefix(v)
	if err != nil || !p.Addr().Is4() || !p.Addr().IsPrivate() || p.Bits() < addonsSubnetMinBits || p.Bits() > addonsSubnetMaxBits {
		return netip.Prefix{}, fmt.Errorf("%s: want a private IPv4 network of /%d to /%d, got %q", key, addonsSubnetMinBits, addonsSubnetMaxBits, v)
	}
	return p.Masked(), nil
}

// addonsListenEnv reads the addon listener's address: an IPv4 literal with a port, loopback or
// inside subnet, the addons' bridge. A wildcard or a public address would put the addons' API,
// and its tokens bound to the socket's address, on the internet; the gateway of a bridge whose
// subnet the panel does not know would let addons in with the trust of a private address.
func addonsListenEnv(key string, subnet netip.Prefix) (string, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return "", nil
	}
	ap, err := netip.ParseAddrPort(v)
	if err != nil || ap.Port() == 0 {
		return "", fmt.Errorf("%s: want an address and a port, got %q", key, v)
	}
	ip := ap.Addr().Unmap()
	if !ip.Is4() || !ip.IsLoopback() && !subnet.Contains(ip) {
		return "", fmt.Errorf("%s: %s is neither a loopback IPv4 address nor one inside MIKAN_ADDONS_SUBNET", key, ip)
	}
	return netip.AddrPortFrom(ip, ap.Port()).String(), nil
}
