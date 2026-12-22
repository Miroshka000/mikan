package spec

import (
	"testing"

	addonspec "mikan/spec/addons"
)

// ScopeMutates comes from the operations of the contract and scopeFlows from what of a scope shows
// outside the panel (§4.2), and they tell one story: what shows is a change, and a change shows. A
// scope nothing works by yet may be a change alone: which it is the operations that open it say.
func TestScopeMutatesAgreesWithTheFlows(t *testing.T) {
	// unseen are the scopes whose work changes something and shows nowhere, with why.
	unseen := map[string]string{
		"nodes.check:run": "a check spends the budget of the day, a speed test the traffic of the node as well",
	}
	works := worksBy(t)
	for _, scope := range ScopeNames {
		mutates, shows := ScopeMutates(scope), flowOf(scope).out != ""
		_, quiet := unseen[scope]
		switch {
		case shows && !mutates:
			t.Errorf("%s shows outside the panel as a change, yet nothing in the contract changes by it: one of ScopeMutates and scopeFlows is wrong", scope)
		case mutates && !shows && works[scope] && !quiet:
			t.Errorf("%s changes something by an operation of the contract, yet scopeFlows has no channel for it", scope)
		case quiet && (shows || !mutates || !works[scope]):
			t.Errorf("%s needs no excuse any more", scope)
		}
	}
	if !ScopeMutates("users:peek") {
		t.Error("a scope the contract does not know is taken for a read")
	}
}

// worksBy are the scopes an operation of the contract is open by.
func worksBy(t *testing.T) map[string]bool {
	t.Helper()
	c, err := addonspec.Load()
	if err != nil {
		t.Fatal(err)
	}
	works := map[string]bool{}
	for _, op := range c.AllOperations() {
		works[op.Scope] = true
	}
	for _, area := range c.AddonAPI.Areas {
		for _, op := range area.Operations {
			works[op.Scope] = true
		}
	}
	return works
}
