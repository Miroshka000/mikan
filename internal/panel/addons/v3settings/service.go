package v3settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/spec"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
	"mikan/internal/panel/store"
	"mikan/internal/panel/store/db"
)

// Addon is the addon of an installation as its settings need it (inbox.Control).
type Addon interface {
	// Configure offers the values about to be saved and waits for what the addon makes of them.
	// inbox.Unchecked tells the errors after which they are saved all the same.
	Configure(ctx context.Context, iid string, p inbox.Proposal) (inbox.Verdict, error)
	// Check asks how the addon does with the settings it has.
	Check(ctx context.Context, iid string) (v3auth.CheckOutcome, error)
	// Wake: there is something to tell the addons (settings.changed).
	Wake()
}

// nobody is the addon of a panel whose inbox does not run: it takes no work.
type nobody struct{}

func (nobody) Configure(context.Context, string, inbox.Proposal) (inbox.Verdict, error) {
	return inbox.Verdict{}, inbox.ErrUnavailable
}

func (nobody) Check(context.Context, string) (v3auth.CheckOutcome, error) {
	return v3auth.CheckOutcome{}, inbox.ErrUnavailable
}

func (nobody) Wake() {}

// Verifier is asked of the settings of a payment adapter in place of the addon (§8.14): its form and the
// button «Check» are one question, whether the provider takes the keys. The errors are Addon's.
type Verifier interface {
	Verify(ctx context.Context, iid string, p inbox.Proposal) (inbox.Verdict, error)
}

// Service reads and saves the settings of the installations.
type Service struct {
	// Verifier is set before the service is used; without one a payment adapter is asked as any addon.
	Verifier Verifier

	store    *store.Store
	settings *v3store.Settings
	grants   *v3store.Grants
	secrets  *v3secrets.Service
	addon    Addon
	runtimes *v3store.Runtimes
	now      func() time.Time

	// fits are what each addon reads of its settings, by iid (fit).
	fitsMu sync.Mutex
	fits   map[string]fitted
}

// New keeps the settings in st and the secrets of the forms in secrets, and raises the grants through
// grants. addon is nil while the panel runs no inbox: what is saved then is unchecked.
func New(st *store.Store, grants *v3store.Grants, secrets *v3secrets.Service, addon Addon, now func() time.Time) *Service {
	if addon == nil {
		addon = nobody{}
	}
	return &Service{store: st, settings: v3store.NewSettings(st.Q, now), grants: grants, secrets: secrets, addon: addon,
		runtimes: v3store.NewRuntimes(st.Q), now: now, fits: map[string]fitted{}}
}

// ErrNoSettings: the installation asks its admin for nothing, neither a form nor a secret, and nor does
// an approved update of it for a secret.
var ErrNoSettings = errors.New("v3settings: the addon has no settings")

// build is a build of an installation with the slot of the grant approved for it as Install.Grant.
type build struct {
	install  v3auth.Install
	manifest *manifest.Manifest
}

// buildsOf are those the settings of an installation go by: the one in force, and an approved
// update's if there is one.
func buildsOf(state v3store.FormState) ([]build, error) {
	inForce, err := v3auth.InstalledManifest(state.Install.IID, state.Manifest)
	if err != nil {
		return nil, err
	}
	asks := inForce.Settings != nil || len(inForce.Secrets) > 0
	builds := []build{{install: state.Install, manifest: inForce}}
	if state.Install.Next == nil {
		if !asks {
			return nil, ErrNoSettings
		}
		return builds, nil
	}
	next, err := v3auth.InstalledManifest(state.Install.IID, state.NextManifest)
	if err != nil {
		return nil, err
	}
	if !asks && len(next.Secrets) == 0 {
		return nil, ErrNoSettings
	}
	update := state.Install
	update.Grant = update.Next
	return append(builds, build{install: update, manifest: next}), nil
}

// View is the form of an installation as its admin fills it in.
type View struct {
	// Form is settings of the manifest of the build in force as its author wrote it, the words made
	// safe to show (spec.FormOf); nil for an addon with secrets alone.
	Form json.RawMessage
	// Saved is what he saved last, less the values the form does not take.
	Saved v3auth.SavedSettings
	// Secrets are those of the manifest in force and of an approved update's by name: he may enter what
	// the new version needs before it takes over.
	Secrets map[string]Secret
	// HostDanger is the level he confirms as he enters a host the installation has not (HostsError);
	// 0 for a form without a field that opens one. A grant this panel can no longer assess is of the
	// highest: the save then says why it opens no host.
	HostDanger spec.Danger
}

// Read is the form of iid with what is saved in it. v3auth.ErrNotFound: iid is removed, or has no
// grant; ErrNoSettings: there is nothing to fill in; an *spec.InstallError: this panel no longer
// takes its manifest.
func (s *Service) Read(ctx context.Context, iid string) (View, error) {
	state, err := s.settings.State(ctx, iid)
	if err != nil {
		return View{}, err
	}
	builds, err := buildsOf(state)
	if err != nil {
		return View{}, err
	}
	view := View{Saved: state.Saved}
	view.Saved.Values = builds[0].manifest.Settings.Fitting(state.Saved.Values)
	if view.Form, err = spec.FormOf(builds[0].manifest.Settings); err != nil {
		return View{}, fmt.Errorf("v3settings: the form of %q: %w", iid, err)
	}
	if view.Secrets, err = s.secretsOf(ctx, iid, builds); err != nil {
		return View{}, err
	}
	view.HostDanger, err = hostDanger(builds, func(b build) bool { return hasHosts(b.manifest.Settings) })
	var refused *spec.InstallError
	if errors.As(err, &refused) {
		view.HostDanger, err = spec.DangerCrit, nil
	}
	return view, err
}

// Running is what the addon of an installation works with.
type Running struct {
	Rev      int64
	Verified v3auth.Verified
	// Values are those saved that the form of its build takes.
	Values map[string]any
	// Secrets is what the panel has of each secret of its build, by name.
	Secrets map[string]v3secrets.Status
}

// Running is what the addon of iid works with. v3auth.ErrNotFound: iid is removed, or has no grant.
func (s *Service) Running(ctx context.Context, iid string) (Running, error) {
	saved, err := s.settings.Running(ctx, iid)
	if err != nil {
		return Running{}, err
	}
	fits, err := s.fit(ctx, iid, saved)
	if err != nil {
		return Running{}, err
	}
	running := Running{Rev: saved.Rev, Verified: saved.Verified, Values: fits.values}
	if len(fits.secrets) > 0 {
		running.Secrets, err = s.secrets.State(ctx, iid, fits.secrets)
	}
	return running, err
}

// Build is the build of iid that has the manifest manifestSHA256, with the saved values its form
// takes: what the secrets of a request of its addon go by (v3secrets.Builds). It is the build whose
// token the request came with, and the manifest one this panel no longer reads is as if empty: it
// declares no secret. v3auth.ErrNotFound: iid is removed, or has no grant.
func (s *Service) Build(ctx context.Context, iid, manifestSHA256 string) (v3secrets.Build, error) {
	saved, err := s.settings.Running(ctx, iid)
	if err != nil {
		return v3secrets.Build{}, err
	}
	saved.ManifestSHA256 = manifestSHA256
	fits, err := s.fit(ctx, iid, saved)
	return v3secrets.Build{Manifest: fits.read, Values: fits.values}, err
}

// fitsMax bounds the installations whose values are remembered (Service.fits): one that is removed
// leaves its own behind, and past the bound all are worked out anew.
const fitsMax = 64

// fitted is what an addon reads of values under the form of a manifest.
type fitted struct {
	manifest string         // the hex sha256
	saved    string         // the values as the database has them
	values   map[string]any // those the form takes; read alone, as many answers may hold it at once
	secrets  []string       // the names of the manifest's, in order
	read     *manifest.Manifest
}

// fit is what the addon of iid reads of running. It is worked out once for a save and a build: to
// read a manifest and match the patterns of its author takes tens of milliseconds at worst, and the
// addon may ask twenty times a second.
func (s *Service) fit(ctx context.Context, iid string, running v3store.RunningSettings) (fitted, error) {
	s.fitsMu.Lock()
	was, ok := s.fits[iid]
	s.fitsMu.Unlock()
	if ok && was.manifest == running.ManifestSHA256 && was.saved == running.Values {
		return was, nil
	}
	values, err := v3store.FormValues([]byte(running.Values))
	if err != nil {
		return fitted{}, fmt.Errorf("v3settings: the values of %q: %w", iid, err)
	}
	body, err := s.settings.Manifest(ctx, running.ManifestSHA256)
	if err != nil {
		return fitted{}, err
	}
	now := fitted{manifest: running.ManifestSHA256, saved: running.Values, values: values, read: &manifest.Manifest{}}
	// A manifest this panel no longer reads, as its rules are stricter than those of the panel that
	// took it, has no say in the values: the addon runs on with them as they were saved.
	if m, err := manifest.Parse(body); err == nil {
		now.values, now.secrets, now.read = m.Settings.Fitting(values), slices.Sorted(maps.Keys(m.Secrets)), m
	}
	s.fitsMu.Lock()
	defer s.fitsMu.Unlock()
	if len(s.fits) >= fitsMax {
		clear(s.fits)
	}
	s.fits[iid] = now
	return now, nil
}

// Proposal is a change of the settings as an admin sends it.
type Proposal struct {
	IID string
	// Rev is the rev of the settings he changed, 0 when nothing was saved.
	Rev int64
	// Values are all of the form, by field, as encoding/json reads them with UseNumber: a field he
	// left empty is not there.
	Values map[string]any
	// Secrets are those he entered or cleared; the others stay as they are.
	Secrets v3secrets.Changes
	// ApprovedHosts are the hosts he approves opening, by their names.
	ApprovedHosts []string
}

// Change is a change of the settings that passed the panel's own checks (Propose).
type Change struct {
	state  v3store.FormState
	form   *manifest.Settings
	values map[string]any
	// secrets are what he entered of the secrets, and declared the names of those the build in force has.
	secrets  v3secrets.Changes
	declared []string
	// opens are the hosts the values open that the installation had not, all of them approved.
	opens []string
	// Danger is the level the admin confirms as he opens them, 0 when there are none: a critical one
	// takes his password (Р10).
	Danger spec.Danger
}

// String keeps what he entered out of print and log lines.
func (*Change) String() string { return "v3settings.Change{…}" }

// GoString keeps it out of %#v.
func (c *Change) GoString() string { return c.String() }

// Propose checks p by all the panel knows, in the order of the package's doc, and gives the change to
// save. Nothing is written, and the addon has not heard of it.
func (s *Service) Propose(ctx context.Context, p Proposal) (*Change, error) {
	state, err := s.settings.State(ctx, p.IID)
	if err != nil {
		return nil, err
	}
	builds, err := buildsOf(state)
	if err != nil {
		return nil, err
	}
	if p.Rev != state.Saved.Rev {
		return nil, v3auth.ErrSettingsChanged
	}
	values := wholeNumbers(p.Values)
	if err := s.secrets.CanSave(p.Secrets); err != nil {
		return nil, err
	}
	if err := s.checkCredentials(ctx, values, p.Secrets, takesPayments(builds)); err != nil {
		return nil, err
	}
	form, ofSecrets := builds[0].manifest.Settings, p.Secrets.Problems(manifestsOf(builds), values)
	if builds[0].takesPayments() {
		if form, ofSecrets, err = s.paymentForm(ctx, state, builds[0], p.Secrets, ofSecrets); err != nil {
			return nil, err
		}
	}
	if err := s.checkValues(ctx, p.IID, form, values, ofSecrets); err != nil {
		return nil, err
	}
	opened := newHosts(builds, state.Saved.Values, values)
	if waiting := unapproved(opened, p.ApprovedHosts); len(waiting) > 0 {
		return nil, &HostsError{Hosts: waiting}
	}
	c := &Change{state: state, form: builds[0].manifest.Settings, values: values, opens: hostNames(opened),
		secrets: p.Secrets, declared: namesOf(builds[0].manifest)}
	c.Danger, err = hostDanger(builds, func(b build) bool { return len(newHosts([]build{b}, state.Saved.Values, values)) > 0 })
	return c, err
}

// RefusedError: the addon has problems with the values, which are not saved. The admin may save
// them over the problems all the same (§12.5).
type RefusedError struct {
	// Problems are by the fields of the form, "" for the form as a whole. They may be none: the addon
	// did not say what is wrong.
	Problems []v3auth.AddonProblem
	// Secrets are the names among their fields that are secrets' and no field's of the form.
	Secrets []string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("v3settings: the addon has %d problems with the values", len(e.Problems))
}

// ErrUnverified: a payment method is on, and its adapter does not say whether the provider takes the
// settings, so nothing is saved: a buyer is offered no method that may not work (§8.14).
var ErrUnverified = errors.New("v3settings: the adapter of a payment method that is on did not check the settings")

// Save asks the addon what it makes of c and saves it, the secrets with the values, by the admin by:
// force saves it over the problems of the addon, which are a *RefusedError otherwise. Settings or a
// build that changed since Propose are v3auth.ErrSettingsChanged and v3auth.ErrStale, and what a raise
// of the grant is refused with is Raise's (v3store.Grants). A payment method that is on is saved only
// as its provider takes it: force saves nothing over a problem, and silence is ErrUnverified. An admin
// gone with his request saves nothing.
func (s *Service) Save(ctx context.Context, c *Change, by int64, force bool) (v3auth.SavedSettings, error) {
	iid := c.state.Install.IID
	verdict, err := s.offer(ctx, c)
	refused := RefusedBy(c.form, c.declared, verdict)
	offered := c.state.Saved.Enabled && c.state.Install.Grant.PaymentProvider
	save := v3store.SettingsSave{IID: iid, BaseRev: c.state.Saved.Rev, ManifestSHA256: c.state.Install.Grant.ManifestSHA256,
		Enabled: c.state.Saved.Enabled, Values: c.values,
		Verified: v3auth.VerifiedOK, By: by, Fields: changedFields(c.state.Saved.Values, c.values), Hosts: c.opens}
	switch {
	case inbox.Unchecked(err) && offered:
		return v3auth.SavedSettings{}, errors.Join(ErrUnverified, err)
	case inbox.Unchecked(err):
		save.Verified = v3auth.VerifiedUnchecked
	case err != nil:
		return v3auth.SavedSettings{}, err
	case !verdict.OK && (!force || offered):
		return v3auth.SavedSettings{}, refused
	case !verdict.OK:
		save.Verified, save.Problems = v3auth.VerifiedForced, refused.Problems
	}
	var saved v3auth.SavedSettings
	err = s.store.Tx(ctx, func(q *db.Queries) error {
		if len(c.opens) > 0 {
			if _, err := s.grants.Raise(ctx, q, iid, c.raise(by)); err != nil {
				return err
			}
		}
		var err error
		if saved, err = s.settings.Save(ctx, q, save); err != nil {
			return err
		}
		return s.secrets.Save(ctx, q, iid, c.secrets, by)
	})
	if err != nil {
		return v3auth.SavedSettings{}, err
	}
	s.addon.Wake()
	return saved, nil
}

// raise is the consent to the hosts c opens as a change of the grant in force (§4.8): its scopes as
// they are, under a rev of its own and by the admin who opened them.
func (c *Change) raise(by int64) v3auth.Change {
	g := c.state.Install.Grant
	return v3auth.Change{BaseRev: g.Rev, Permissions: g.Permissions, Allowlists: g.Allowlists, Ranges: g.Ranges, Segments: g.Segments, By: by}
}

// Check asks the addon of iid how it does with the settings it has. inbox.ErrUnavailable: it takes no
// work; inbox.ErrTimeout: it had the item and is silent; an *inbox.AnswerError: it failed the item.
func (s *Service) Check(ctx context.Context, iid string) (v3auth.CheckOutcome, error) {
	state, err := s.settings.State(ctx, iid)
	if err != nil {
		return v3auth.CheckOutcome{}, err
	}
	builds, err := buildsOf(state)
	if err != nil {
		return v3auth.CheckOutcome{}, err
	}
	if s.Verifier != nil && builds[0].takesPayments() {
		return s.checkPayments(ctx, builds[0], state.Saved.Values)
	}
	outcome, err := s.addon.Check(ctx, iid)
	outcome.Problems, _ = atFields(builds[0].manifest.Settings, nil, outcome.Problems)
	return outcome, err
}

// RefusedBy is the refusal of values by verdict, its problems at the fields of form and the names of
// secrets.
func RefusedBy(form *manifest.Settings, secrets []string, verdict inbox.Verdict) *RefusedError {
	problems, ofSecrets := atFields(form, secrets, verdict.Problems)
	return &RefusedError{Problems: problems, Secrets: ofSecrets}
}

// atFields are problems by the fields form has and the names of secrets, with those that are secrets': a
// name the addon made up is one of the form as a whole, where the admin sees it.
func atFields(form *manifest.Settings, secrets []string, problems []v3auth.AddonProblem) (at []v3auth.AddonProblem, ofSecrets []string) {
	at = slices.Clone(problems)
	for i, p := range at {
		switch {
		case form != nil && form.Properties[p.Field] != nil:
		case slices.Contains(secrets, p.Field):
			ofSecrets = append(ofSecrets, p.Field)
		default:
			at[i].Field = ""
		}
	}
	return at, ofSecrets
}

// changedFields are the fields whose value differs between was and now, in order.
func changedFields(was, now map[string]any) []string {
	all := maps.Clone(now)
	if all == nil {
		all = map[string]any{}
	}
	maps.Copy(all, was)
	return slices.DeleteFunc(slices.Sorted(maps.Keys(all)), func(name string) bool {
		before, had := was[name]
		after, has := now[name]
		return had == has && reflect.DeepEqual(before, after)
	})
}
