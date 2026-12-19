package xray

import (
	"encoding/json"
	"strings"
)

// UsesGeodata reports whether an Xray JSON template string references geosite: or geoip:
// categories in its routing rules or DNS server entries.
func UsesGeodata(src string) (geosite, geoip bool) {
	return ConfigUsesGeodata([]byte(src))
}

// ConfigUsesGeodata reports whether an Xray JSON config (single object or array of configs)
// references geosite: or geoip: categories in its routing rules or DNS server entries.
func ConfigUsesGeodata(raw []byte) (geosite, geoip bool) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false, false
	}
	switch v := parsed.(type) {
	case map[string]any:
		return scanConfigGeodata(v)
	case []any:
		for _, item := range v {
			if obj, ok := item.(map[string]any); ok {
				s, i := scanConfigGeodata(obj)
				geosite = geosite || s
				geoip = geoip || i
				if geosite && geoip {
					return true, true
				}
			}
		}
	}
	return geosite, geoip
}

func scanConfigGeodata(cfg map[string]any) (geosite, geoip bool) {
	if rt, ok := cfg["routing"].(map[string]any); ok {
		if rules, ok := rt["rules"].([]any); ok {
			for _, item := range rules {
				r, _ := item.(map[string]any)
				geosite = geosite || hasPrefixInList(r["domain"], "geosite:")
				geoip = geoip || hasPrefixInList(r["ip"], "geoip:")
			}
		}
	}
	if dns, ok := cfg["dns"].(map[string]any); ok {
		if servers, ok := dns["servers"].([]any); ok {
			for _, item := range servers {
				srv, ok := item.(map[string]any)
				if !ok {
					continue
				}
				geosite = geosite || hasPrefixInList(srv["domains"], "geosite:")
				geoip = geoip || hasPrefixInList(srv["expectIPs"], "geoip:")
			}
		}
	}
	return geosite, geoip
}

func hasPrefixInList(v any, prefix string) bool {
	list, ok := v.([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		if s, ok := item.(string); ok && strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), prefix) {
			return true
		}
	}
	return false
}
