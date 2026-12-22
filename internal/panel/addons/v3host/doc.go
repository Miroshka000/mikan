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
// # What the panel asks
//
// Host writes the files the host reads:
//
//	v3/want.json              what the host is to run of every installation, as the states and the
//	                          grants say it (v3store.Installs.Wanted): a snapshot, not a queue, so a
//	                          request is neither lost nor done twice, and the host starts nothing the
//	                          panel has stopped since
//	v3/manifests/<sha256>     the manifests of the builds want.json names
//	v3/docs/<sha256>          the documents of the chains of trust of these builds (Chains), which the
//	                          host checks by its own keys before it starts one that is not local
//	stop/<iid>                the request to stop one installation at once (§4.9), which a unit of the
//	                          host's takes without the lock an update of mikan may hold for hours; it
//	                          comes whole, from stop.tmp/
//	v3/handshakes/<iid>.json  the handshake of an epoch, which the host waits for after a start (§11.5)
//
// One goroutine writes want.json (Host.Run). Whoever changed a grant asks it for a write, which begins
// after the call and so tells of what the caller committed: Apply and Retract wait for it, a stop does
// not. By itself it looks at the grants every ten minutes, for what another process changed, and writes
// when they say something new.
//
// The host holds an installation it stopped by a mark, and a start takes the mark off: want.json names
// it (lift). The mark of a stop the panel asked for goes with the first start after it. The host makes
// marks by itself too, for mikan addon stop on the server and for a container that keeps crashing: such
// a mark goes only once the states of the panel tell of it (addon_runtime.host_stop_seen), so that no
// start undoes a stop the admin has not heard of. A stop asked for once more after a want.json keeps
// its mark in spite of it: the gen of the file and the time of the request are stamps of one clock that
// never goes back (Host.stamp).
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
