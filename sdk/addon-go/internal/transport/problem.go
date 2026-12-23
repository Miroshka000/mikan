package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"syscall"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
)

// Problem is a refusal of the panel, a problem of RFC 9457: Code is its detail when that is a
// code of errors.yaml or of a later panel, "" for a refusal without one.
type Problem struct {
	Status     int
	Code       string
	Title      string
	Hint       string
	Errors     []Detail
	RetryAfter time.Duration
	// Attempt is which attempt of the call was refused, from 1.
	Attempt int
	// Answer is the refusal as it came: the relay passes it on.
	Answer Response
}

// Detail is one entry of a problem's errors.
type Detail struct {
	Location string `json:"location"`
	Message  string `json:"message"`
	Value    any    `json:"value"`
}

func (p *Problem) Error() string {
	msg := "the panel answered " + strconv.Itoa(p.Status)
	if p.Code != "" {
		msg += " " + p.Code
	}
	if p.Hint != "" {
		msg += ": " + p.Hint
	}
	return msg
}

// Passes tells a refusal the same request may be spared later without a change by the author or
// the admin: what errors.yaml says of the code, and of a refusal without a known one its status.
// A 403 never passes: budget_exhausted comes with it for a cap only the admin raises.
func Passes(status int, code string) bool {
	if status == http.StatusForbidden {
		return false
	}
	if passes, known := contract.Codes[code]; known {
		return passes
	}
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return true
	}
	return status >= http.StatusInternalServerError
}

// codePattern is what a code looks like; the detail of a refusal without one is a sentence.
var codePattern = regexp.MustCompile(contract.CodePattern)

// problemOf reads a refusal, whether or not its body is a problem: something between the addon
// and the panel may have answered.
func problemOf(status int, h http.Header, body []byte) *Problem {
	var doc struct {
		Title  string   `json:"title"`
		Detail string   `json:"detail"`
		Hint   string   `json:"hint"`
		Errors []Detail `json:"errors"`
	}
	p := &Problem{Status: status, RetryAfter: RetryAfter(h), Answer: Response{Status: status, Header: h, Body: body}}
	if json.Unmarshal(body, &doc) != nil {
		return p
	}
	p.Title, p.Hint, p.Errors = doc.Title, doc.Hint, doc.Errors
	if codePattern.MatchString(doc.Detail) {
		p.Code = doc.Detail
	}
	return p
}

// maxRetryAfter bounds what a Retry-After may ask, so that the seconds fit a duration.
const maxRetryAfter = 7 * 24 * time.Hour

// RetryAfter reads the seconds of Retry-After, the only form the panel sends.
func RetryAfter(h http.Header) time.Duration {
	seconds, err := strconv.ParseInt(h.Get("Retry-After"), 10, 64)
	if err != nil || seconds < 0 {
		return 0
	}
	return time.Duration(min(seconds, int64(maxRetryAfter/time.Second))) * time.Second
}

// Broken is a request without a whole answer: no connection, a cut one, a timeout. The panel may
// have acted on it, unless it was Unsent. It does not carry the error of net/http, which names
// the address of the panel.
type Broken struct {
	Reason string
	Unsent bool
	cause  error // of the context alone
}

func (b *Broken) Error() string { return "no answer of the panel: " + b.Reason }

// Unwrap gives context.Canceled or context.DeadlineExceeded when the caller's context ended it.
func (b *Broken) Unwrap() error { return b.cause }

// broken is what err of net/http means, without the address in it.
func broken(ctx context.Context, err error) *Broken {
	b := &Broken{Reason: "the connection broke"}
	var op *net.OpError
	b.Unsent = errors.As(err, &op) && op.Op == "dial"
	var errno syscall.Errno
	var timeout net.Error
	switch {
	case ctx.Err() != nil:
		b.Reason, b.cause = ctx.Err().Error(), ctx.Err()
	case errors.As(err, &timeout) && timeout.Timeout():
		b.Reason = "timeout"
	case errors.As(err, &errno):
		b.Reason = errno.Error()
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		b.Reason = "the answer is cut"
	}
	return b
}

// errTooLarge is an answer over answerMax: nothing of it is used.
var errTooLarge = fmt.Errorf("the panel's answer is over %d MiB", answerMax>>20)
