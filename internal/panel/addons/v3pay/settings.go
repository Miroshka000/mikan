package v3pay

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3settings"
	"mikan/internal/panel/audit"
	"mikan/internal/panel/store/db"
)

// Currency is the one the panel sells for: a method that does not take it is never offered.
const Currency = "RUB"

// ErrCurrency: the adapter does not take Currency, so its method cannot be switched on.
var ErrCurrency = errors.New("v3pay: the method does not take rubles")

// Verify is Check for the settings of an adapter (v3settings.Verifier): an adapter that failed the item for
// good has refused them, with its code for a problem.
func (s *Service) Verify(ctx context.Context, iid string, p inbox.Proposal) (inbox.Verdict, error) {
	verdict, err := s.Check(ctx, iid, p)
	var failed *Error
	if errors.As(err, &failed) && !failed.Retry {
		return inbox.Verdict{Problems: []v3auth.AddonProblem{{Code: failed.Code}}}, nil
	}
	return verdict, err
}

// Switch has the admin by offer the method iid to the buyers, or no longer. To be switched on it is whole,
// takes Currency, and its provider takes the settings that are saved: a *v3settings.ProblemsError,
// ErrCurrency, a *v3settings.RefusedError and v3settings.ErrUnverified otherwise, and settings or a build
// that changed while the provider was asked are v3auth.ErrSettingsChanged. To be switched off it needs
// nothing. ErrNoMethod: iid is none. A method that is so already stays as it is, unasked.
func (s *Service) Switch(ctx context.Context, iid string, on bool, by int64) error {
	a, err := s.adapter(ctx, iid)
	if err != nil {
		return err
	}
	if a.Enabled == on {
		return nil
	}
	if on {
		if err := s.checkSaved(ctx, a); err != nil {
			return err
		}
	}
	return s.d.Tx(ctx, func(q *db.Queries) error {
		form, err := s.d.Store.Lock(ctx, q, iid)
		switch {
		case err != nil:
			return err
		case form.Enabled == on:
			return nil
		case on && (form.Rev != a.rev || !slices.Contains(form.Manifests, a.sum)):
			return v3auth.ErrSettingsChanged
		}
		if err := SetEnabled(ctx, q, iid, on); err != nil {
			return err
		}
		action := "addon.payment_disabled"
		if on {
			action = "addon.payment_enabled"
		}
		if err := audit.Write(ctx, q, s.d.Now(), audit.Entry{AdminID: by, Action: action, TargetType: "addon", TargetID: iid}); err != nil {
			return fmt.Errorf("v3pay: audit %s of %q: %w", action, iid, err)
		}
		return nil
	})
}

// checkSaved refuses the settings saved for a unless its method may be offered with them.
func (s *Service) checkSaved(ctx context.Context, a *adapter) error {
	if problems := a.incomplete(); len(problems) > 0 {
		return &v3settings.ProblemsError{Problems: problems}
	}
	if !slices.Contains(a.Currencies, Currency) {
		return ErrCurrency
	}
	verdict, err := s.Verify(ctx, a.IID, inbox.Proposal{Values: a.values, SecretsSet: a.set})
	switch {
	case inbox.Unchecked(err):
		return errors.Join(v3settings.ErrUnverified, err)
	case err != nil:
		return err
	case !verdict.OK:
		return v3settings.RefusedBy(a.build.settings, a.build.secrets, verdict)
	}
	return nil
}

// incomplete are the problems of what a lacks. One nothing was saved for lacks the form itself.
func (a *adapter) incomplete() []v3settings.Problem {
	var problems []v3settings.Problem
	for _, name := range a.Missing {
		p := v3settings.Problem{Path: name, Code: manifest.ProblemRequired}
		if slices.Contains(a.build.secrets, name) && !slices.Contains(a.build.required, name) {
			p = v3settings.Problem{Secret: name, Code: manifest.ProblemRequired}
		}
		problems = append(problems, p)
	}
	if len(problems) == 0 && a.rev == 0 {
		problems = append(problems, v3settings.Problem{Code: manifest.ProblemRequired})
	}
	return problems
}
