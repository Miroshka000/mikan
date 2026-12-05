package domain

import (
	"errors"
	"testing"
)

// A node's IPv6 address is a public IPv6 one, written one way; anything else is refused.
func TestNormalizeIPv6Host(t *testing.T) {
	for in, want := range map[string]string{"": "", " ": "", "2A01:4F8:0::1": "2a01:4f8::1", "[2a01:4f8::1]": "2a01:4f8::1", " 2001:4860:4860::8888 ": "2001:4860:4860::8888"} {
		if got, err := NormalizeIPv6Host(in); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"203.0.113.5", "::", "::1", "fe80::1", "fc00::1", "fd12:3456::1", "::ffff:198.51.100.1", "64:ff9b::a9fe:a9fe", "ff02::1",
		"2a01:4f8::1%eth0", "2a01:4f8::/64", "[2a01:4f8::1]:443", "node.example.com"} {
		if _, err := NormalizeIPv6Host(bad); !errors.Is(err, ErrIPv6Host) {
			t.Errorf("%q: %v, want ErrIPv6Host", bad, err)
		}
	}
}

func TestNormalizeTransportAndEgress(t *testing.T) {
	for in, want := range map[string]string{"": "", "auto": "", "AUTO": "", "ipv4": "ipv4", "ipv6": "ipv6", "ipv4-prefer": "ipv4-prefer", "ipv6-prefer": "ipv6-prefer"} {
		if got, err := NormalizeTransport(in); err != nil || got != want {
			t.Errorf("link %q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"dual", "ipv5", "both"} {
		if _, err := NormalizeTransport(bad); !errors.Is(err, ErrIPVersion) {
			t.Errorf("link %q: %v", bad, err)
		}
	}
	for in, want := range map[string]string{"": "", "dual": "", "IPv4": "ipv4", "ipv6-prefer": "ipv6-prefer"} {
		if got, err := NormalizeEgressIPVersion(in); err != nil || got != want {
			t.Errorf("egress %q: %q %v, want %q", in, got, err, want)
		}
	}
	if _, err := NormalizeEgressIPVersion("auto"); !errors.Is(err, ErrIPVersion) {
		t.Errorf("egress auto: %v", err)
	}
	for in, want := range map[string]string{"": "", "nl": "NL", " RU ": "RU"} {
		if got, err := NormalizeCountry(in); err != nil || got != want {
			t.Errorf("country %q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"RUS", "R", "1A", "Р1"} {
		if _, err := NormalizeCountry(bad); !errors.Is(err, ErrCountry) {
			t.Errorf("country %q: %v", bad, err)
		}
	}
}

// Over IPv6 a link goes to the exit's own address the admin gave, else to its name, else to
// the address it found. Auto tries IPv6 first only when both ends reach the internet over
// IPv6 and the exit is reached by a name, which the core falls back from to its IPv4 address;
// an exit reached by an address stays on it.
func TestExitTransport(t *testing.T) {
	both := NodeIPv6{Detected: "2a01:4f8::20", OK: true}
	for _, c := range []struct {
		name, version, host string
		src, exit           NodeIPv6
		want                Transport
		err                 error
	}{
		{"auto by name", "", "b.example.com", NodeIPv6{OK: true}, both, Transport{"b.example.com", "ipv6-prefer"}, nil},
		{"auto by name, the admin's address kept for IPv6 alone", "", "b.example.com", NodeIPv6{OK: true}, NodeIPv6{Host: "2a01:4f8::1", OK: true}, Transport{"b.example.com", "ipv6-prefer"}, nil},
		{"auto by address stays on it", "", "198.51.100.20", NodeIPv6{OK: true}, both, Transport{"198.51.100.20", ""}, nil},
		{"auto by an IPv6 address stays on it", "", "2a01:4f8::20", NodeIPv6{OK: true}, both, Transport{"2a01:4f8::20", ""}, nil},
		{"auto, the source without IPv6", "", "198.51.100.20", NodeIPv6{}, both, Transport{"198.51.100.20", ""}, nil},
		{"auto by name, the source without IPv6", "", "b.example.com", NodeIPv6{}, both, Transport{"b.example.com", ""}, nil},
		{"IPv6 by the admin's address", "ipv6", "b.example.com", NodeIPv6{}, NodeIPv6{Host: "2a01:4f8::1"}, Transport{"2a01:4f8::1", "ipv6"}, nil},
		{"IPv6 with nothing known", "ipv6", "b.example.com", NodeIPv6{}, NodeIPv6{}, Transport{}, ErrIPv6Unavailable},
		{"IPv6 first with nothing known", "ipv6-prefer", "198.51.100.20", NodeIPv6{}, NodeIPv6{}, Transport{"198.51.100.20", "ipv6-prefer"}, nil},
		{"IPv4", "ipv4", "b.example.com", both, both, Transport{"b.example.com", "ipv4"}, nil},
	} {
		got, err := ExitTransport(c.version, c.host, c.src, c.exit)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %+v %v, want %+v %v", c.name, got, err, c.want, c.err)
		}
	}
}
