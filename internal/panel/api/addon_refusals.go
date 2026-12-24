package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"
	"github.com/danielgtaylor/huma/v2"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3index"
	"mikan/internal/panel/addons/v3trust"
)

// featureAddonsV3 is the capability of a host that runs addons v3 (host_features.yaml), which
// host_outdated names.
const featureAddonsV3 = "addons-v3"

// hostUnknownRetry is how long the admin waits for the host to report: the panel looks at its files
// every two seconds.
const hostUnknownRetry = 3 * time.Second

// migrationPendingRetry is how long the admin waits for the addons of before v3 to be moved, which takes
// seconds once the host has put its plan there.
const migrationPendingRetry = 10 * time.Second

// suspensionCodes are the codes of a build a verdict of the trust scanner holds back (Р34, §2.7); any
// other suspension is grant_suspended.
var suspensionCodes = map[v3auth.SuspendReason]addonauth.Code{
	v3auth.SuspendRevoked:    addonauth.CodeAddonRevoked,
	v3auth.SuspendOutdated:   addonauth.CodeVersionUnsafe,
	v3auth.SuspendKeyRevoked: addonauth.CodePublisherRevoked,
}

// giveRefusal is the status and the code the admin's API refuses a change of a grant or of an
// installation with for err, 0 and "" for an error that is no refusal.
func giveRefusal(err error) (status int, code string) {
	var refused *spec.InstallError
	var suspended *v3auth.SuspendedError
	var state *v3auth.StateError
	switch {
	case errors.Is(err, v3auth.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, v3auth.ErrStale):
		return http.StatusConflict, string(addonauth.CodePermissionsChanged)
	case errors.Is(err, v3auth.ErrNotOffered):
		return http.StatusConflict, "scope_not_offered"
	case errors.Is(err, v3auth.ErrDevModeOff):
		return http.StatusConflict, "dev_mode_off"
	case errors.Is(err, v3auth.ErrSegmentWanted):
		return http.StatusConflict, "segment_required"
	case errors.Is(err, v3auth.ErrExclusive):
		return http.StatusConflict, "scope_exclusive"
	case errors.Is(err, v3auth.ErrNeedsScope):
		return http.StatusConflict, "scope_needs_another"
	case errors.Is(err, v3auth.ErrSlotsDiffer), errors.Is(err, v3auth.ErrUpdateWaits):
		return http.StatusConflict, "update_waiting"
	case errors.Is(err, v3auth.ErrHostUnknown):
		return http.StatusConflict, string(addonauth.CodeHostUnknown)
	case errors.Is(err, v3auth.ErrMigrationPending):
		return http.StatusConflict, string(addonauth.CodeMigrationPending)
	case errors.Is(err, v3auth.ErrHostOutdated):
		return http.StatusConflict, string(addonauth.CodeHostOutdated)
	case errors.As(err, &state):
		return http.StatusConflict, "addon_state"
	case errors.As(err, &suspended):
		if verdict, ok := suspensionCodes[suspended.Reason]; ok {
			return http.StatusConflict, string(verdict)
		}
		return http.StatusConflict, string(addonauth.CodeGrantSuspended)
	case errors.As(err, &refused):
		return spec.Errors[refused.Code].Status, refused.Code
	}
	return 0, ""
}

// answerRefusal is err as the admin's API answers it: a refusal of giveRefusal with its status and
// what it is about in errors[0].value, a choice the grant does not take as 422 at its field, any other
// error as it is.
func answerRefusal(err error) error {
	var choice *v3auth.EditError
	if errors.As(err, &choice) {
		return fieldErr("body."+choice.Field, choice.Code)
	}
	status, code := giveRefusal(err)
	if status == 0 {
		return err
	}
	var details []error
	if value := refusalValue(err); value != "" {
		details = append(details, &huma.ErrorDetail{Location: spec.Errors[code].Value, Message: code, Value: value})
	}
	answer := huma.NewError(status, code, details...)
	if wait := refusalRetry(code); wait > 0 {
		return huma.ErrorWithHeaders(answer, http.Header{"Retry-After": {strconv.Itoa(int(wait.Seconds()))}})
	}
	return answer
}

// refusalRetry is when a request refused with code is worth another try, 0 for never by itself.
func refusalRetry(code string) time.Duration {
	switch code {
	case string(addonauth.CodeHostUnknown):
		return hostUnknownRetry
	case string(addonauth.CodeMigrationPending):
		return migrationPendingRetry
	case v3trust.CodeCatalogStale:
		return v3index.RetryAfter
	}
	return 0
}

// refusalValue is what a refusal is about: why the grant is suspended, the state of the installation,
// what of a manifest is refused, the capability the host lacks. "" for nothing to name.
func refusalValue(err error) string {
	var refused *spec.InstallError
	var suspended *v3auth.SuspendedError
	var state *v3auth.StateError
	switch {
	case errors.As(err, &suspended):
		if _, verdict := suspensionCodes[suspended.Reason]; !verdict {
			return string(suspended.Reason)
		}
	case errors.As(err, &state):
		return string(state.State)
	case errors.As(err, &refused):
		return refused.Value
	case errors.Is(err, v3auth.ErrHostOutdated):
		return featureAddonsV3
	}
	return ""
}
