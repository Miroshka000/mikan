package main

import (
	"strings"
	"testing"

	addonspec "mikan/spec/addons"
)

// ceilingOf renders the panel's ceiling of the official bot from the contract with ceiling in
// place of its own.
func ceilingOf(t *testing.T, ceiling []addonspec.CeilingEntry) (string, error) {
	t.Helper()
	c := contract(t)
	if ceiling != nil {
		c.Telegram.Ceiling = ceiling
	}
	files, err := renderOfficialBot(c)
	return string(files[officialBotPath]), err
}

// The ceiling goes over entry by entry with its selector and classes; a selector the file leaves
// to the scope's default is written out, and a scope without objects has none.
func TestOfficialCeilingIsTheContracts(t *testing.T) {
	src, err := ceilingOf(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		`{Scope: "bot:holder", Objects: SelectorBotContacts},`,
		`{Scope: "accounts:link", Objects: SelectorSubject},`,
		`{Scope: "service:read"},`,
		`{Scope: "users:read", Objects: SelectorSubject, Fields: []FieldClass{FieldPii}},`,
		`var OfficialBotPoints = []string{"bot.holder"}`,
	} {
		if !strings.Contains(src, line) {
			t.Errorf("the ceiling has no %s", line)
		}
	}
	entries := len(contract(t).Telegram.Ceiling)
	if got := strings.Count(src, "{Scope: "); got != entries || got == 0 {
		t.Errorf("%d permissions, the file has %d", got, entries)
	}
}

// What the panel cannot hold as one permission of a grant stops the generator: guessed, it would
// be a right nobody wrote down.
func TestOfficialCeilingRefusesWhatIsNoPermission(t *testing.T) {
	for what, e := range map[string]addonspec.CeilingEntry{
		"an unknown scope":                {Scope: "users:rule"},
		"two selectors":                   {Scope: "users:read", Objects: []string{"subject", "contacts"}},
		"a selector nobody knows":         {Scope: "users:read", Objects: []string{"everyone"}},
		"a selector the scope has not":    {Scope: "accounts:read", Objects: []string{"all"}},
		"a selector of a scope with none": {Scope: "service:read", Objects: []string{"all"}},
		"a class the scope does not give": {Scope: "accounts:read", Fields: []string{"pii"}},
	} {
		if src, err := ceilingOf(t, []addonspec.CeilingEntry{e}); err == nil {
			t.Errorf("%s: %s", what, src)
		} else if !strings.Contains(err.Error(), e.Scope) {
			t.Errorf("%s: the error does not name the scope: %v", what, err)
		}
	}
	if src, err := ceilingOf(t, []addonspec.CeilingEntry{}); err == nil {
		t.Errorf("an empty ceiling: %s", src)
	}
}
