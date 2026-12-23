package v3auth

import (
	"errors"
	"time"

	"mikan/internal/panel/addons/spec"
)

// DevModeTerm is how long the owner's developer mode lasts from when the admin turned it on or
// extended it last (§2.8). Migration 0105 stores no longer one.
const DevModeTerm = 7 * 24 * time.Hour

// Refusals of the owner's developer mode (§2.8), which the admin's API answers.
var (
	// ErrNoTOTP: the admin has no 2FA, and the mode takes a code of it (403 totp_required).
	ErrNoTOTP = errors.New("v3auth: the developer mode takes 2FA")
	// ErrDevModeOff: an approval in the mode by an admin whose mode is off: he never turned it on,
	// or it ended before the approval committed.
	ErrDevModeOff = errors.New("v3auth: the developer mode of the admin is off")
)

// DevModeChange is a turn of the developer mode of an admin (§2.8), with who makes it for the
// journal.
type DevModeChange struct {
	// Admin and Login are whose mode it is.
	Admin int64
	Login string
	// By is who turns it: the admin himself, or 0 for the server's console, which turns it off
	// alone. IP is his address, "" for the console.
	By int64
	IP string
	// TOTPOff: the mode ends with the admin's 2FA rather than by his own word.
	TOTPOff bool
}

// OutlivesDevMode says whether g, a grant of inst the admin narrowed in the developer mode it was
// approved in, holds nothing of the mode any more (§2.8) by body, the manifest it was approved with:
// such a grant works on when the mode ends. One whose mode ended by now does not, as a new approval
// alone brings it back (DevEnded), and neither does one whose manifest this panel no longer takes,
// which leaves unsaid what of it is the mode's.
func (g GrantRecord) OutlivesDevMode(inst Install, body []byte, now time.Time) (bool, error) {
	if g.DevEnded(now) {
		return false, nil
	}
	inst.Grant = &g
	offers, err := OffersOf(inst, body, time.Time{})
	var refused *spec.InstallError
	switch {
	case errors.As(err, &refused):
		return false, nil
	case err != nil:
		return false, err
	}
	return !offers.checked.NeedsDevMode(offers.held(), offers.tier), nil
}
