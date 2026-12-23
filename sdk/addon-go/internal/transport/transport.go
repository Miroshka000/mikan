package transport

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

// fetchOperation is net/fetch, of which the panel takes contract.NetFetchConcurrent at once.
const fetchOperation = "fetch-addon-net"

// tokensPerAttempt is how many tokens one attempt may try: the one it had, the one that came
// meanwhile, and the one it asked for itself.
const tokensPerAttempt = 3

// Rate is how the panel counts a call (addon_api.yaml, rate).
type Rate string

// The calls that never count in mutations, whatever their method.
const (
	RateProtocol Rate = "protocol" // of the protocol itself: a poll, an answer, an ack
	RateRead     Rate = "read"     // changes nothing in the panel, such as net/fetch
)

// Call is a request to the panel. Path is escaped and carries the query.
type Call struct {
	Op           string // operationId
	Method, Path string
	Header       http.Header
	Body         []byte
	ContentType  string
	Rate         Rate
	// Repeat: the call may go again after a break or a 5xx.
	Repeat bool
	// Attempts is how many times it goes at most, 5 when zero, UntilDeadline without a bound.
	Attempts int
	// Timeout bounds one attempt, a minute when zero.
	Timeout time.Duration
}

func (c *Call) mutates() bool {
	return c.Rate == "" && c.Method != http.MethodGet && c.Method != http.MethodHead
}

// Session is what a call needs of the session with the panel (package session).
type Session interface {
	// Token is the token in force, once there is one.
	Token(ctx context.Context) (redact.Secret, error)
	// Renew has another token than used in force, or tells why there is none.
	Renew(ctx context.Context, used redact.Secret) error
	// Refused tells the session of a refusal that ends it, such as a suspended grant.
	Refused(p *Problem)
	Limits() Limits
}

// Transport sends the calls of an addon. It is safe for concurrent use.
type Transport struct {
	http    *HTTP
	session Session
	limiter limiter
	fetches chan struct{}
}

// New sends over h with the tokens and the rate of s.
func New(h *HTTP, s Session) *Transport {
	return &Transport{http: h, session: s, fetches: make(chan struct{}, contract.NetFetchConcurrent)}
}

// Do sends c and repeats it as c allows. The error is a *Problem, a *Broken, or what ended the
// session or ctx.
func (t *Transport) Do(ctx context.Context, c *Call) (*Response, error) {
	if c.Op == fetchOperation {
		select {
		case t.fetches <- struct{}{}:
			defer func() { <-t.fetches }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	pauses := Backoff{Max: maxRetryWait}
	for attempt := 1; ; attempt++ {
		resp, err := t.attempt(ctx, c)
		if err == nil {
			return resp, nil
		}
		var p *Problem
		if errors.As(err, &p) {
			p.Attempt = attempt
		}
		pause, again := pauseBefore(ctx, c, err, attempt, &pauses)
		if !again || Sleep(ctx, pause) != nil {
			return nil, err
		}
	}
}

// attempt is one attempt of c with a token the panel takes: a refused token means that the call
// was not looked at, so whatever it is, it goes again with the next one.
func (t *Transport) attempt(ctx context.Context, c *Call) (*Response, error) {
	var refused error
	for range tokensPerAttempt {
		token, err := t.session.Token(ctx)
		if err != nil {
			return nil, err
		}
		if err := t.limiter.wait(ctx, t.session.Limits(), c.Rate == RateProtocol, c.mutates()); err != nil {
			return nil, err
		}
		resp, err := t.http.Send(ctx, c, schemeBearer, token)
		var p *Problem
		if !errors.As(err, &p) {
			return resp, err
		}
		if !staleToken(p) {
			t.session.Refused(p)
			return nil, err
		}
		refused = err
		if err := t.session.Renew(ctx, token); err != nil {
			return nil, err
		}
	}
	return nil, refused
}

// staleToken tells the refusals of the token rather than of the call.
func staleToken(p *Problem) bool {
	switch addonauth.Code(p.Code) {
	case addonauth.CodeUnauthorized, addonauth.CodeTokenExpired, addonauth.CodeEpochStale:
		return true
	}
	return p.Status == http.StatusUnauthorized && p.Code == ""
}
