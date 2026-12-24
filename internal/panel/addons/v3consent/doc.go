// Package v3consent builds the window of consent of addons v3 on the server (spec §4.8) and turns
// what the admin approves in it into the grant of a build. Whoever shows the window works out
// nothing: neither a level of danger, nor what may be narrowed, nor what an update changes.
//
// # The two calls
//
//	w, err := v3consent.Build(v3consent.WindowInput{Version: verified, Installed: was, Choices: choices, …}, lang)
//	grant, danger, err := v3consent.Apply(w)
//
// Build checks the manifest (spec.CheckManifest) and gives the window as JSON: the scopes with
// their texts and levels, what the addon reads beside every way it can leave by, contributions,
// hosts, secrets, the difference from the build in force, and for every choice of the admin what it
// is and what it may be. Without choices it is the first look; with them the preview of a narrowing,
// which changes nothing either (Р8). Apply gives the grant for v3store.Grants.Approve and the level
// the admin confirms. Both are pure: they read no database, clock or network.
//
// An install, an update or a rollback is approved in three steps:
//
//  1. Build with the choices of the request;
//  2. ConsentSHA256 of the window is the one of the request, or 409 permissions_changed: the
//     version, the grant in force or the settings are no longer those the admin was shown, or the
//     installation was suspended since;
//  3. Apply: RequiresAck wants the admin's word on code mikan has not looked at (Р33), and
//     spec.DangerCrit his password (Р10).
//
// The hash is over everything the admin approves, his choices included, and over no word of text,
// so the page takes the window of the preview before it approves a choice.
//
// # Choices
//
// A choice only narrows (ConsentChoices): an optional scope is denied, a selector, a segment, a
// class of fields, a number or the window of contacts made smaller, the tariffs of users:create and
// the prices of catalog:write picked, which no manifest asks. That it narrows is for spec.Narrow to
// say. A segment without conditions is refused (Р7); one the manifest asks and nobody has set yet
// is shown (Ready is false) and not approved. A scope whose list or prices are not picked is given
// and does nothing: its grant holds an empty list.
//
// # Whose data it gets
//
// A new installation may get the data of one that was there before (WindowInput.Previous): the window names
// each with what proves that they are the author's, or why they do not go over, and beside an addon of v2
// what it was allowed. The hash has whose they are and by what they go, and not how much there is. What
// becomes of them is no choice of the window but a word of the approval (v3install.KeptData).
//
// # An update
//
// What the admin narrowed for the build in force is carried over, or an update would lift it: a
// scope he denied, a lower number, a narrower selector, his segment, lists and prices. What he gave
// in full, as it was asked, follows what the version asks now. A choice the version cannot hold
// gives way to what it asks: a scope it no longer works without, a segment where it asks contacts.
//
// The difference goes from what the installation has to what it would have (ConsentDiff), so it
// tells such a widening, which the two manifests do not show. What the version asks beyond the one
// before while the admin's own choice holds is told apart (Withheld). An update that widens nothing
// gives the installation nothing it does not have.
//
// # Refusals
//
// A version the panel does not install is an *spec.InstallError, whose Code is that of the answer. A
// choice the window does not take is a *ChoiceError: 422 at its Field below the choices, with its
// Code.
package v3consent
