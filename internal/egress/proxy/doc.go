// Package proxy is mikan-egress, the way out of an addon that runs in a container (spec §10.4). It
// listens on the gateway of the addons' bridge and does one thing: CONNECT, a tunnel to a host the
// installation may reach, with TLS in it that asks for that same host. What an addon may reach is
// package egress's to say and package hello judges the TLS; this package takes the connections,
// keeps the limits and carries the bytes.
//
// # A connection
//
// It holds a place among those of its address from the accept on (gate). Its request has five
// seconds and 8 KiB (readRequest). Then the first rule of the contract that it breaks names the
// code of its refusal (Server.admit), in this order: only CONNECT, an address of an installation,
// the connections at once and in a second, the day's budget, the host, its port, the names closed
// to everybody. None of them asks DNS: that comes with the dial (Server.reach), where each address
// the name leads to is judged as it is dialled, and which a client that hangs up cuts short. The
// client gets its 200 once the host is connected, and the host its first byte once the ClientHello
// passed (Server.carry).
//
// # A tunnel
//
// Every byte that comes in, either way, is counted for the journal and against the budget, waits
// until the rate of the installation lets it through, and goes on (Server.spend). The proxy ends a
// tunnel itself when the budget is used up, when a new policy does not let it out any more, when
// nobody has said a word for ten minutes, and when it stops. All of these go by one way, the
// cancelling of the tunnel's context, which resets both connections; its cause is what the journal
// calls the end. So does a way that breaks. When both ways have come to their end instead, the last
// bytes have ten seconds to get where they go, and the tunnel keeps its place at the gate meanwhile
// (Server.sendOff): what the kernel holds for a connection is counted to the last byte.
//
// # The panel
//
// The two talk by files alone. The panel puts the policy into its directory, and the proxy looks
// for a new one twice a second (Server.poll); without one that is wholly right nothing goes out.
// The proxy writes its journal, the readings of its odometer and its Status to the spool.
//
// Nothing an addon does makes a line of the log: refusals are counted in the journal. The log says
// what is wrong with the proxy itself, once when it breaks and once when it works again (health).
package proxy
