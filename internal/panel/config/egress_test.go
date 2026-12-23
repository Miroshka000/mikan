package config

import (
	"net/netip"
	"testing"
)

// The egress proxy listens on the bridge's gateway or, in development, on a loopback address, and
// needs the bridge's subnet to tell an addon from anybody else.
func TestEgressListen(t *testing.T) {
	const subnet = "172.30.0.0/24"
	for _, tc := range []struct {
		listen, subnet string
		ok             bool
	}{
		{"172.30.0.1:3128", subnet, true},
		{"127.0.0.1:3128", subnet, true},
		{"", subnet, false},
		{"172.30.0.1:3128", "", false},
		{"127.0.0.1:3128", "", false},
		{"172.30.0.1:3128", "172.16.0.0/12", false},
		{"0.0.0.0:3128", subnet, false},
		{"203.0.113.7:3128", subnet, false},
		{"172.30.1.1:3128", subnet, false},
		{"172.30.0.1:0", subnet, false},
		{"gateway:3128", subnet, false},
	} {
		t.Setenv("MIKAN_EGRESS_LISTEN", tc.listen)
		t.Setenv("MIKAN_ADDONS_SUBNET", tc.subnet)
		listen, bridge, err := EgressListen()
		if tc.ok != (err == nil) {
			t.Errorf("%q in %q: %v", tc.listen, tc.subnet, err)
		}
		if tc.ok && (listen != netip.MustParseAddrPort(tc.listen) || bridge != netip.MustParsePrefix(tc.subnet)) || !tc.ok && listen.IsValid() {
			t.Errorf("%q in %q: %s in %s", tc.listen, tc.subnet, listen, bridge)
		}
	}
}

func TestEgressDirs(t *testing.T) {
	t.Setenv("MIKAN_EGRESS_POLICY_DIR", "")
	t.Setenv("MIKAN_EGRESS_SPOOL_DIR", "")
	if policy, spool := EgressDirs(); policy != DefaultEgressPolicyDir || spool != DefaultEgressSpoolDir {
		t.Errorf("%s %s", policy, spool)
	}
	t.Setenv("MIKAN_EGRESS_POLICY_DIR", "/a")
	t.Setenv("MIKAN_EGRESS_SPOOL_DIR", "/b")
	if policy, spool := EgressDirs(); policy != "/a" || spool != "/b" {
		t.Errorf("%s %s", policy, spool)
	}
}
