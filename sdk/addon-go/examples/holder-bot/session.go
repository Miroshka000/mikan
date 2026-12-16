package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const (
	sessionPath  = "/api/v1/addon/session"
	sdkName      = "holder-bot-example/0.1.0"
	addonAPIWant = "3.0"
	// The SDK renews at 2/3 of the token lifetime (the addons-v3/runtime docs), so a slow request
	// started just before renewal still finishes with a live token.
	renewFraction = 2.0 / 3.0
)

// handshakeReply keeps only what the example uses from the addons-v3/runtime docs.
type handshakeReply struct {
	Token     string `json:"token"`
	ExpiresIn int    `json:"expires_in"`
	AddonAPI  string `json:"addon_api"`
	Addon     struct {
		IID   string `json:"iid"`
		Epoch int    `json:"epoch"`
	} `json:"addon"`
	Inbox struct {
		MaxWaitMS int `json:"max_wait_ms"`
	} `json:"inbox"`
}

// session holds the mat_ access token. The bootstrap mab_ never leaves this
// type and is only sent to POST /api/v1/addon/session.
type session struct {
	base      string
	client    *http.Client
	bootstrap string
	identity  manifestIdentity

	mu       sync.Mutex
	token    string
	renewAt  time.Time
	maxWait  time.Duration
	inflight chan struct{} // closed when the running handshake ends
	lastErr  error
}

func newSession(base string, client *http.Client, bootstrap string, id manifestIdentity) *session {
	return &session{base: base, client: client, bootstrap: bootstrap, identity: id}
}

// current returns a live token, renewing it when 2/3 of its life has passed.
func (s *session) current(ctx context.Context) (string, error) {
	s.mu.Lock()
	token, renewAt := s.token, s.renewAt
	s.mu.Unlock()
	if token != "" && time.Now().Before(renewAt) {
		return token, nil
	}
	if err := s.renew(ctx); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token, nil
}

// expire forces the next current() to renew, after a 401 token_expired.
func (s *session) expire() {
	s.mu.Lock()
	s.renewAt = time.Time{}
	s.mu.Unlock()
}

func (s *session) pollWait() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.maxWait
}

// renew runs one handshake at a time. The panel keeps at most two live mat_
// per installation and epoch (the addons-v3/runtime docs), so parallel renewals from several loops
// would revoke tokens still in use. The mutex is never held over the network.
func (s *session) renew(ctx context.Context) error {
	s.mu.Lock()
	if wait := s.inflight; wait != nil {
		s.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.lastErr
	}
	done := make(chan struct{})
	s.inflight = done
	s.mu.Unlock()

	reply, err := s.handshake(ctx)

	s.mu.Lock()
	s.lastErr = err
	if err == nil {
		s.apply(reply)
	}
	s.inflight = nil
	s.mu.Unlock()
	close(done)
	return err
}

func (s *session) apply(r handshakeReply) {
	lifetime := time.Duration(r.ExpiresIn) * time.Second
	s.token = r.Token
	s.renewAt = time.Now().Add(time.Duration(float64(lifetime) * renewFraction))
	s.maxWait = time.Duration(r.Inbox.MaxWaitMS) * time.Millisecond
}

func (s *session) handshake(ctx context.Context) (handshakeReply, error) {
	var reply handshakeReply
	body, err := json.Marshal(map[string]any{
		"sdk":       sdkName,
		"addon_api": []string{addonAPIWant},
		"ref":       s.identity.Ref,
		"version":   s.identity.Version,
		"features":  []string{},
	})
	if err != nil {
		return reply, fmt.Errorf("handshake body: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.base+sessionPath, bytes.NewReader(body))
	if err != nil {
		return reply, fmt.Errorf("handshake request: %w", err)
	}
	req.Header.Set("Authorization", "Bootstrap "+s.bootstrap)
	req.Header.Set("Content-Type", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return reply, fmt.Errorf("handshake: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return reply, fmt.Errorf("handshake reply: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return reply, decodeProblem(resp, raw)
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return reply, fmt.Errorf("handshake reply: %w", err)
	}
	if reply.Token == "" || reply.ExpiresIn <= 0 {
		return reply, fmt.Errorf("handshake reply: no token or lifetime")
	}
	return reply, nil
}
