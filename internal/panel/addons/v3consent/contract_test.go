package v3consent

import (
	"testing"

	"mikan/internal/panel/addons/spec"
)

// The contract grows in 3.x: what the window says in its own words, or lays out by a rule of its
// own, is held to it here.

// Every budget of a scope has a title, and a list is of tariffs and a range of prices, as the
// window has nothing else to offer for one.
func TestEveryBudgetOfAScopeIsKnown(t *testing.T) {
	for _, name := range spec.ScopeNames {
		for _, l := range spec.Scopes[name].Limits {
			b := spec.Budgets[l.Name]
			if title := budgetTitles[l.Name]; title.Ru == "" || title.En == "" {
				t.Errorf("%s: the budget %s has no title", name, l.Name)
			}
			if b.Kind == kindList && b.Unit != "tariff_ids" || b.Kind == kindRange && b.Unit != "minor_currency" {
				t.Errorf("%s: %s is a %s of %s", name, l.Name, b.Kind, b.Unit)
			}
			numbered := spec.WithDefaults(spec.Permission{Scope: name}, spec.TierLocal).Limits
			if _, ok := numbered[l.Name]; !ok && b.Kind != kindList && b.Kind != kindRange {
				t.Errorf("%s: %s has neither a number nor a choice", name, l.Name)
			}
		}
	}
}

// Every selector the admin picks from and every class of fields he drops has words of its own.
func TestEveryChoiceIsNamed(t *testing.T) {
	for _, name := range spec.ScopeNames {
		s := spec.Scopes[name]
		for _, class := range s.OptionalFields {
			if fieldTitles[class] == (spec.Text{}) {
				t.Errorf("%s: the class %s has no title", name, class)
			}
		}
		if len(s.Objects) < 2 {
			continue
		}
		for _, objects := range s.Objects {
			for _, lang := range []spec.Lang{spec.LangRu, spec.LangEn} {
				if title := selectorTitle(objects, lang); title == "" || lang == spec.LangRu && title == string(objects) {
					t.Errorf("%s: the selector %s reads %q in %s", name, objects, title, lang)
				}
			}
		}
	}
}
