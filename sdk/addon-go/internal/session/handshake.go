package session

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/internal/contract"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/redact"
	"github.com/Miroshka000/mikan/sdk/addon-go/internal/transport"
)

const (
	sessionPath      = "/api/v1/addon/session"
	handshakeTimeout = 15 * time.Second
)

// errBadAnswer is a 200 that is no handshake: something between the addon and the panel answered.
var errBadAnswer = errors.New("the answer to the handshake has no token in it")

type handshakeRequest struct {
	SDK      string   `json:"sdk"`
	AddonAPI []string `json:"addon_api"`
	Ref      string   `json:"ref,omitempty"`
	Version  string   `json:"version,omitempty"`
	UIBundle string   `json:"ui_bundle,omitempty"`
	Features []string `json:"features"`
}

type handshakeAnswer struct {
	Token     string           `json:"token"`
	ExpiresIn int64            `json:"expires_in"`
	AddonAPI  string           `json:"addon_api"`
	Addon     Addon            `json:"addon"`
	Features  []string         `json:"features"`
	Grant     Grant            `json:"grant"`
	Limits    transport.Limits `json:"limits"`
	Inbox     struct {
		Lanes     []string `json:"lanes"`
		MaxWaitMS int64    `json:"max_wait_ms"`
	} `json:"inbox"`
	UIBundle *struct {
		Have bool `json:"have"`
	} `json:"ui_bundle"`
	Deprecations []Deprecation `json:"deprecations"`
}

// tokenLifeMax bounds expires_in, so that it fits a duration; the panel gives 15 minutes.
const tokenLifeMax = 24 * time.Hour

// life is how long the token lives.
func (a *handshakeAnswer) life() time.Duration {
	return time.Duration(min(a.ExpiresIn, int64(tokenLifeMax/time.Second))) * time.Second
}

func (a *handshakeAnswer) state() *State {
	return &State{AddonAPI: a.AddonAPI, Addon: a.Addon, Features: a.Features, Grant: a.Grant, Limits: a.Limits,
		Lanes: a.Inbox.Lanes, MaxWait: time.Duration(min(a.Inbox.MaxWaitMS, contract.PollWaitMaxMS)) * time.Millisecond,
		WantsBundle: a.UIBundle != nil && !a.UIBundle.Have, Deprecations: a.Deprecations}
}

// handshake is one handshake with the given bootstrap.
func (s *Session) handshake(ctx context.Context, bootstrap redact.Secret) (*handshakeAnswer, error) {
	body, err := json.Marshal(handshakeRequest{SDK: s.config.SDK, AddonAPI: contract.AddonAPIVersions, Ref: s.config.Ref,
		Version: s.config.Version, UIBundle: s.config.UIBundle, Features: append([]string{}, s.config.Features...)})
	if err != nil {
		return nil, err
	}
	resp, err := s.http.Send(ctx, &transport.Call{Method: http.MethodPost, Path: sessionPath, Body: body,
		ContentType: "application/json", Timeout: handshakeTimeout}, transport.SchemeBootstrap, bootstrap)
	if err != nil {
		return nil, err
	}
	var answer handshakeAnswer
	if json.Unmarshal(resp.Body, &answer) != nil || answer.Token == "" || answer.ExpiresIn <= 0 {
		return nil, errBadAnswer
	}
	return &answer, nil
}
