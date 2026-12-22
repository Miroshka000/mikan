// Package v3host is the panel's side of the host of addons v3 (§5.1, §11, §14.3). The panel has no
// Docker socket: it and the host, the installer's binary run as root, talk through files below
// addons/ of the panel's data directory, each written whole by one side and read by the other.
// Their paths, sizes and forms are those of spec/addons/host.yaml, generated for both sides:
// zz_generated.go here, installer/src/addon/gen.rs there.
//
// # What the host says
//
// Reader reads the three files the host writes:
//
//	state.json      the installations the host keeps: how each runs (address, epoch, build, the hashes of
//	                its credentials) and how the last build the panel asked for went; what the host can do
//	                (host_features) and its bridge. Protocols 1 and 2 keep their keys in the same file,
//	                which addons.Manager reads
//	v3/stops.json   the marks of the installations the host holds stopped
//	v3/health.json  the health of the containers, once a minute
//
// How the installations run goes into v3store.HostTable, which every credential of an addon is
// checked against; the rest the reader tells itself. A look at the files is due every two seconds
// (app), and at once when the table does not find a bootstrap, a bot token or an address
// (HostTable.OnMiss), a second after the last one at the earliest: the host writes an installation
// down before it starts it, so its first handshake finds its bootstrap.
//
// A state without a key of v3 is no fault: the host has not reported, as on a server before addons
// v3 or with them off. After a report it means that the host runs no addon of v3 any more.
//
// # What is believed
//
// The files are root's work, and still each is held to its form: a panel restored on another server
// has the state of the one before, and a newer host writes what this panel does not know. A file over
// its size, of another format or of broken JSON is not read at all, and what it said before holds. An
// entry the host cannot have written for this panel's bridge is passed over; a field or a value of a
// list the panel does not know spoils none. Marks are read the other way about: one that does not
// read still holds its installation stopped, and until the marks are read nobody is let in.
package v3host
