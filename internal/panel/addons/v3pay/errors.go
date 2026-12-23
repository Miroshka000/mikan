package v3pay

import "errors"

// The codes the panel gives itself (points.yaml, payment.provider: errors by panel); any other is the
// adapter's own.
const (
	CodeUnavailable  = "addon_unavailable"
	CodeTimeout      = "addon_timeout"
	CodeBadAnswer    = "adapter_bad_answer"
	CodeCheckoutHost = "checkout_host_denied"
)

var (
	// ErrNoMethod: the installation is no payment method of protocol v3, or its build in force is none.
	ErrNoMethod = errors.New("v3pay: no such payment method")
	// ErrBodyTooLarge: a notification's body is over WebhookBodyMax (413).
	ErrBodyTooLarge = errors.New("v3pay: the notification's body is too large")
	// ErrTooManyHeaders: a notification has more headers than its item takes (400).
	ErrTooManyHeaders = errors.New("v3pay: the notification has too many headers")
)

// Error is a method that failed an item, or did not take it. Its text is for the log: it has no
// secret, and nothing of the buyer's.
type Error struct {
	// Code is short and free of secrets: the payment keeps it for the admin.
	Code string
	// Retry: the method does not answer now, and may later; false is a refusal.
	Retry bool
	// host is where the page of the payment was, of CodeCheckoutHost.
	host  string
	cause error
}

func (e *Error) Error() string {
	text := "v3pay: " + e.Code
	if e.cause != nil {
		text += ": " + e.cause.Error()
	}
	return text
}

func (e *Error) Unwrap() error { return e.cause }

// badAnswer is an answer that is not of the form of the contract. It names what is wrong and never
// the value, which is the adapter's.
func badAnswer(what string) error {
	return &Error{Code: CodeBadAnswer, Retry: true, cause: errors.New(what)}
}
