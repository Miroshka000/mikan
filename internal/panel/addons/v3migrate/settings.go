package v3migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"mikan/internal/panel/addons/credscan"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3pay"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/settings"
	"mikan/internal/panel/store/db"
)

// foundInSettings: addon_found_credentials.source.
const foundInSettings = "settings"

// AdapterSettings moves what the admin had set for a payment adapter of v1, its keys of the provider
// in the open among it, into the form and the secrets of the installation that takes its place.
type AdapterSettings struct {
	secrets *v3secrets.Service
	now     func() time.Time
}

// NewAdapterSettings moves the keys under those of secrets.
func NewAdapterSettings(secrets *v3secrets.Service, now func() time.Time) *AdapterSettings {
	return &AdapterSettings{secrets: secrets, now: now}
}

// MovedSettings is what came of a move, zero when there was nothing to move.
type MovedSettings struct {
	// Warnings are what of it did not go over.
	Warnings []Warning

	iid string
	was string // the setting of v1 as it was, "" for one that is still there
}

// String keeps the keys of the provider out of print and log lines.
func (MovedSettings) String() string { return "v3migrate.MovedSettings{…}" }

// GoString keeps them out of %#v.
func (m MovedSettings) GoString() string { return m.String() }

// PutBack gives the setting of v1 back, in the transaction q that deletes the installation it was
// moved into: nothing else has the keys by then.
func (m MovedSettings) PutBack(ctx context.Context, q *db.Queries) error {
	if m.was == "" {
		return nil
	}
	if err := q.PutBackAdapterSettingsV1(ctx, db.PutBackAdapterSettingsV1Params{Iid: m.iid, Value: m.was}); err != nil {
		return fmt.Errorf("v3migrate: put back the settings of %q: %w", m.iid, err)
	}
	settings.Touch()
	return nil
}

// Move moves the settings of the adapter iid in the transaction q, after its grant is written: the
// form and the secrets are those of the build the grant approves. The method stays on or off as it was,
// though what did not go over hides it from the buyers until the admin fills it in. The setting of v1
// is deleted last. It stays when it does not read, a Warning of the whole.
//
// Nothing is moved into any other addon than the official adapter of that id, nor over a form the admin
// has filled in since. A *SecretNotDeclaredError and v3secrets.ErrUnavailable refuse the move: the
// transaction rolls back, and the setting is there to be moved again.
func (a *AdapterSettings) Move(ctx context.Context, q *db.Queries, iid string) (MovedSettings, error) {
	adapter, ok := officialAdapter(iid)
	if !ok {
		return MovedSettings{}, nil
	}
	raw, err := q.LockAdapterSettingsV1(ctx, iid)
	if errors.Is(err, sql.ErrNoRows) {
		return MovedSettings{}, nil
	}
	if err != nil {
		return MovedSettings{}, fmt.Errorf("v3migrate: the settings of %q: %w", iid, err)
	}
	form, err := v3store.NewSettings(q, a.now).State(ctx, iid)
	if err != nil {
		return MovedSettings{}, err
	}
	if form.Saved.Rev > 0 {
		return MovedSettings{}, nil
	}
	was, ok := readSettingsV1(raw)
	if !ok {
		return MovedSettings{Warnings: []Warning{{Code: WarnSettingsUnreadable}}}, nil
	}
	plan, err := a.save(ctx, q, form, was, adapter.Secrets)
	if err != nil {
		return MovedSettings{}, err
	}
	if err := q.DropAdapterSettingsV1(ctx, iid); err != nil {
		return MovedSettings{}, fmt.Errorf("v3migrate: drop the settings of %q: %w", iid, err)
	}
	settings.Touch() // before the commit, as settings.Set does
	return MovedSettings{Warnings: plan.warnings, iid: iid, was: raw}, nil
}

// save plans the move of was into form and writes it with its lines of the journal, by the panel.
func (a *AdapterSettings) save(ctx context.Context, q *db.Queries, form v3store.FormState, was settingsV1, v1Secrets []string) (settingsPlan, error) {
	iid := form.Install.IID
	m, err := v3auth.InstalledManifest(iid, form.Manifest)
	if err != nil {
		return settingsPlan{}, err
	}
	panel, err := credscan.LoadSecrets(ctx, q, was.texts()...)
	if err != nil {
		return settingsPlan{}, err
	}
	plan, err := planSettings(was, m, v1Secrets, panel)
	if err != nil {
		return settingsPlan{}, fmt.Errorf("the settings of %q: %w", iid, err)
	}
	_, err = v3store.NewSettings(q, a.now).Save(ctx, q, v3store.SettingsSave{IID: iid, ManifestSHA256: form.Install.Grant.ManifestSHA256,
		Next: form.Install.Next, Enabled: form.Saved.Enabled, Values: plan.values, Verified: v3auth.VerifiedUnchecked,
		Fields: slices.Sorted(maps.Keys(plan.values))})
	if err != nil {
		return settingsPlan{}, err
	}
	if err := a.switchOn(ctx, q, iid, plan.enabled); err != nil {
		return settingsPlan{}, err
	}
	if err := a.secrets.Save(ctx, q, iid, plan.secrets, spec.UsableSecrets(m), 0); err != nil {
		return settingsPlan{}, err
	}
	return plan, a.noteFound(ctx, q, iid, plan.found)
}

// noteFound has the admin told of the credentials found among the settings of iid.
func (a *AdapterSettings) noteFound(ctx context.Context, q *db.Queries, iid string, found []credscan.Removed) error {
	if len(found) == 0 {
		return nil
	}
	now, kinds := a.now(), map[string]int64{}
	for _, r := range found {
		kinds[string(r.Kind)] += int64(r.Count)
	}
	err := noteFound(ctx, q, iid, foundInSettings, found, now.Unix())
	if err == nil {
		err = journalFound(ctx, q, now, iid, foundInSettings, kinds)
	}
	if err != nil {
		return fmt.Errorf("v3migrate: note the credentials among the settings of %q: %w", iid, err)
	}
	return nil
}

// switchOn offers the method iid to the buyers when the adapter of v1 was offered to them.
func (a *AdapterSettings) switchOn(ctx context.Context, q *db.Queries, iid string, on bool) error {
	if !on {
		return nil
	}
	if err := v3pay.SetEnabled(ctx, q, iid, true); err != nil {
		return err
	}
	if err := audit.Write(ctx, q, a.now(), audit.Entry{Action: "addon.payment_enabled", TargetType: "addon", TargetID: iid}); err != nil {
		return fmt.Errorf("v3migrate: the journal of %q: %w", iid, err)
	}
	return nil
}
