// Package egress is what of the internet an addon of protocol v3 reaches. An addon has two ways
// out (spec §9.3, §10.4): the proxy, mikan-egress, a process of its own in the host's network,
// and net/fetch, which the panel carries out itself. Both ask this package the same questions of
// the same policy, so a host closed to one is closed to the other.
//
// # What may go out
//
// The panel builds a Doc of what the host runs, NewPolicy checks it, and the Policy answers. The
// panel keeps it for net/fetch and writes it to a file for the proxy (Policy.Write, Load); the
// file lies on tmpfs, so after a reboot nothing goes out until the panel has written it again. A
// request passes in this order, and the first rule it breaks names its Code:
//
//  1. Policy.Source, the proxy's alone: the installation by the address it comes from.
//  2. Policy.Allow: the name in its one form, the installation's list of exact names and masks,
//     the port, then the names closed to everybody, Telegram's, the panel's and the nodes'. A
//     name off the list is CodeHost whatever it is: a code of its own for a closed name would
//     tell an addon the names of the nodes and the panel's past domains one guess at a time.
//  3. DNS, only now: a name nobody allowed is never asked for, or its labels would carry data out.
//     Names keeps the answer for a while, and until the day ends once it has led to an address an
//     addon may not know, or the name's owner would find the nodes by trying one after another.
//  4. AddrPolicy on every address as it is dialled, so an answer that changes between a check
//     and the connection changes nothing: an address on the internet, and none of this server's,
//     the addons' bridge's, the panel's names', a node's or Telegram's.
//
// An addon gets the Code of a refusal alone: the errors say where a name leads and why that is
// closed, for the log of the server. The kernel closes this server's own and the private
// addresses to the proxy once more, by its UID (§10.2), in case this code is wrong.
//
// # What went out
//
// Meter counts the bytes of an installation in a UTC day against its Budget, and Journal sums up
// what went out and what was refused. Both reach the panel through the spool, a directory of
// small files the proxy writes and the panel takes (Journal, SpoolFiles, ReadSpool): the proxy
// has no database.
//
// The names, the limits and the codes come from the contract, spec/addons/egress.yaml
// (zz_generated.go). The package links nothing of the panel but safefetch (TestDeps): the proxy
// must not carry the panel's database and secrets into a process that reads what addons send.
package egress
