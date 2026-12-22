// Package transport carries the requests of the SDK to the panel over HTTP: straight to the
// addon listener and never through a proxy, with a token of the session, within the rate the
// handshake gave, and again after a break when a repeat is harmless.
//
// HTTP is one request and its answer, which the handshake uses. Transport is what everything
// else goes through. Neither puts the address of the panel, a credential or a body into an error.
package transport
