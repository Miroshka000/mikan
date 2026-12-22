package v3auth

import (
	"errors"
	"time"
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
