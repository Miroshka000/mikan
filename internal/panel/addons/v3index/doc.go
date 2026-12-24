// Package v3index reads what the catalog, the registry of community addons and the sources the
// admin added publish for addons of protocol 3 (spec §2.4), and keeps it at hand. It is the way
// from the network and the disk to v3trust, which checks every byte: nothing here is judged a
// second time, and nothing leaves the package that v3trust has not verified.
//
// # What is read
//
// Of each place its root, index.v3.json, and of the catalog its freshness are read together as
// one chain, every ten minutes while the panel runs (Index.Run) and when a caller finds them due.
// The docs of addons, their publishers' and the manifests are read when somebody asks for the
// addon, and once: they are kept by their sha256. Two of the documents may come from two
// publications, as a release changes between two requests and its files are replaced one by one.
// So a chain that does not go together, or misses a file, is read once more from its root;
// after that the chain verified before stays, in force until its own end.
//
// # What is kept
//
// The data directory has the documents by the sha256 of their bytes and for each place a record
// of the chain it goes by: which root, which freshness, signed by which key (disk.go). The
// record is also what the panel has seen: a document older than it is refused after a restart
// too. A new key counts anew (v3trust.Seen). That a source signs with a key the admin has not taken is
// in the record as well: it stays closed whatever becomes of the reads after. Of a source the database has the pinned key and
// the seq besides (addon_sources).
//
// When the host moves the addons of before v3, the catalog it has read comes with its plan, and the panel
// goes on by that one (Take): it is never older than what the host has seen.
//
// # What it gives
//
//	Lookup       a version of an addon with its chain verified down to the manifest, and the
//	             indexes v3trust.InstallVerdict and ChainFPs judge it by; catalog_stale when its
//	             index is out of date
//	List         what can be installed and how fresh each index is
//	Snapshot     the indexes with the docs of the addons named, for the scanner of what is
//	             installed
//	Documents    the documents of a chain byte for byte, for the host to check them itself
//	Probe        the index at an address the admin wants to add as a source
//
// Which revocation holds for what, and whether a version may be installed, say v3trust.InstallVerdict
// and the check of the manifest: Lookup only finds the version. What the indexes say of the versions
// that run says v3trust.Verdict.
package v3index
