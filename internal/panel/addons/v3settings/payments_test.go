package v3settings

import (
	"context"
	"errors"
	"testing"

	"mikan/internal/panel/addons/inbox"
	"mikan/internal/panel/addons/v3auth"
)

// scriptedVerifier is a payment adapter that does with a proposal what a test has it.
type scriptedVerifier func(p inbox.Proposal) (inbox.Verdict, error)

func (v scriptedVerifier) Verify(_ context.Context, _ string, p inbox.Proposal) (inbox.Verdict, error) {
	return v(p)
}

// The provider is tried with the key that was entered, never the saved one, and the draft ends with the
// item, one that ran out of time too. A method that is off is then saved unchecked, one that is on is not.
func TestPaymentKeyIsTriedBeforeItIsSaved(t *testing.T) {
	for _, on := range []bool{false, true} {
		w := newWorld(t, daysField)
		w.withSecrets(daysField)
		w.exec(`UPDATE addon_grants_v3 SET payment_provider = true`)
		w.settings.Verifier = scriptedVerifier(func(inbox.Proposal) (inbox.Verdict, error) { return inbox.Verdict{OK: true}, nil })
		if _, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": ptr("the-saved-key"), "hook_key": ptr("the-hook-key")}, false); err != nil {
			t.Fatal(err)
		}
		w.exec(`UPDATE addon_settings_v3 SET enabled = $1`, on)
		var item, tried string
		w.settings.Verifier = scriptedVerifier(func(p inbox.Proposal) (inbox.Verdict, error) {
			got, err := w.secrets.ByReference(t.Context(), iid, p.ItemID, []string{"token"}, declaredToken)
			if err != nil {
				return inbox.Verdict{}, err
			}
			item, tried = p.ItemID, got.Values[0]
			return inbox.Verdict{}, inbox.ErrTimeout
		})
		saved, err := w.saveSecrets(`{"days": 9}`, map[string]*string{"token": ptr(enteredToken)}, true)
		if on && !errors.Is(err, ErrUnverified) || !on && (err != nil || saved.Verified != v3auth.VerifiedUnchecked) {
			t.Errorf("on %t: %+v, %v", on, saved, err)
		}
		want := enteredToken
		if on {
			want = "the-saved-key"
		}
		after, err := w.secrets.ByReference(t.Context(), iid, item, []string{"token"}, declaredToken)
		if tried != enteredToken || err != nil || after.Settings != nil || after.Values[0] != want {
			t.Errorf("on %t: tried %q, then %v by the draft %v", on, tried, err, after.Settings)
		}
		if len(w.addon.offered) != 0 {
			t.Error("the adapter was asked by configure too")
		}
	}
}
