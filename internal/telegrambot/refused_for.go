package telegrambot

import (
	"errors"
	"net/http"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/Miroshka000/mikan/sdk/addon-go/api"
)

// The reasons of account_refused about a device and a link.
const (
	refusedUnbindOff       = "unbind_off"
	refusedUnbindCooldown  = "unbind_cooldown"
	refusedReissueOff      = "reissue_off"
	refusedReissueCooldown = "reissue_cooldown"
	refusedNotYours        = "not_yours"
)

// refusedFor is the reason of the panel's account_refused, "" for any other error.
func refusedFor(err error) string {
	var e *api.Error
	if !errors.As(err, &e) || e.Code != string(addonauth.CodeAccountRefused) || len(e.Errors) == 0 {
		return ""
	}
	reason, _ := e.Errors[0].Value.(string)
	return reason
}

// goneFor: what the button is about is no longer there, or is no longer the account's.
func goneFor(err error) bool {
	var e *api.Error
	return errors.As(err, &e) && e.Status == http.StatusNotFound || refusedFor(err) == refusedNotYours
}

// unknownEnd: the panel may have done what was asked for, and its answer is lost: it says so itself, or it
// did not answer at all.
func unknownEnd(err error) bool {
	if err == nil {
		return false
	}
	var e *api.Error
	if !errors.As(err, &e) {
		return !errors.Is(err, api.ErrScope) && !errors.Is(err, api.ErrUnsupported) && !errors.Is(err, api.ErrKey)
	}
	return e.Code == string(addonauth.CodeIdempotencyAnswerLost) || e.Code == "" && e.Status >= http.StatusInternalServerError
}
