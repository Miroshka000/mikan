// Package v3trust checks the chains of trust of addons v3 (spec §2.3-§2.7): from the root of the
// catalog, of the registry of community addons or of a source the admin added, signed with a key
// the panel holds, down to the bytes of one version's manifest. It works on bytes the caller has
// at hand and reads neither the network, nor a file, nor the clock, so the panel, its tests and
// the vectors the host runs judge the same bytes alike.
//
// # The chain
//
//	VerifyRoot       the root, signed with the key of its Origin; seq never goes back (Seen), nor
//	                 below the root of the catalog the build knows (Origin.SeqFloor)
//	VerifyTimestamp  the catalog's freshness, signed with a key the root names, points at the root;
//	                 its seq is when it was signed, never ahead of the clock
//	VerifyDocument   the doc of an addon, held by the sha256 of its entry in the root
//	VerifyPublisher  the doc of its publisher, held by the sha256 of the addon's doc: the
//	                 rotations of the key, each signed by the key before it
//	Link             a version's manifest, held by its sha256 in the addon's doc and signed by
//	                 its author; LinkLocal for what the admin uploads himself
//
// A document that is refused takes along only what it holds: a publisher's doc leaves the addon's as
// it is, with what that one revokes (Index.Docs).
//
// Every document is read by the strict rules of addontrust.DecodeStrict and by its schema in
// spec/addons/trust; the numbers and the forms of texts come from the contract through
// go run ./spec/addons/cmd/addongen (zz_generated.go). A document of a chain that is not taken
// is a *DocumentError, whose Err says what to do about it; a version that is not installed is a
// *spec.InstallError, as the check of a manifest refuses one, with the code of errors.yaml the
// admin's request is answered with.
//
// What a document says for people (summaries, the reasons of a revocation) is a stranger's text:
// whoever shows it drops control and bidi characters and bounds it.
//
// # Two signatures
//
// A version runs by two signatures: of whoever lists it and of its author. The tier follows from
// the origin alone (TierOf). The author's key of an official addon is pinned in the build beside
// the catalog's (release.GetmikanKey): a leaked key of the catalog lists nothing the author did
// not sign. While the build pins none, no official addon verifies.
//
// The key of a community addon is told by the registry or the source. So an installation keeps the
// key it began with (Verified.PublisherFP), and another takes its place only when the key before
// it signed the change: VerifyRotation moves the installation along, ChainFPs says which versions
// it takes. An installation of an official addon goes to the key the build pins without that
// signature: a release of mikan replaces a key that is lost or stolen (§2.4). A source lists
// nothing in a namespace the registry gave to another key (CheckPin).
//
// # What is revoked
//
// A revocation of the catalog holds for every installation, of the registry for those from the
// registry and from sources, of a source for its own (В6). Two questions are asked of them (§2.7):
//
//   - What runs, may it go on? Verdict, for the scanner. Only an index in force speaks
//     (Index.CheckFresh): a document that is out of date, of another format or broken revokes
//     nothing and brings nothing back, so nobody stops the addons of a server by keeping the
//     documents from it.
//   - What is about to come, may it? InstallVerdict, for an install, an update or a rollback (Р34),
//     and VerifyRotation, ChainFPs and CheckPin for another key in the place of the one before.
//     Whatever a verified root has revoked is refused, out of date or not: nothing it closed opens by
//     keeping the next one from the server. And the answer tells of each index that is out of date, as
//     it does not know what was revoked since, and of each there is none of at hand (Unread), whose
//     revocations nobody knows. A place that has published no index yet holds nothing back.
package v3trust
