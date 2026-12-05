package proto

import (
	"slices"
	"strings"
)

// The server-names of a VLESS, Trojan or AnyTLS listener on a certificate (Citrus
// v1.0.0-beta.4): the core serves its certificate to a ClientHello with one of these names
// alone and ends one with another name or none with an alert. A name is exact, or
// "*.example.com" for one label under example.com, as in a certificate; the core compares
// them without case and the final dot, and refuses to start a listener with an empty name or
// a "*" anywhere else.

// serverName is name as the core compares it: lower-case, without spaces around it or the
// final dot.
func serverName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

// ValidServerName says whether the core takes name in server-names.
func ValidServerName(name string) bool {
	n := serverName(name)
	if rest, wild := strings.CutPrefix(n, "*."); wild {
		return rest != "" && !strings.Contains(rest, "*")
	}
	return n != "" && !strings.Contains(n, "*")
}

// validateServerNames holds an expert template's own server-names to what the core starts a
// listener with: a list of names it takes, on VLESS, Trojan or AnyTLS on the node's
// certificate. REALITY keeps its names in reality-config, and without a certificate the core
// refuses the key.
func validateServerNames(t Template) error {
	raw, set := t["server-names"]
	if !set {
		return nil
	}
	const field = "server-names"
	list, isList := raw.([]any)
	switch t.Type() {
	case "vless", "trojan", "anytls":
	default:
		return fail("config_server_names", field)
	}
	if !isList || !t.NodeCert() || t.section("reality-config") != nil {
		return fail("config_server_names", field)
	}
	for _, v := range list {
		if s, ok := v.(string); !ok || !ValidServerName(s) {
			return fail("config_server_names", field)
		}
	}
	return nil
}

// ServerNames are the valid ones of names as the core compares them, each once and sorted,
// so that the same names give the listener the same config.
func ServerNames(names ...[]string) []string {
	var out []string
	for _, list := range names {
		for _, n := range list {
			if ValidServerName(n) {
				out = append(out, serverName(n))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
