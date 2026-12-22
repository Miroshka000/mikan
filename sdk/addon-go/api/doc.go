// Package api calls the operations of the panel an addon has scopes for.
//
// A Client puts the token of the session on each call, makes its Idempotency-Key, keeps to the
// rate the panel allows and repeats a call after a break when a repeat is harmless. A refusal of
// the panel is an *Error with the code of the addon API's reference; ErrScope and ErrUnsupported
// tell, before anything is sent, that the grant or the panel has no such operation.
//
// The key of a call made while an item is handled comes from the item and the number of the call
// in the handler, so a redelivered event does nothing twice. Where the calls of a handler go in
// no fixed order, name each with WithKey.
package api
