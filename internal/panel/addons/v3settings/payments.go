package v3settings

import (
	"context"
	"slices"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
	"mikan/internal/panel/addons/v3auth/v3store"
	"mikan/internal/panel/addons/v3secrets"
)

// The settings of a payment adapter (spec §8.14). While its method is off, they may be saved half filled
// in, as the admin collects the keys; one that is on keeps only what is whole and its provider takes.

func (b build) takesPayments() bool { return b.install.Grant.PaymentProvider }

// paymentForm is the form the values of the payment adapter b are held to, and the problems of its secrets
// beside ofSecrets: a method that is off asks for no field, and one that is on for every secret too.
func (s *Service) paymentForm(ctx context.Context, state v3store.FormState, b build, entered v3secrets.Changes, ofSecrets []v3secrets.Problem) (
	*manifest.Settings, []v3secrets.Problem, error) {
	form := b.manifest.Settings
	if !state.Saved.Enabled {
		if form == nil {
			return nil, ofSecrets, nil
		}
		loose := *form
		loose.Required = nil
		return &loose, ofSecrets, nil
	}
	names := namesOf(b.manifest)
	set, err := s.secrets.SetWith(ctx, state.Install.IID, names, entered)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range names {
		if !slices.Contains(set, name) {
			ofSecrets = append(ofSecrets, v3secrets.Problem{Name: name, Code: manifest.ProblemRequired})
		}
	}
	return form, ofSecrets, nil
}

// checkPayments is Check of the payment adapter b, whose settings are saved. Its outcome is kept for the
// card, as that of any addon.
func (s *Service) checkPayments(ctx context.Context, b build, saved map[string]any) (v3auth.CheckOutcome, error) {
	iid, names := b.install.IID, namesOf(b.manifest)
	set, err := s.secrets.SetWith(ctx, iid, names, v3secrets.Changes{})
	if err != nil {
		return v3auth.CheckOutcome{}, err
	}
	verdict, err := s.Verifier.Verify(ctx, iid, inbox.Proposal{ItemID: inbox.NewItemID(), Values: b.manifest.Settings.Fitting(saved), SecretsSet: set})
	if err != nil {
		return v3auth.CheckOutcome{}, err
	}
	outcome := v3auth.CheckOutcome{Status: v3auth.CheckOK, At: s.now()}
	if !verdict.OK {
		outcome.Status = v3auth.CheckFail
		outcome.Problems, _ = atFields(b.manifest.Settings, names, verdict.Problems)
	}
	return outcome, s.runtimes.SaveCheck(ctx, iid, outcome)
}
