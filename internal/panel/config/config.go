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
	// bridge gateway or a loopback address, never a public one (spec §5.3, §6.1). "": off.
	AddonsListen string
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
	if c.AddonsListen, err = addonsListenEnv("MIKAN_ADDONS_LISTEN"); err != nil {
		return c, err
	}
	if c.Dev && !loopback(c.Listen) {
		return c, fmt.Errorf("MIKAN_DEV=1 allowed only with a loopback MIKAN_PANEL_LISTEN, got %q", c.Listen)
	}
	return c, nil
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

// addonsListenEnv reads the addon listener's address: an IP literal with a port on a
// loopback or private network. A wildcard or a public address would put the addons' API, and
// its tokens bound to the socket's address, on the internet.
func addonsListenEnv(key string) (string, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return "", nil
	}
	ap, err := netip.ParseAddrPort(v)
	if err != nil {
		return "", fmt.Errorf("%s: want an address and a port, got %q", key, v)
	}
	if ip := ap.Addr().Unmap(); !ip.IsLoopback() && !ip.IsPrivate() {
		return "", fmt.Errorf("%s: %s is no loopback or private address", key, ip)
	}
	return ap.String(), nil
}
