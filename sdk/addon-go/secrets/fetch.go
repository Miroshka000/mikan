package secrets

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

const (
	// bodyMax is more than the panel takes for a request with all that is around it.
	bodyMax = 1 << 20
	// fetchMax is the longest the panel waits for a host (egress.yaml, net_fetch).
	fetchMax = 30 * time.Second
	// wayBack is what a fetch leaves of its context for the panel's answer to arrive.
	wayBack = 500 * time.Millisecond
)

type fetchRequest struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      string            `json:"body,omitempty"`
	Base64    []byte            `json:"body_base64,omitempty"`
	Secrets   []string          `json:"secrets,omitempty"`
	TimeoutMS int64             `json:"timeout_ms,omitempty"`
}

type fetchAnswer struct {
	Status  int                 `json:"status"`
	Headers map[string][]string `json:"headers"`
	Body    string              `json:"body"`
	Base64  []byte              `json:"body_base64"`
}

// Fetch has the panel send req to a host of the manifest's egress with the secrets named, each in
// the place its inject says. Whatever the host answers is a response, a redirect too: the panel
// follows none. The values of the secrets are cut out of it. The error is of the panel, such as
// egress_denied, secret_unset with the secret's name in Errors[0].Message, or fetch_timeout.
//
// The panel waits for the host for as long as the context of the handler or of req lets, 30 seconds
// at most. It never repeats a request, and neither does Fetch.
func (r Refs) Fetch(req *http.Request, names ...string) (*http.Response, error) {
	ctx, cancel := r.within(req.Context())
	defer cancel()
	asked, err := requestOf(req)
	if err != nil {
		return nil, err
	}
	asked.Secrets, asked.TimeoutMS = names, patience(ctx)
	var answer fetchAnswer
	if err := r.client.Do(ctx, opFetch, api.Request{Body: asked}, &answer); err != nil {
		return nil, err
	}
	return answer.response(req), nil
}

func requestOf(req *http.Request) (*fetchRequest, error) {
	asked := &fetchRequest{Method: req.Method, URL: req.URL.String(), Headers: map[string]string{}}
	if asked.Method == "" {
		asked.Method = http.MethodGet
	}
	for name, values := range req.Header {
		asked.Headers[name] = strings.Join(values, ", ")
	}
	if req.Body == nil {
		return asked, nil
	}
	defer req.Body.Close()
	body, err := io.ReadAll(io.LimitReader(req.Body, bodyMax+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("the body of the request: %w", err)
	case len(body) > bodyMax:
		return nil, errors.New("the body of the request is over a mebibyte, the most the panel sends")
	case utf8.Valid(body):
		asked.Body = string(body)
	default:
		asked.Base64 = body
	}
	return asked, nil
}

// patience is timeout_ms for ctx: the longest there is when nothing bounds it.
func patience(ctx context.Context) int64 {
	at, bounded := ctx.Deadline()
	if !bounded {
		return fetchMax.Milliseconds()
	}
	return max(min(time.Until(at)-wayBack, fetchMax).Milliseconds(), 1)
}

func (a *fetchAnswer) response(req *http.Request) *http.Response {
	body := a.Base64
	if body == nil {
		body = []byte(a.Body)
	}
	header := http.Header{}
	for name, values := range a.Headers {
		header[http.CanonicalHeaderKey(name)] = values
	}
	return &http.Response{Status: fmt.Sprintf("%d %s", a.Status, http.StatusText(a.Status)), StatusCode: a.Status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: header, Request: req,
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}
}
