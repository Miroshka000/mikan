package v3install

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3consent"
	"mikan/internal/panel/store/db"
)

// Adoption is an official addon that comes without a window: what the admin approved in v2 stands for his
// consent, or the ceiling the panel holds the addon to (§16.3, §16.7).
type Adoption struct {
	// Request has the version with the indexes it is judged by, and By the admin whose approval it goes by,
	// 0 for none.
	Request
	// Kind is how the approval came about, and Details what its line of the journal tells.
	Kind    v3auth.ApprovalKind
	Details map[string]any
	// HostFeatures are the capabilities of the host, which reports none while it waits for the move.
	HostFeatures []string
	// Given are the permissions it gets, each no more than the manifest asks. Waits: one it does not work
	// without is not among them, or not as it is asked, so the installation has no grant until the admin
	// approves one (pending_consent).
	Given []spec.Permission
	Waits bool
	// DataOf is the version of before v3 the data under the iid are of, "" for none.
	DataOf string
}

// Adopt writes the installation a.IID in the transaction q of its caller, who holds the lock of the
// installations, and tells whether it waits for the admin. The bot stays where it is. The host is not
// asked: it runs what want.json has once q commits.
//
// The refusals are those of an approval. A pair that is installed, or was within the last 30 days, is a
// *v3store.InstalledError.
func (s *Service) Adopt(ctx context.Context, q *db.Queries, a Adoption) (waits bool, err error) {
	approved, err := s.adopt(ctx, q, a)
	return err == nil && approved == nil, err
}

// adopt is Adopt with the approval it came to, nil for an installation that waits for the admin.
func (s *Service) adopt(ctx context.Context, q *db.Queries, a Adoption) (*v3auth.Approved, error) {
	l, err := s.look(ctx, q, Request{Version: a.Version, Indexes: a.Indexes, By: a.By})
	if err != nil {
		return nil, err
	}
	if err := checkUninstalled(ctx, q, a); err != nil {
		return nil, err
	}
	l.input.HostFeatures = a.HostFeatures
	l.input.Previous = nil // nobody is asked whose data it may have besides its own
	record, waits, err := adopted(l.input, a)
	if err != nil {
		return nil, err
	}
	if record.HoldsBot() {
		held, err := v3store.BotHolderBesides(ctx, q, a.IID)
		if err != nil {
			return nil, err
		}
		waits = waits || held != "" // the one holder of now loses the bot by the admin's word alone (Р37)
	}
	now := s.d.Now()
	if err := storeManifest(ctx, q, a.Version, now.Unix()); err != nil {
		return nil, err
	}
	if err := addInstall(ctx, q, a.IID, a.Version, now.Unix()); err != nil {
		return nil, err
	}
	if a.DataOf != "" {
		if err := v3store.NewRuntimes(q).DataOf(ctx, q, a.IID, a.DataOf); err != nil {
			return nil, err
		}
	}
	if waits {
		return nil, s.leaveWaiting(ctx, q, a)
	}
	approved, err := s.d.Grants.Approve(ctx, q, v3auth.Approval{IID: a.IID, Slot: v3auth.SlotCurrent, Grant: record, ChainFPs: l.chain, Kind: a.Kind, By: a.By, Details: a.Details})
	if err != nil {
		return nil, err
	}
	return &approved, nil
}

// checkUninstalled refuses the pair of a that has an installation already, whatever its state.
func checkUninstalled(ctx context.Context, q *db.Queries, a Adoption) error {
	row, err := q.LockAddonInstallOfPair(ctx, db.LockAddonInstallOfPairParams{Ref: a.Version.Ref, PublisherFp: a.Version.PublisherFP,
		Official: v3auth.OfficialRef(a.Version.Ref, a.Version.Kind)})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("v3install: the installation of %s: %w", a.Version.Ref, err)
	}
	return &v3store.InstalledError{IID: row.Iid}
}

// adopted is the grant of a by the window its admin would have approved, so that its hash stands for the
// same as any other's. A version the window refuses is refused here too, whether a waits or not.
func adopted(in v3consent.WindowInput, a Adoption) (record v3auth.GrantRecord, waits bool, err error) {
	in.Choices = v3consent.ConsentChoices{}
	whole, err := v3consent.Build(in, spec.LangEn)
	if err != nil {
		return v3auth.GrantRecord{}, false, err
	}
	choices, complete := choicesOf(whole, a.Given)
	if a.Waits || !complete {
		return v3auth.GrantRecord{}, true, nil
	}
	in.Choices = choices
	narrowed, err := v3consent.Build(in, spec.LangEn)
	if err != nil {
		return v3auth.GrantRecord{}, false, err
	}
	record, _, err = v3consent.Apply(narrowed)
	return record, false, err
}

// choicesOf are the choices that make given of what the window w offers, false when a scope the addon does
// not work without is not among them.
func choicesOf(w v3consent.ConsentWindow, given []spec.Permission) (v3consent.ConsentChoices, bool) {
	c := v3consent.ConsentChoices{Denied: []string{}, Scopes: map[string]v3consent.ScopeChoice{}}
	for _, s := range w.Scopes {
		i := slices.IndexFunc(given, func(p spec.Permission) bool { return p.Scope == s.Scope })
		switch {
		case i >= 0:
			c.Scopes[s.Scope] = choiceOf(given[i])
		case s.Optional:
			c.Denied = append(c.Denied, s.Scope)
		default:
			return v3consent.ConsentChoices{}, false
		}
	}
	return c, true
}

func choiceOf(p spec.Permission) v3consent.ScopeChoice {
	c := v3consent.ScopeChoice{Objects: string(p.Objects), Limits: p.Limits, Fields: make([]string, len(p.Fields))}
	for i, f := range p.Fields {
		c.Fields[i] = string(f)
	}
	if p.Objects == spec.SelectorSegment {
		c.Segment = &p.Segment
	}
	return c
}

// leaveWaiting has the installation wait for the admin's consent, with the line of the journal its approval
// would have written.
func (s *Service) leaveWaiting(ctx context.Context, q *db.Queries, a Adoption) error {
	err := q.SetAddonInstallState(ctx, db.SetAddonInstallStateParams{Iid: a.IID, State: string(v3auth.InstallPendingConsent), UpdatedAt: s.d.Now().Unix()})
	if err != nil {
		return fmt.Errorf("v3install: %q waits for a consent: %w", a.IID, err)
	}
	details := map[string]any{"digest": a.Version.Digest, "state": v3auth.InstallPendingConsent}
	for name, v := range a.Details {
		details[name] = v
	}
	return s.audit(ctx, q, a.By, a.Kind.Action(), a.IID, details)
}
