// Package v3install installs addons of v3, updates them and rolls them back (spec §2.7, §4.8, §11.4,
// §11.5): one way for a version of the catalog, of the registry, of a source and of the admin's own,
// whose chain of trust its caller has verified (v3index.Lookup, v3trust.LinkLocal). It knows no HTTP:
// the admin's API names the version and answers with what comes of it.
//
//	w, err := service.Window(ctx, v3install.Request{Version: v, Indexes: indexes, By: admin}, lang)
//	done, err := service.Install(ctx, v3install.Order{Request: …, ConsentSHA256: …, Ack: …, Confirm: …})
//
// # What a version is to the panel
//
// The installation of its ref whose key it is signed by, or by a key the chain of the publisher's
// rotations joins to that one, takes the version as an update, or as a rollback when it is older. For
// the build in force it is a new approval of the same build. When no installation takes it, it is a new
// one: another key of the same ref is another addon (T9). An installation keeps the place it came
// from: a version from another is an *ElsewhereError.
//
// An official addon that the panel moves from v2, or installs by itself, has no window: Adopt writes it in a
// transaction of the caller's, by the rights he worked out. One that does not get all it needs has no
// grant, and the first approval of a window over it is of the build in force. AutoInstall is Adopt with all that
// is around it, for the official bot the server does not have.
//
// # Whose place a new one takes
//
// A new installation may take the place of one that was there before, by the admin's word alone
// (Order.Kept) and only where something shows that the data are of the same author (Prove): of an addon of
// v1 or v2 that stopped (§16.7), or of the same addon by another key of its publisher (§2.6). It keeps the
// iid, and so the KV, the handles of the accounts and the keys of what the addon gave, with no copy made.
// What the addon might do is not among it: the window is that of a new installation, and with the key of
// before go its sessions, its grant and its secrets. The window tells of each (Window, previous.go), and
// the transaction judges it anew.
//
// # The order
//
// Install refuses before it changes anything, in this order: a host without addons v3, the verdict of
// the documents of trust (Р34) and the rules of the manifest, a window that is no longer the one the
// admin saw (v3auth.ErrStale), code mikan has not looked at without his word (ErrNotAcknowledged), the
// data an unsigned addon of his left behind without his decision on them (KeptDataError), his password
// (Order.Confirm) and the registry of the image. One transaction then looks at the version
// anew, as the verdict and the installation may have changed while he typed, and writes all of it: the
// manifest, the installation, the slot of its grant and the journal. The host is asked once it commits;
// what the host does not take is undone by a transaction of its own (compensate.go), and nothing of it
// stays but its lines in the journal and the signed manifest, which holds its version for good (Р26).
// An installation that took the place of another key waits for a new consent then: that key is not let back.
// Data the admin told it to discard do not come back either.
//
// The official payment adapter that takes the place of one of v1 gets what the admin had set for that one in
// the same transaction (Deps.Seed), and the undoing gives it back: the provider's keys are nowhere else.
//
// An addon that asks to hold the bot gets the bot in the same transaction, from the addon that holds it by
// the admin's word alone (Order.TakeHolder), and the undoing gives it back (bot/holder.Undo).
package v3install
