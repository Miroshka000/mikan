package v3auth

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Miroshka000/mikan/sdk/addon-go/manifest"

	"mikan/internal/panel/addons/spec"
)

// GrantTerms are the grant of a build of an installation beside what the manifest of that build
// asks: what the admin reads on the card of the installation, and what he may change (Edit; §4.8,
// §4.9).
type GrantTerms struct {
	offers *ScopeOffers
	// refused is why this panel no longer takes the manifest, whose rules may be stricter than those
	// of the panel that installed it: nil while it does. What the build asks is not known then.
	refused *spec.InstallError
	held    spec.Grant
	// assessed is held's, empty when it cannot be told.
	assessed spec.Assessment
	// takesBot: the edit gives the bot to the installation (TakeHolder), which Edit alone refuses.
	takesBot bool
}

// TermsOf reads the grant inst.Grant and the manifest body it was approved with. devUntil is the
// end of the developer mode of the admin who is to change it, zero while it is off (§2.8). A
// manifest this panel refuses leaves the grant to be read and narrowed (Refused).
func TermsOf(inst Install, body []byte, devUntil time.Time) (*GrantTerms, error) {
	t := &GrantTerms{}
	var err error
	if t.offers, err = OffersOf(inst, body, devUntil); err != nil {
		if !errors.As(err, &t.refused) {
			return nil, err
		}
		t.offers = &ScopeOffers{grant: *inst.Grant, tier: spec.Tier(inst.Tier), devUntil: devUntil, publicChats: inst.PublicChats}
	}
	t.held = t.offers.held()
	if t.assessed, err = spec.Assess(t.held, t.offers.tier, !inst.Grant.DevUntil.IsZero()); err != nil && t.refused == nil {
		// What a later panel no longer lets the tier hold, alone or beside the rest.
		t.refused = &spec.InstallError{Code: spec.CodeTierDenied, Reason: err.Error()}
	}
	return t, nil
}

// Refused is why this panel no longer takes the manifest of the build, nil while it does.
func (t *GrantTerms) Refused() *spec.InstallError { return t.refused }

// Danger is the level of the whole grant (§4.2): crit when what the build asks is not known, as it
// may be anything.
func (t *GrantTerms) Danger() spec.Danger {
	if t.refused != nil {
		return spec.DangerCrit
	}
	return max(t.assessed.Danger, spec.DangerLow) // one that holds nothing has no level
}

// Reads are the lines of the window of consent of all the addon reads (§4.8), by language: what it may
// post to a chat granted to it. None when that is not known.
func (t *GrantTerms) Reads() ([]manifest.Text, error) {
	pairs := spec.Pairs(t.assessed, nil)
	out := make([]manifest.Text, len(pairs))
	for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
		lines, err := spec.PairLines(pairs, lang)
		if err != nil {
			return nil, fmt.Errorf("v3auth: what the grant reads: %w", err)
		}
		for i, line := range lines {
			if out[i] == nil {
				out[i] = manifest.Text{}
			}
			out[i][string(lang)] = line.Reads
		}
	}
	return out, nil
}

// EgressMiB is the budget egress_mib_per_day the tier gives the build, 0 for one that has no host to go
// to and when that is not known.
func (t *GrantTerms) EgressMiB() int64 {
	return spec.InstallBudgets(t.held, t.offers.tier)[spec.BudgetEgress]
}

// Contributes says whether the build makes the contribution at path under the grant.
func (t *GrantTerms) Contributes(path string) bool { return slices.Contains(t.held.Contributes, path) }

// Texts are the author's words of the manifest, none when the panel no longer takes it.
func (t *GrantTerms) Texts() spec.Texts { return t.offers.checked.Texts }

// ContactsMax is the longest window of contacts the manifest asks, 0 when that is not known.
func (t *GrantTerms) ContactsMax() int { return t.offers.checked.Grant.ContactsWindowDays }

// DiffTo is what changes for the installation when the build of next takes over (§4.8): from what it
// holds to what it would, as the admin approved both.
func (t *GrantTerms) DiffTo(next *GrantTerms) spec.GrantDiff {
	return spec.Diff(t.held, next.held, t.offers.tier)
}

// TermsScope is a scope of the terms.
type TermsScope struct {
	// Permission is what the grant holds of the scope or, when it is not Given, what it would hold once
	// the admin gave it as the manifest asks it.
	Permission spec.Permission
	Given      bool
	// Asked is the most he may give of it, every number written out; nil when that is not known. A list
	// and a range are not in it: of those he may give whatever the panel has.
	Asked *spec.Permission
	// Optional: the addon works without the scope.
	Optional bool
	// CountsAs is the selector the scope counts as: all for a segment on what the addon writes itself
	// (K2, §4.2).
	CountsAs spec.Selector
	// Danger is the level of the scope, 0 with the texts empty when it cannot be told.
	Danger    spec.Danger
	Text, Why manifest.Text
	// Refused is why he cannot give one that is not Given by a yes now (ScopeOffer.Refused), or an
	// *spec.InstallError.
	Refused error
}

// Scopes are the scopes of the grant and those the manifest asks besides, in the order of
// scopes.yaml; one the panel no longer knows comes last.
func (t *GrantTerms) Scopes() ([]TermsScope, error) {
	lines, err := consentTexts(t.assessed)
	if err != nil {
		return nil, err
	}
	var out []TermsScope
	for _, name := range spec.ScopeNames {
		p, asked := permissionOf(t.held, name), t.offers.asked(name)
		switch {
		case p != nil:
			line := lines[name]
			out = append(out, TermsScope{Permission: *p, Given: true, Asked: asked, Optional: t.optional(name),
				CountsAs: line.objects, Danger: line.danger, Text: line.text, Why: t.Texts().Why[name]})
		case asked != nil:
			s, err := t.notGiven(*asked)
			if err != nil {
				return nil, err
			}
			out = append(out, s)
		}
	}
	for _, p := range t.held.Permissions {
		if _, known := spec.Scopes[p.Scope]; !known {
			out = append(out, TermsScope{Permission: p, Given: true})
		}
	}
	return out, nil
}

// notGiven is a scope the manifest asks and the grant does not hold.
func (t *GrantTerms) notGiven(asked spec.Permission) (TermsScope, error) {
	s := TermsScope{Permission: asked, Asked: &asked, Optional: t.optional(asked.Scope), CountsAs: asked.Objects, Why: t.Texts().Why[asked.Scope]}
	offer, err := t.offers.Of(asked.Scope)
	var refused *spec.InstallError
	switch {
	case errors.As(err, &refused):
		s.Refused = refused
	case err != nil:
		return TermsScope{}, err
	default:
		s.CountsAs, s.Danger, s.Text, s.Refused = offer.Objects, offer.Danger, offer.Text, offer.Refused
	}
	return s, nil
}

func (t *GrantTerms) optional(scope string) bool {
	return slices.Contains(t.offers.checked.Optional, scope)
}

// Selectors are the selectors the admin may give the scope with.
func (s TermsScope) Selectors() []spec.Selector {
	if s.Asked == nil {
		return nil
	}
	var out []spec.Selector
	for _, objects := range spec.Scopes[s.Asked.Scope].Objects {
		p := spec.Permission{Scope: s.Asked.Scope, Objects: objects, Refs: s.Asked.Refs}
		if objects == spec.SelectorSegment {
			p.Segment.Tariffs = []int64{1} // any one: he picks the conditions
		}
		if spec.Narrow(*s.Asked, p) == nil {
			out = append(out, objects)
		}
	}
	return out
}

// consentLine is a line of the window of consent in the languages of the contract.
type consentLine struct {
	text    manifest.Text
	objects spec.Selector
	danger  spec.Danger
}

// consentTexts are the lines of an assessed grant by scope.
func consentTexts(a spec.Assessment) (map[string]consentLine, error) {
	out := make(map[string]consentLine, len(a.Permissions))
	for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
		lines, err := spec.Consent(a, lang)
		if err != nil {
			return nil, err
		}
		for _, line := range lines {
			l := out[line.Scope]
			if l.text == nil {
				l = consentLine{text: manifest.Text{}, objects: line.Objects, danger: line.Danger}
			}
			l.text[string(lang)] = line.Text
			out[line.Scope] = l
		}
	}
	return out, nil
}
