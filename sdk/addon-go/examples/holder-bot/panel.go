package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const (
	// Request bodies are capped at 1 MiB (the addons-v3/runtime docs); replies are read with the same cap.
	maxBodyBytes = 1 << 20
	maxAttempts  = 4
	// An interactive reply that waits longer than this is useless to the
	// subscriber, so a longer Retry-After (a spent daily budget) is an error.
	maxRetryWait = 10 * time.Second
	baseBackoff  = 500 * time.Millisecond
)

// panelRequest is one call to the addons listener.
type panelRequest struct {
	method      string
	path        string
	body        any
	interaction string // itx_ for /api/v1/accounts/** (the addons-v3/runtime docs)
	idemKey     string // required on mutations (the addons-v3/runtime docs); kept across retries
}

// panelClient calls /api/v1 on the addons listener. It talks to the panel
// directly: the egress proxy refuses panel addresses (the addons-v3/proxy docs).
type panelClient struct {
	base    string
	http    *http.Client
	session *session
}

func newPanelClient(base string, client *http.Client, s *session) *panelClient {
	return &panelClient{base: base, http: client, session: s}
}

// do sends the request with retries. The same Idempotency-Key goes with every
// attempt, so a retried mutation is answered from the panel's stored reply.
func (c *panelClient) do(ctx context.Context, req panelRequest, out any) error {
	var lastErr error
	for attempt := range maxAttempts {
		err := c.once(ctx, req, out)
		if err == nil {
			return nil
		}
		lastErr = err
		wait, ok := retryDelay(err, attempt)
		if !ok {
			return err
		}
		if err := sleepCtx(ctx, wait); err != nil {
			return err
		}
	}
	return fmt.Errorf("%s %s: gave up after %d attempts: %w", req.method, req.path, maxAttempts, lastErr)
}

// retryDelay says whether and how long to wait before the next attempt.
func retryDelay(err error, attempt int) (time.Duration, bool) {
	var problem *apiError
	if !errors.As(err, &problem) {
		// Network errors: the panel may be restarting; mutations are safe to repeat.
		return backoff(attempt), !errors.Is(err, context.Canceled)
	}
	if !problem.retryable() {
		return 0, false
	}
	if problem.Code == "token_expired" {
		return 0, true
	}
	wait := max(problem.retryAfter, backoff(attempt))
	return wait, wait <= maxRetryWait
}

func backoff(attempt int) time.Duration { return baseBackoff << attempt }

func (c *panelClient) once(ctx context.Context, req panelRequest, out any) error {
	httpReq, err := c.build(ctx, req)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return fmt.Errorf("%s %s: %w", req.method, req.path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return fmt.Errorf("%s %s: read reply: %w", req.method, req.path, err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		problem := decodeProblem(resp, raw)
		if problem.Code == "token_expired" || problem.Code == "unauthorized" {
			c.session.expire()
		}
		return problem
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	// Unknown fields are accepted on purpose: 3.x adds fields without a new
	// major version (the addons-v3/examples docs), and an example must keep working on newer panels.
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s: decode reply: %w", req.method, req.path, err)
	}
	return nil
}

func (c *panelClient) build(ctx context.Context, req panelRequest) (*http.Request, error) {
	var body io.Reader
	if req.body != nil {
		raw, err := json.Marshal(req.body)
		if err != nil {
			return nil, fmt.Errorf("%s %s: encode body: %w", req.method, req.path, err)
		}
		body = bytes.NewReader(raw)
	}
	httpReq, err := http.NewRequestWithContext(ctx, req.method, c.base+req.path, body)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", req.method, req.path, err)
	}
	token, err := c.session.current(ctx)
	if err != nil {
		return nil, fmt.Errorf("session: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	if req.body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if req.interaction != "" {
		httpReq.Header.Set("Mikan-Interaction", req.interaction)
	}
	if req.idemKey != "" {
		httpReq.Header.Set("Idempotency-Key", req.idemKey)
	}
	return httpReq, nil
}

// decodeProblem turns a non-2xx reply into *apiError even when the body is not
// a problem document (a proxy in between, an old panel).
func decodeProblem(resp *http.Response, raw []byte) *apiError {
	problem := &apiError{Status: resp.StatusCode}
	if err := json.Unmarshal(raw, problem); err != nil || problem.Code == "" {
		problem.Code = http.StatusText(resp.StatusCode)
	}
	problem.Status = resp.StatusCode
	problem.retryAfter = parseRetryAfter(resp.Header)
	return problem
}

func sleepCtx(ctx context.Context, d time.Duration) error {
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
