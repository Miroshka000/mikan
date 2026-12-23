package main

import (
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// apiError is an RFC 9457 problem of the addon API (the addons-v3/reference/errors docs): detail holds the
// machine code from spec/addons/errors.yaml, hint is for a human.
type apiError struct {
	Status int    `json:"status"`
	Code   string `json:"detail"`
	Hint   string `json:"hint"`
	Errors []struct {
		Value string `json:"value"`
	} `json:"errors"`

	retryAfter time.Duration
}

func (e *apiError) Error() string {
	msg := fmt.Sprintf("panel %d %s", e.Status, e.Code)
	if e.Code == "scope_denied" && len(e.Errors) > 0 {
		msg += " (" + e.Errors[0].Value + ")"
	}
	if e.Hint != "" {
		msg += ": " + e.Hint
	}
	return msg
}

// Codes with retry: true in errors.yaml. Everything else needs a change by the
// author or the admin, so repeating the request only burns the rate limit. A 403
// never passes: budget_exhausted comes with it when the admin gave no budget.
var retryableCodes = map[string]bool{
	"token_expired":           true,
	"idempotency_in_progress": true,
	"rate_limited":            true,
	"budget_exhausted":        true,
}

// Codes after which the installation cannot work until the admin acts (the addons-v3/runtime docs):
// the process exits and the admin sees the reason.
var fatalCodes = map[string]bool{
	"bootstrap_invalid": true,
	"not_approved":      true,
	"grant_suspended":   true,
	"grant_digest":      true,
	"epoch_stale":       true,
	"api_unsupported":   true,
	"protocol_removed":  true,
	"wrong_listener":    true,
}

func (e *apiError) retryable() bool {
	return (retryableCodes[e.Code] && e.Status != http.StatusForbidden) || e.Status >= http.StatusInternalServerError
}

func (e *apiError) fatal() bool { return fatalCodes[e.Code] }

// parseRetryAfter reads the delay-seconds form only: the panel sends seconds
// with 429 (the addons-v3/runtime docs), and an HTTP date would mean clock skew between containers.
func parseRetryAfter(h http.Header) time.Duration {
	secs, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || secs < 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}
