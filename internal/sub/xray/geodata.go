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
		s, i := scanRoutingGeodata(rt)
		geosite = geosite || s
		geoip = geoip || i
	}
	if dns, ok := cfg["dns"].(map[string]any); ok {
		s, i := scanDNSGeodata(dns)
		geosite = geosite || s
		geoip = geoip || i
	}
	return geosite, geoip
}

func scanRoutingGeodata(rt map[string]any) (geosite, geoip bool) {
	rules, ok := rt["rules"].([]any)
	if !ok {
		return false, false
	}
	for _, item := range rules {
		r, ok := item.(map[string]any)
		if !ok {
			continue
		}
		geosite = geosite || hasPrefixInList(r["domain"], "geosite:") || hasPrefixInList(r["domains"], "geosite:")
		geoip = geoip || hasPrefixInList(r["ip"], "geoip:") || hasPrefixInList(r["sourceIP"], "geoip:") || hasPrefixInList(r["source"], "geoip:")
	}
	return geosite, geoip
}

func scanDNSGeodata(dns map[string]any) (geosite, geoip bool) {
	if hosts, ok := dns["hosts"].(map[string]any); ok {
		for k := range hosts {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(k)), "geosite:") {
				geosite = true
				break
			}
		}
	}
	servers, ok := dns["servers"].([]any)
	if !ok {
		return geosite, false
	}
	for _, item := range servers {
		srv, ok := item.(map[string]any)
		if !ok {
			continue
		}
		geosite = geosite || hasPrefixInList(srv["domains"], "geosite:")
		expected := srv["expectedIPs"]
		if _, has := srv["expectedIPs"]; !has {
			expected = srv["expectIPs"]
		}
		geoip = geoip || hasPrefixInList(expected, "geoip:") || hasPrefixInList(srv["unexpectedIPs"], "geoip:")
	}
	return geosite, geoip
}

func hasPrefixInList(v any, prefix string) bool {
	switch x := v.(type) {
	case string:
		for part := range strings.SplitSeq(x, ",") {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(part)), prefix) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if s, ok := item.(string); ok && strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), prefix) {
				return true
			}
		}
	}
	return false
}
