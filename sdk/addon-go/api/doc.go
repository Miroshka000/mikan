// Package api calls the operations of the panel an addon has scopes for: each is a method of its
// area, c.Users.ExtendUser(ctx, id, api.ExtendInputBody{Days: new(int64(3))}). The areas and the
// types come from the panel's API (go run ./spec/addons/cmd/addongen).
//
// A field that may be absent is a pointer, or a nil list or map. In an answer nil says that the
// panel has no value there or that the grant does not open the field, which is not the same as
// zero; in a request it leaves the field out, while an empty list is sent. A list a request
// requires must not be nil: give []T{} for none. A later panel may send fields that are not here,
// which are left out, and values besides the "Known values" of a field: treat one you do not know
// as none you handle.
//
// A Client puts the token of the session on each call, makes its Idempotency-Key, keeps to the
// rate the panel allows and repeats a call after a break when a repeat is harmless. A refusal of
// the panel is an *Error with the code of the addon API's reference; ErrScope and ErrUnsupported
// tell, before anything is sent, that the grant or the panel has no such operation.
//
// The key of a call made while an item is handled comes from the item and the number of the call
// in the handler, so a redelivered event does nothing twice. Where the calls of a handler go in
// no fixed order, name each with WithKey, except those of a scope granted with the selector event.
package api
