package transport

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
)

const (
	backoffFirst = 500 * time.Millisecond
	// maxRetryWait is the longest a call waits before a repeat: past it the caller decides.
	maxRetryWait    = 10 * time.Second
	defaultAttempts = 5
)

// UntilDeadline is Call.Attempts of a call repeated until its context ends.
const UntilDeadline = -1

// Backoff is a pause that doubles from half a second to Max.
type Backoff struct {
	Max  time.Duration
	next time.Duration
}

// Next is the pause after one more failure.
func (b *Backoff) Next() time.Duration {
	pause := min(max(b.next, backoffFirst), b.Max)
	b.next = 2 * pause
	return pause
}

// Reset is for a success.
func (b *Backoff) Reset() { b.next = 0 }

// Sleep waits for d or the end of ctx, whose error it gives.
func Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// pauseBefore is how long to wait before c goes again after err; false: it does not go again.
func pauseBefore(ctx context.Context, c *Call, err error, attempt int, b *Backoff) (time.Duration, bool) {
	attempts := c.Attempts
	if attempts == 0 {
		attempts = defaultAttempts
	}
	if ctx.Err() != nil || (attempts != UntilDeadline && attempt >= attempts) || !mayRepeat(c, err) {
		return 0, false
	}
	pause := b.Next()
	var p *Problem
	if errors.As(err, &p) {
		pause = max(pause, p.RetryAfter)
	}
	if pause > maxRetryWait {
		return 0, false
	}
	if deadline, ok := ctx.Deadline(); ok && time.Now().Add(pause).After(deadline) {
		return 0, false
	}
	return pause, true
}

// The conditions of a write of the KV.
const (
	headerIfMatch = "If-Match"
	queryIfAbsent = "if_absent"
)

// Harmless tells a call that may go again when nobody knows whether the panel did it (Call.Repeat):
// a read, one with an Idempotency-Key the operation takes, one of the protocol, and a write that
// sets the same value whatever was before. A counter would count twice, and a conditional write
// would refuse what it wrote itself.
func Harmless(method string, rate Rate, keyed bool, h http.Header, query url.Values) bool {
	switch {
	case keyed, rate == RateProtocol:
		return true
	case method == http.MethodGet, method == http.MethodHead:
		return true
	case method == http.MethodPut, method == http.MethodDelete:
		return h.Get(headerIfMatch) == "" && !query.Has(queryIfAbsent)
	}
	return false
}

// mayRepeat tells a failure after which c may go again. What the panel refused by its rate it has
// not done, so that goes for every call; after a break or a 5xx it may have acted, and only a
// call harmless to repeat goes again. A payment provider that did not answer the panel is not asked
// again at once: each time would be one more payment of the panel and one more invoice of the provider.
func mayRepeat(c *Call, err error) bool {
	var p *Problem
	if errors.As(err, &p) {
		if p.Code == string(addonauth.CodePaymentUnavailable) {
			return false
		}
		return p.Status == http.StatusTooManyRequests || (c.Repeat && Passes(p.Status, p.Code))
	}
	var b *Broken
	return c.Repeat && errors.As(err, &b)
}
