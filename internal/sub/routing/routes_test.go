package routing

import (
	"strconv"
	"strings"
	"testing"
)

func nodeTarget(id int64) string { return targetNode + strconv.FormatInt(id, 10) }

func TestRoutesCheck(t *testing.T) {
	exists := func(t Target) bool { return t.Kind != ToNode || t.Node == 2 }
	good := Routes{Services: map[string]string{"youtube": TargetVPN, "ai": nodeTarget(2), "telegram": "inbound:7", "discord": "proto:hysteria2"}, Direct: []string{"ru"},
		DNS: DNS{Nameserver: []string{"https://1.1.1.1/dns-query#VPN", "8.8.8.8", "1.1.1.1:53", "system", "dhcp://en0"}, Policy: []DNSPolicy{{Match: "geosite:cn", Servers: []string{"tls://223.5.5.5"}}}}}
	if err := good.Check(exists); err != nil {
		t.Fatal(err)
	}
	// An inbound the panel has not is refused as a node is; a protocol it has not, always.
	if err := (Routes{Services: map[string]string{"telegram": "inbound:7"}}).Check(func(t Target) bool { return t.Kind != ToInbound }); err == nil || err.Error() != "routes_target" {
		t.Errorf("an inbound that is not there: %v", err)
	}
	for code, r := range map[string]Routes{
		"routes_service":    {Services: map[string]string{"nope": TargetVPN}},
		"routes_target":     {Services: map[string]string{"youtube": nodeTarget(9), "discord": "proto:wireguard"}},
		"routes_direct":     {Direct: []string{"nope"}},
		"routes_dns":        {DNS: DNS{Nameserver: []string{"ftp://x"}}},
		"routes_dns_policy": {DNS: DNS{Policy: []DNSPolicy{{Match: "geosite:cn,+.a.com", Servers: []string{"8.8.8.8"}}}}},
	} {
		if err := r.Check(exists); err == nil || err.Error() != code {
			t.Errorf("%s: %v", code, err)
		}
	}
	if err := (Routes{DNS: DNS{Policy: []DNSPolicy{{Match: "+.cn"}}}}).Check(exists); err == nil {
		t.Error("a policy without servers")
	}
}

func TestOwnListsCheck(t *testing.T) {
	exists := func(t Target) bool { return t.Kind != ToNode || t.Node == 2 }
	ok := RouteList{Name: "wl", URL: "https://example.com/wl.yaml", Behavior: "classical", Format: "yaml", Target: TargetVPN}
	if err := (Routes{Lists: []RouteList{ok}}).Check(exists); err != nil {
		t.Fatal(err)
	}
	with := func(f func(*RouteList)) Routes {
		l := ok
		f(&l)
		return Routes{Lists: []RouteList{l}}
	}
	for code, r := range map[string]Routes{
		"routes_list_name":     with(func(l *RouteList) { l.Name = "Bad Name" }),
		"routes_list_url":      with(func(l *RouteList) { l.URL = "http://example.com/x" }),
		"routes_list_behavior": with(func(l *RouteList) { l.Behavior = "nope" }),
		"routes_list_format":   with(func(l *RouteList) { l.Format = "mrs" }), // classical has no .mrs
		"routes_target":        with(func(l *RouteList) { l.Target = nodeTarget(9) }),
		"routes_servers":       {Servers: Servers{Interval: 5}},
	} {
		if err := r.Check(exists); err == nil || err.Error() != code {
			t.Errorf("%s: %v", code, err)
		}
	}
	if err := (Routes{Lists: []RouteList{ok, ok}}).Check(exists); err == nil || err.Error() != "routes_list_name" {
		t.Errorf("a name twice: %v", err)
	}
}

func TestParseMode(t *testing.T) {
	for in, want := range map[string]Mode{"": RUDirect, "all": All, "ru_direct": RUDirect, "blocked": Blocked, "nope": RUDirect} {
		if got := ParseMode(in); got != want {
			t.Errorf("ParseMode(%q) = %q, want %q", in, got, want)
		}
	}
}

// The targets that name servers read in any case, an id of digits only, a protocol the panel
// has; how the settings write them comes back.
func TestServerTarget(t *testing.T) {
	for in, want := range map[string]Target{
		nodeTarget(7):     {Kind: ToNode, Node: 7},
		"NODE:12":         {Kind: ToNode, Node: 12},
		"inbound:5":       {Kind: ToInbound, Inbound: 5},
		"proto:hysteria2": {Kind: ToProto, Proto: "hysteria2"},
		"Proto:VLESS":     {Kind: ToProto, Proto: "vless"},
	} {
		got, ok := ServerTarget(in)
		if !ok || got != want {
			t.Errorf("ServerTarget(%q) = %+v, %v", in, got, ok)
		}
		if strings.ToLower(in) != got.Ref() || !got.Servers() {
			t.Errorf("%q writes as %q", in, got.Ref())
		}
	}
	for _, bad := range []string{"node:0", "node:x", "node:-1", "node:+1", "node: 1", "node:", "inbound:", TargetVPN, "proto:", "proto:wireguard", "group:1", "DIRECT"} {
		if got, ok := ServerTarget(bad); ok {
			t.Errorf("ServerTarget(%q) = %+v", bad, got)
		}
	}
	if (Target{Kind: ToMain}).Servers() || (Target{Kind: ToMain}).Ref() != "" {
		t.Error("the main group names no servers")
	}
	for in, want := range map[string]TargetKind{TargetDirect: ToDirect, TargetBlock: ToReject, TargetVPN: ToMain, "": ToMain, "inbound:3": ToInbound, "proto:tuic": ToProto} {
		if got := ServiceTarget(in).Kind; got != want {
			t.Errorf("ServiceTarget(%q) = %v, want %v", in, got, want)
		}
	}
}
