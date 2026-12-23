package v3store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/store/db"
)

// Settings keeps what the admins save in the forms of the installations (addon_settings_v3, §3.3,
// §12.5). It knows no form: which values one takes, and what they open, its caller finds out before
// the save (v3settings).
type Settings struct {
	q        *db.Queries
	runtimes *Runtimes
	now      func() time.Time
}

// NewSettings reads through q; a save goes through the caller's transaction, and with it what its
// addon has to hear of it (Runtimes.SettingsSaved).
func NewSettings(q *db.Queries, now func() time.Time) *Settings {
	return &Settings{q: q, runtimes: NewRuntimes(q), now: now}
}

// FormState is what an admin fills in the form of an installation by.
type FormState struct {
	// Install is the installation with its slots of the grant: the one in force, current, as Grant
	// and an approved update's, if there is one, as Next.
	Install v3auth.Install
	// Manifest is the manifest of the build in force, whose form it is, and NextManifest that of the
	// update, nil without one.
	Manifest, NextManifest []byte
	Saved                  v3auth.SavedSettings
}

// State reads the form of iid with what is saved in it. An installation that is removed, or without
// a grant, is v3auth.ErrNotFound. A save, a grant or a build that changes meanwhile takes another
// rev or manifest, which refuses the save (Save).
func (s *Settings) State(ctx context.Context, iid string) (FormState, error) {
	rows, err := s.q.GetAddonInstallV3(ctx, iid)
	if err != nil {
		return FormState{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if len(rows) == 0 {
		return FormState{}, v3auth.ErrNotFound
	}
	inst, slots, err := installOf(rows)
	if err != nil {
		return FormState{}, fmt.Errorf("v3store: install %q: %w", iid, err)
	}
	if slots.current == nil {
		return FormState{}, v3auth.ErrNotFound
	}
	inst.Grant, inst.Next = slots.current, slots.next
	state := FormState{Install: inst}
	if state.Manifest, err = s.Manifest(ctx, slots.current.ManifestSHA256); err != nil {
		return FormState{}, err
	}
	if slots.next != nil {
		if state.NextManifest, err = s.Manifest(ctx, slots.next.ManifestSHA256); err != nil {
			return FormState{}, err
		}
	}
	state.Saved, err = savedSettings(ctx, s.q, iid)
	return state, err
}

// RunningSettings are what the addon of an installation goes by: what is saved, of rev 0 and
// unchecked before the first save, and the form that says what of it the addon has.
type RunningSettings struct {
	Rev      int64
	Verified v3auth.Verified
	// Values is the JSON of the values as the database has it, "{}" for none.
	Values string
	// ManifestSHA256 names the manifest of the build in force (Manifest).
	ManifestSHA256 string
}

// Running reads what the addon of iid goes by. v3auth.ErrNotFound: iid is removed, or has no grant.
func (s *Settings) Running(ctx context.Context, iid string) (RunningSettings, error) {
	row, err := s.q.GetAddonRunningSettings(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return RunningSettings{}, v3auth.ErrNotFound
	}
	if err != nil {
		return RunningSettings{}, fmt.Errorf("v3store: the settings %q runs by: %w", iid, err)
	}
	return RunningSettings{Rev: row.Rev, Verified: v3auth.Verified(row.Verified), Values: row.SavedValues, ManifestSHA256: row.ManifestSha256}, nil
}

// Manifest is the manifest a slot of a grant names by its hex sha256.
func (s *Settings) Manifest(ctx context.Context, sha256 string) ([]byte, error) {
	body, err := s.q.GetAddonGrantManifest(ctx, sha256)
	if err != nil {
		return nil, fmt.Errorf("v3store: the manifest %s: %w", sha256, err)
	}
	return body, nil
}

// SettingsSave is a save of the form of an installation, its values checked by its caller.
type SettingsSave struct {
	IID string
	// BaseRev is the rev of the settings the admin changed, 0 for the first save. ManifestSHA256
	// names the manifest whose form took the values.
	BaseRev        int64
	ManifestSHA256 string
	// Enabled is whether the payment method was on as the values were checked: one that is on takes
	// none its provider does not.
	Enabled bool
	// Next is the approved update as its caller read it, whose form the values were checked by as
	// well (FormState), nil without one.
	Next     *v3auth.GrantRecord
	Values   map[string]any
	Verified v3auth.Verified
	Problems []v3auth.AddonProblem
	By       int64
	// Fields are those the save changes, and Hosts what it opens, by the form of either build: the
	// journal has both, and never a value (§10.5).
	Fields, Hosts []string
}

// Save writes in in place of what iid had saved, in the caller's transaction q, with its line of the
// journal and the word to the addon of it (settings.changed), and gives the settings as they are
// then. Settings saved since the admin read them, and a payment method switched since, are
// v3auth.ErrSettingsChanged; a build of another manifest in force since, whose form the values were not
// checked by, or another approved update (sameUpdate), v3auth.ErrStale; and an installation that is
// removed, or without a grant, v3auth.ErrNotFound.
func (s *Settings) Save(ctx context.Context, q *db.Queries, in SettingsSave) (v3auth.SavedSettings, error) {
	_, slots, err := lockGranted(ctx, q, in.IID)
	if err != nil {
		return v3auth.SavedSettings{}, err
	}
	was, err := savedSettings(ctx, q, in.IID)
	switch {
	case err != nil:
		return v3auth.SavedSettings{}, err
	case slots.current.ManifestSHA256 != in.ManifestSHA256, !sameUpdate(slots.next, in.Next, len(in.Hosts) > 0):
		return v3auth.SavedSettings{}, v3auth.ErrStale
	case was.Rev != in.BaseRev, was.Enabled != in.Enabled:
		return v3auth.SavedSettings{}, v3auth.ErrSettingsChanged
	}
	now := s.now()
	saved := v3auth.SavedSettings{Rev: was.Rev + 1, Values: in.Values, GrantRev: slots.current.Rev, Verified: in.Verified,
		Problems: in.Problems, SavedAt: time.Unix(now.Unix(), 0), Enabled: was.Enabled}
	if err := putSettings(ctx, q, in.IID, saved, in.By); err != nil {
		return v3auth.SavedSettings{}, err
	}
	if err := s.runtimes.SettingsSaved(ctx, q, in.IID, saved.Rev); err != nil {
		return v3auth.SavedSettings{}, err
	}
	details := map[string]any{"rev": saved.Rev, "verified": saved.Verified, "fields": orEmpty(in.Fields)}
	if len(in.Hosts) > 0 {
		details["hosts"] = in.Hosts
	}
	return saved, writeAudit(ctx, q, now, in.By, "addon.settings_saved", in.IID, details)
}

// sameUpdate: the approved update of an installation is now the one the values of a save were checked
// by. The form of another may open a host in them that no admin approved, neither at the save nor in
// the window of the update, which had the values before it. A save that opens a host is of one grant
// of the update as well: the admin confirmed the host at the level of what it gives.
func sameUpdate(now, checked *v3auth.GrantRecord, opens bool) bool {
	if now == nil || checked == nil {
		return now == checked
	}
	return now.ManifestSHA256 == checked.ManifestSHA256 && (!opens || now.Rev == checked.Rev)
}

// putSettings writes the row of saved.
func putSettings(ctx context.Context, q *db.Queries, iid string, saved v3auth.SavedSettings, by int64) error {
	values, err := json.Marshal(saved.Values)
	if err != nil {
		return fmt.Errorf("v3store: the settings of %q: %w", iid, err)
	}
	problems, err := json.Marshal(orEmpty(saved.Problems))
	if err != nil {
		return fmt.Errorf("v3store: the problems of the settings of %q: %w", iid, err)
	}
	n, err := q.PutAddonSettings(ctx, db.PutAddonSettingsParams{Iid: iid, Rev: saved.Rev, SavedValues: string(values), GrantRev: saved.GrantRev,
		Verified: string(saved.Verified), Problems: string(problems), UpdatedBy: nullID(by), At: saved.SavedAt.Unix()})
	if err != nil {
		return fmt.Errorf("v3store: save the settings of %q: %w", iid, err)
	}
	if n != 1 {
		return fmt.Errorf("v3store: the row of %q is gone under its lock", iid)
	}
	return nil
}

// savedSettings are what the admin saved in the form of iid, of rev 0 for nothing.
func savedSettings(ctx context.Context, q *db.Queries, iid string) (v3auth.SavedSettings, error) {
	row, err := q.GetAddonSettings(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return v3auth.SavedSettings{Verified: v3auth.VerifiedUnchecked}, nil
	}
	if err != nil {
		return v3auth.SavedSettings{}, fmt.Errorf("v3store: the settings of %q: %w", iid, err)
	}
	saved := v3auth.SavedSettings{Rev: row.Rev, GrantRev: row.GrantRev, Verified: v3auth.Verified(row.Verified), SavedAt: time.Unix(row.UpdatedAt, 0), Enabled: row.Enabled}
	if saved.Values, err = FormValues(row.Values); err != nil {
		return v3auth.SavedSettings{}, fmt.Errorf("v3store: the settings of %q: %w", iid, err)
	}
	if err := json.Unmarshal(row.Problems, &saved.Problems); err != nil {
		return v3auth.SavedSettings{}, fmt.Errorf("v3store: the problems of the settings of %q: %w", iid, err)
	}
	return saved, nil
}

// FormValues reads the values of a form with their numbers as they are written: a float64 holds no id
// past 2^53.
func FormValues(raw []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil {
		return nil, err
	}
	return values, nil
}
