package hello

import (
	"errors"
	"io"
	"os"

	"mikan/internal/egress"
)

// Refusal is why a tunnel ends: a code for the journal. It says nothing of the bytes that were
// refused, which are the addon's to choose.
type Refusal struct {
	Code egress.Code
	// Err is how the connection ended, when it did before the ClientHello was whole.
	Err error
}

func (r *Refusal) Error() string {
	if r.Err != nil {
		return "hello: " + string(r.Code) + ": " + r.Err.Error()
	}
	return "hello: " + string(r.Code)
}

func (r *Refusal) Unwrap() error { return r.Err }

func refuse(code egress.Code) error { return &Refusal{Code: code} }

// cutOff is err as the refusal of a ClientHello that did not come to its end: it came too late,
// or the client hung up. A refusal stays the one it is.
func cutOff(err error) error {
	var refusal *Refusal
	switch {
	case errors.As(err, &refusal):
		return err
	case errors.Is(err, os.ErrDeadlineExceeded):
		return &Refusal{Code: egress.CodeHelloTimeout, Err: err}
	case errors.Is(err, io.EOF):
		err = io.ErrUnexpectedEOF
	}
	return &Refusal{Code: egress.CodeHelloInvalid, Err: err}
}
