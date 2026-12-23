package events

import "time"

// Type is an event the panel sends with data of the type T.
type Type[T any] struct{ name string }

// Name is the event's name in the manifest and in Event.Type, such as payment.paid.
func (t Type[T]) Name() string { return t.name }

// Event is one event of the feed. Its ID grows in the order the panel sends events in, and a
// redelivery has the same one.
type Event[T any] struct {
	ID      int64     `json:"id"`
	Type    string    `json:"type"`
	V       int       `json:"v"` // the version of the form of Data
	At      time.Time `json:"at"`
	Subject Subject   `json:"subject"`
	Data    T         `json:"data"`
}

// Subject is the subscriber an event is about. No id is 0 or empty, so these are what the event
// does not name: an event of a node has none, and TgID comes only where the grant has pii in
// fields.
type Subject struct {
	User    int64  `json:"user"`    // the subscription
	Account string `json:"account"` // the handle of the account in this installation
	TgID    int64  `json:"tg_id"`
}
