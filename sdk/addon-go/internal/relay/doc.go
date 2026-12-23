// Package relay puts an application with an HTTP server of its own, in any language, behind the
// runtime of the SDK (spec §12.6). It runs in the container of the addon, before the application.
//
// The items of the inbox come to the application as requests: a call of a page as the request it is
// (package uirpc), any other item as POST /mikan/v3/<kind> with the item for its body. The
// application calls the panel by the relay's own address, which adds the token. That address asks
// for no credential, so it is on the loopback of a container and nowhere else.
package relay
