package main

import (
	"fmt"
	"os"
	"strings"
)

// Defaults follow the addons-v3/runtime docs: the host mounts both files read-only for the addon UID.
// For a process of the admin (`mikan addon credentials <iid> --owner <uid>`) the
// files live elsewhere, hence the overrides.
const (
	defaultBootstrapFile = "/run/mikan/bootstrap"
	defaultBotTokenFile  = "/run/mikan/bot_token"
	dryRunAPIBase        = "http://<gateway>:<port>"
)

type config struct {
	apiBase       string // addons listener on the bridge gateway (MIKAN_API, the addons-v3/runtime docs)
	botAPIBase    string // Bot API proxy (MIKAN_BOT_API); the docs keep it apart from MIKAN_API
	bootstrapFile string
	botTokenFile  string
	egressProxy   string // HTTPS_PROXY set by the host (the addons-v3/proxy docs); shown in the plan only
}

func loadConfig() config {
	return config{
		apiBase:       normalizeBase(os.Getenv("MIKAN_API")),
		botAPIBase:    normalizeBase(os.Getenv("MIKAN_BOT_API")),
		bootstrapFile: envOr("MIKAN_BOOTSTRAP_FILE", defaultBootstrapFile),
		botTokenFile:  envOr("MIKAN_BOT_TOKEN_FILE", defaultBotTokenFile),
		egressProxy:   os.Getenv("HTTPS_PROXY"),
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// normalizeBase accepts both host:port and a URL, because MIKAN_API is an address
// on a private bridge where plain HTTP is the norm.
func normalizeBase(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" || strings.Contains(raw, "://") {
		return raw
	}
	return "http://" + raw
}

func (c config) validate() error {
	if c.apiBase == "" {
		return fmt.Errorf("MIKAN_API is not set: the host puts it into the container env")
	}
	if c.botAPIBase == "" {
		return fmt.Errorf("MIKAN_BOT_API is not set: the host sets it for a bot holder")
	}
	return nil
}

// readSecretFile reads a credential file without ever echoing its content:
// error messages carry the path only.
func readSecretFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", fmt.Errorf("read %s: file is empty", path)
	}
	return value, nil
}
