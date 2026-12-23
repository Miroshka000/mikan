package config

import (
	"errors"
	"net/netip"
)

// The directories the panel and the egress proxy, mikan-egress, share (spec §10.4). Both are
// volumes on tmpfs in both containers: what is in them lives for as long as one of the two runs.
const (
	// DefaultEgressPolicyDir is where the panel puts the policy, and the proxy reads it;
	// MIKAN_EGRESS_POLICY_DIR moves it.
	DefaultEgressPolicyDir = "/run/mikan-egress/policy"
	// DefaultEgressSpoolDir is where the proxy puts its journal and its status, and the panel
	// takes them; MIKAN_EGRESS_SPOOL_DIR moves it.
	DefaultEgressSpoolDir = "/run/mikan-egress/spool"
)

// EgressDirs are the directories of the policy and of the spool.
func EgressDirs() (policy, spool string) {
	return env("MIKAN_EGRESS_POLICY_DIR", DefaultEgressPolicyDir), env("MIKAN_EGRESS_SPOOL_DIR", DefaultEgressSpoolDir)
}

// EgressListen is where the egress proxy listens (MIKAN_EGRESS_LISTEN, host:port) and the
// addons' bridge it does so for (MIKAN_ADDONS_SUBNET). It goes by the rules of the addon
// listener, whose neighbour on the gateway it is, and is never off.
func EgressListen() (listen netip.AddrPort, subnet netip.Prefix, err error) {
	if subnet, err = addonsSubnetEnv("MIKAN_ADDONS_SUBNET"); err != nil {
		return netip.AddrPort{}, netip.Prefix{}, err
	}
	if !subnet.IsValid() {
		return netip.AddrPort{}, netip.Prefix{}, errors.New("MIKAN_ADDONS_SUBNET is not set")
	}
	address, err := addonsListenEnv("MIKAN_EGRESS_LISTEN", subnet)
	if err != nil {
		return netip.AddrPort{}, netip.Prefix{}, err
	}
	if address == "" {
		return netip.AddrPort{}, netip.Prefix{}, errors.New("MIKAN_EGRESS_LISTEN is not set")
	}
	listen, err = netip.ParseAddrPort(address)
	return listen, subnet, err
}
