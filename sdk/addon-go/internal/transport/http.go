package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
)

const (
	// answerMax bounds an answer of the panel: a page of the KV alone carries a mebibyte of
	// values, and a cut one would be no JSON.
	answerMax = 16 << 20
	// attemptTimeout is how long one attempt may take unless its call says otherwise: net/fetch
	// answers in up to 30 seconds.
	attemptTimeout = time.Minute
	dialTimeout    = 5 * time.Second
	idleConns      = 16
	idleTimeout    = 90 * time.Second
)

// The schemes of Authorization.
const (
	SchemeBootstrap = "Bootstrap "
	schemeBearer    = "Bearer "
)

// HTTP sends one request to the addon listener of a panel.
type HTTP struct {
	base   string
	client *http.Client
}

// NewHTTP takes the address of the addon listener as MIKAN_API gives it, host:port or a URL. A nil
// rt is the real network. The address goes nowhere but into the requests.
func NewHTTP(address string, rt http.RoundTripper) (*HTTP, error) {
	base := strings.TrimRight(strings.TrimSpace(address), "/")
	if base != "" && !strings.Contains(base, "://") {
		base = "http://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("the address of the panel (MIKAN_API) is not host:port nor an http URL")
	}
	if rt == nil {
		// No Proxy: the egress proxy refuses the panel's address, and HTTPS_PROXY of the
		// container is for the hosts of egress alone.
		rt = &http.Transport{
			DialContext:         (&net.Dialer{Timeout: dialTimeout}).DialContext,
			MaxIdleConnsPerHost: idleConns,
			IdleConnTimeout:     idleTimeout,
		}
	}
	// The panel redirects nothing: whoever does would get the token.
	stay := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &HTTP{base: base, client: &http.Client{Transport: rt, CheckRedirect: stay}}, nil
}

// Response is a 2xx answer, read whole.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Send makes one attempt of c with a credential of the given scheme. The error is a *Problem, a
// *Broken or an answer too large to take.
func (h *HTTP) Send(ctx context.Context, c *Call, scheme string, credential redact.Secret) (*Response, error) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = attemptTimeout
	}
	attempt, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attempt, c.Method, h.base+c.Path, bytes.NewReader(c.Body))
	if err != nil {
		return nil, errors.New("the request is malformed: its method or path is not one of HTTP")
	}
	maps.Copy(req.Header, c.Header)
	req.Header.Set("Authorization", scheme+string(credential))
	req.Header.Set("Accept", "application/json")
	if c.ContentType != "" {
		req.Header.Set("Content-Type", c.ContentType)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, broken(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, answerMax+1))
	switch {
	case err != nil:
		return nil, broken(ctx, err)
	case len(body) > answerMax:
		return nil, errTooLarge
	case resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices:
		return nil, problemOf(resp.StatusCode, resp.Header, body)
	}
	return &Response{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}
