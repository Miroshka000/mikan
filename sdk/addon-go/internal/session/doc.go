// Package session keeps an addon's session with the panel: the handshake that changes the
// bootstrap mab_ for a token mat_, its renewal before the token ends, and what the panel said of
// the installation meanwhile, its grant, its rate and its lanes (spec §5.2, §12.2).
//
// Run makes every handshake, one at a time, so that ten requests refused at once cost one. The
// others ask it through Renew and Refresh and wait. A refusal only the admin or the author can
// lift ends the session with a *Fatal, and the process of the addon with it.
package session
