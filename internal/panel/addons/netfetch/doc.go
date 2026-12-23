// Package netfetch is the engine of net/fetch (spec §9.3): the panel sends a request for an
// addon and puts the secrets the addon named into the places the signed manifest gives them, so
// a secret by reference goes to its hosts and the addon never sees it.
//
// Prepare reads what the addon asks for, checks where it goes and places the secrets; Client
// sends the Call that comes of it and gives the host's answer without any of them. Neither knows the
// database or has a list of its own: what an installation may reach comes as a Way, the values as
// Secrets, and the limits and the closed headers from the contract (package egress).
//
// Runner puts them together for the API: a place among the requests at once, the policy of egress in
// force, the day's budget and the journal (egresslog), and an end to the requests of an installation
// that is suspended. The database is asked before a request goes out and after it is over.
//
// The answer is a stranger's text. What went out is looked for in every form the contract lists
// (redaction in spec/addons/egress.yaml) and cut out of the headers and the body, and a body the
// panel cannot unpack or read is not passed on once a secret went with the request. The addon has no
// say in how the answer is written: it asks for no charset, and for no range along with a secret by
// reference. An error carries a code alone: an address may be a secret itself, and the words of the
// network quote it. A host that gives a value back in pieces or in a form of its own is past this:
// the border is the secret's hosts and the consent, which says that the addon may do anything there.
//
// Redirects are never followed: a 3xx is the answer like any other.
package netfetch
