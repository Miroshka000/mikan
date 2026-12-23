// Package v3settings is the settings of the addons of protocol v3 (spec §3.3, §12.5): the form the
// manifest of an installation asks its admin to fill in, what he saves in it, and what the addon
// says of that before the save and when he asks.
//
// # A save
//
// Propose takes the values an admin sends through every check of the panel's own, in this order, the
// first refusal ending it:
//
//  1. they are the change of what is saved now (v3auth.ErrSettingsChanged);
//  2. they, and the secrets entered with them, hold no credential of the panel's, of the admin's or of
//     anyone's shape (credscan, §10.5): an addon gets every value it is offered, so this comes before
//     the addon does;
//  3. the form takes them (manifest.Settings.Check), an object of the panel they name is there
//     (x-mikan-ref), a host they open is a public name and, for egress, none of Telegram's, and a
//     secret fits its use (v3secrets.Changes.Problems): a *ProblemsError with all that is wrong;
//  4. a host they open that the installation had not is one the admin approved by its name, a
//     *HostsError otherwise. Change.Danger is then the level of the whole grant the host is a way
//     out for (K4, §4.8): the caller asks for the password of a critical one.
//
// Save offers the values to the addon (configure) and keeps them by what it answers: ok, forced over
// its problems when the admin said so, unchecked when it takes no work, is silent or fails the item.
// The addon may take 30 seconds, so it is asked before the transaction, never in it: the save is of
// the revs, of the build and of the approved update the values were checked by, and refused when any
// of them changed meanwhile.
// One transaction then raises the grant for a new host (v3store.Grants.Raise), writes the values and
// the secrets (v3secrets.Service.Save) with their lines of the journal, and leaves the addon the word of it (settings.changed).
//
// A payment adapter is asked by its own item, payment.check, for the save and for «Check» (Verifier, §8.14).
// While its method is off a form half filled in is saved too; one that is on is saved only whole and once
// its provider takes it, whatever force says, and a method switched meanwhile refuses the save.
//
// The form is of the build in force. An approved update that has not taken over yet has a form of
// its own, which may open a host the one in force does not: no consent stands between the save and
// the takeover, so what either form opens the admin approves at the save.
//
// # What is read
//
// Neither side is given a value the form in force does not take: an update may have dropped its
// field, or bound it otherwise. The addon reads the types and the bounds of its own manifest, and the
// admin finds the field empty. A default is the form's to show and never a value: an addon whose
// admin saved nothing reads no values, of rev 0.
//
// The secrets of a form are v3secrets' to keep. Of one either side reads whether it is set and since
// when, and no value of one is here but in the change on its way to be saved, which prints as nothing.
package v3settings
