// Package events has the events of the panel an addon subscribes to, each with the type of its
// data. The types come from the contract (go run ./spec/addons/cmd/addongen).
//
// A field that may be absent is a pointer, nil without it: the event has nothing to say there, or
// the grant does not open the field's class. A later panel may send new fields, which are left
// out, and new values of a field that says "Known values": treat one you do not know as none.
package events
