package netfetch

import (
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/egress"
)

// The reasons of secret_unset, the values errors.yaml lists for it.
const (
	reasonUnset   = "unset"
	reasonReenter = "reenter"
)

// Error is a refusal of net/fetch or its failure, in the codes of spec/addons/errors.yaml. It
// holds no address and nothing the network or the host said: either may have a secret in it.
type Error struct {
	Code addonauth.Code
	// Value is errors[0].value: a reason, the name of a secret or a pointer into the request, as
	// the code has it.
	Value string
	// Secret names the secret a secret_unset is about, for errors[0].message.
	Secret string
	// Result is the journal's word for the request, "" for one that gets no row; Host and Port are
	// where it was going. Host is "" when the address names no host by a DNS name. They are the
	// admin's to see: with a url secret the host comes out of its value.
	Result egress.Code
	Host   string
	Port   uint16
	// Wait is how long until the request is worth another try, for Retry-After; 0: nobody says.
	Wait time.Duration
}

func (e *Error) Error() string {
	if e.Value == "" {
		return "netfetch: " + string(e.Code)
	}
	return "netfetch: " + string(e.Code) + " (" + e.Value + ")"
}

// UnknownSecret is a Secrets' answer to a name the manifest of the running build does not declare.
func UnknownSecret(name string) *Error {
	return &Error{Code: addonauth.CodeSecretUnknown, Value: name}
}

// UnsetSecret is a Secrets' answer to a secret the admin has not entered; reenter is one whose
// value is there and does not decrypt.
func UnsetSecret(name string, reenter bool) *Error {
	e := &Error{Code: addonauth.CodeSecretUnset, Value: reasonUnset, Secret: name}
	if reenter {
		e.Value = reasonReenter
	}
	return e
}

// RefOnly refuses an operation that would give the value of a secret by reference away.
func RefOnly(name string) *Error {
	return &Error{Code: addonauth.CodeSecretRefOnly, Value: name}
}

// denied is a request that did not go out: code is a refusal of the proxy's, or FetchScheme.
func denied(code egress.Code, host string, port uint16) *Error {
	e := &Error{Code: addonauth.CodeEgressDenied, Value: string(code), Result: code, Host: host, Port: port}
	if code == egress.FetchScheme {
		e.Result = "" // of the request, not of a host
	}
	return e
}

// misplaced is a request that does not fit an inject: pointer leads to what in it does not.
func misplaced(pointer string) *Error {
	return &Error{Code: addonauth.CodeInjectInvalid, Value: pointer}
}

// FieldError is a request that is not of the contract's form, whatever the installation: the API
// answers it as any other body with a wrong field.
type FieldError struct {
	Field string // of the request, as Request names it in JSON
	Code  string
}

// The codes of a FieldError.
const (
	FieldEnum      = "enum"         // none of the values the field takes
	FieldRange     = "range"        // a number out of its limits
	FieldTooMany   = "too_many"     // more items than the contract lets
	FieldDuplicate = "duplicate"    // the same item twice
	FieldURL       = "url"          // no address, or one with a user, a fragment or a wrong port
	FieldName      = "header_name"  // no name of a header
	FieldValue     = "header_value" // a value with a control character
	FieldConflict  = "conflict"     // one field or another, not both: body and body_base64, for one
	FieldRequired  = "required"     // a field the request cannot do without
)

func (e *FieldError) Error() string { return "netfetch: " + e.Field + ": " + e.Code }
