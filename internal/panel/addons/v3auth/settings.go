package v3auth

import (
	"errors"
	"time"
)

// Verified is how the values of an installation's form were saved (§12.5), as its addon reads it
// (addon_api.yaml, get-addon-settings).
type Verified string

const (
	VerifiedOK        Verified = "ok"        // the addon took them
	VerifiedUnchecked Verified = "unchecked" // the addon said nothing of them
	VerifiedForced    Verified = "forced"    // the admin saved them over the addon's problems
)

// SavedSettings are what an admin saved in the form of an installation (§3.3). Rev 0: nothing yet,
// so there are no Values, and they are VerifiedUnchecked.
type SavedSettings struct {
	// Rev counts the saves.
	Rev int64
	// Values are by the field of the form, as encoding/json reads an object with UseNumber.
	Values map[string]any
	// GrantRev is the rev of the grant in force once the save was done: with it the admin approved
	// the hosts the values open.
	GrantRev int64
	Verified Verified
	// Problems are the addon's own that a forced save was over, none otherwise.
	Problems []AddonProblem
	SavedAt  time.Time
	// Enabled: the admin offers the payment method (§8.14). It is a switch beside the form: a save leaves
	// it as it is. It says nothing of another addon.
	Enabled bool
}

// ErrSettingsChanged: the settings were saved since the admin read them, so what he changed is no
// longer what is there; he looks at the form anew.
var ErrSettingsChanged = errors.New("v3auth: the settings were saved since they were read")
