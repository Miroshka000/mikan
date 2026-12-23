// Package v3net tells the addons of protocol v3 apart from the rest of the server's network:
// they live on a bridge of their own, mikan-addons-v3, whose subnet the host gives the panel
// (MIKAN_ADDONS_SUBNET, spec §10.1). A private address is worth more trust to the panel than
// one on the internet, and an addon must not have that trust by its address (§10.5): its
// X-Forwarded-For is its own word (server.ClientIP), and a webhook never goes to it
// (webhooks.CheckURL). What lets a private address do more asks Contains first.
package v3net

import (
	"net/netip"
	"sync/atomic"

	"mikan/internal/netaddr"
)

// subnet is the bridge's; nil or the zero Prefix, which holds no address: no bridge.
var subnet atomic.Pointer[netip.Prefix]

// Set names the subnet of the addons' bridge; the zero Prefix is none. It is set once, at
// start, before the panel listens or sends anything.
func Set(p netip.Prefix) { subnet.Store(&p) }

// Contains says whether a is an address of the addons' bridge, the gateway among them, judged
// as netaddr.Unwrap has it: ::ffff:172.30.0.5 is 172.30.0.5.
func Contains(a netip.Addr) bool {
	p := subnet.Load()
	return p != nil && p.Contains(netaddr.Unwrap(a))
}
