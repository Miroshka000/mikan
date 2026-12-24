package v3consent

import (
	"encoding/json"
	"fmt"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/secure"
)

// consentForm is what consent_sha256 is over (Р8): all the admin approves and nothing of the words
// it is told in, so one window has one hash in every language. The grant goes in whole, with the
// fields it may get later, and its lists in the one form choices are brought to. What the window
// only offers, the tariffs and the quota of KV, is not here, nor is the admin's word on the code
// (Р33), which the request carries apart.
type consentForm struct {
	Ref, Version, Digest, ManifestSHA256 string
	Tier                                 spec.Tier
	PublisherFP                          string
	// Kind, SourceID and Source are where the version comes from: whose revocation reaches it, and
	// the repository the window names.
	Kind     v3auth.SourceKind
	SourceID int64
	Source   *manifest.Source
	// Build is what the image was made of. A form without one is that of before there was the field.
	Build *ConsentBuild `json:",omitempty"`
	Grant spec.Grant
	// Opened are the hosts the admin entered in the settings, which the grant opens by their fields.
	Opened []manifest.OpenedHost
	Diff   changes
	// Rev is the grant's in force, 0 for a new installation: a grant that changed since is another
	// one to compare the version with.
	Rev int64
	// Suspended are the suspensions of both its slots: a stop leaves the rev as it is, and an approval
	// of a window seen before it would run the addon past the admin.
	Suspended []suspension
	// Previous are whose data the version may get. A form without any is that of before there was the field.
	Previous []previousForm `json:",omitempty"`
}

// suspension is one of a slot of the grant.
type suspension struct {
	Slot   v3auth.GrantSlot
	Reason v3auth.SuspendReason
	At     int64
}

// suspensions are those of the slots of the grant, current first.
func (in *Installed) suspensions() []suspension {
	var out []suspension
	for _, g := range []*v3auth.GrantRecord{&in.Grant, in.Next} {
		if g != nil && g.State == v3auth.GrantSuspended {
			out = append(out, suspension{Slot: g.Slot, Reason: g.Reason, At: g.SuspendedAt.Unix()})
		}
	}
	return out
}

func (o *offer) form(d *decision) consentForm {
	v := o.in.Version
	f := consentForm{Ref: v.Ref, Version: v.Version, Digest: v.Digest, ManifestSHA256: v.ManifestSHA256, Tier: o.tier, PublisherFP: v.PublisherFP,
		Kind: v.Kind, SourceID: v.SourceID, Source: v.Source, Build: o.in.Build, Grant: d.grant, Opened: o.opened, Diff: d.changes, Previous: previousForms(o.in.Previous)}
	if o.in.Installed != nil {
		f.Rev, f.Suspended = o.in.Installed.Grant.Rev, o.in.Installed.suspensions()
	}
	return f
}

// sum is the hex sha256 of the form as JSON: encoding/json writes the fields of a struct in their
// order and the keys of a map sorted, so equal forms have equal bytes.
func (f consentForm) sum() (string, error) {
	b, err := json.Marshal(f)
	if err != nil {
		return "", fmt.Errorf("v3consent: the hash of the window: %w", err)
	}
	return secure.SHA256Hex(string(b)), nil
}
