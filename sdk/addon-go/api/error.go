package api

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

// ErrScope: the grant has no scope of the operation, or the panel has not turned it on.
// ErrUnsupported: the operation came with a later minor of the addon API than the panel speaks.
// ErrKey: WithKey names the key of a call whose scope is granted with the selector event, and the
// panel would not open the event's object to it. No such call reaches the panel.
var (
	ErrScope       = errors.New("the grant does not have the scope")
	ErrUnsupported = errors.New("the panel is older than the operation")
	ErrKey         = errors.New("the scope is granted by the event, and its call takes no WithKey")
)

// Error is a refusal of the panel, a problem of RFC 9457.
type Error struct {
	Op string // operationId
	// Code is a machine code of the reference of errors, "" for a refusal without one.
	Code, Title, Hint string
	Status            int
	Errors            []Detail
	// RetryAfter is how long the panel asks to wait, 0 when it does not say.
	RetryAfter time.Duration
}

// Detail is one entry of a refusal: the field at fault and the value the code speaks of, such as
// the scope of scope_denied.
type Detail struct {
	Location, Message string
	Value             any
}

// Error leaves the values of Errors out: they may repeat what the call sent.
func (e *Error) Error() string {
	msg := e.Op + ": " + strconv.Itoa(e.Status)
	if e.Code != "" {
		msg += " " + e.Code
	}
	if e.Hint != "" {
		msg += ": " + e.Hint
	}
	return msg
}

// Temporary tells a refusal the same call may be spared later, without a change by the author or
// the admin.
func (e *Error) Temporary() bool { return transport.Passes(e.Status, e.Code) }

// errorOf is err of the transport for the caller of op.
func errorOf(op *Operation, err error) error {
	var p *transport.Problem
	if !errors.As(err, &p) {
		return fmt.Errorf("%s: %w", op.ID, err)
	}
	e := &Error{Op: op.ID, Code: p.Code, Title: p.Title, Hint: p.Hint, Status: p.Status, RetryAfter: p.RetryAfter}
	for _, d := range p.Errors {
		e.Errors = append(e.Errors, Detail(d))
	}
	return e
}
