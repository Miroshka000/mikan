package values

import (
	"fmt"
	"unicode/utf8"

	"github.com/Miroshka000/mikan/sdk/addon-go/addonauth"

	"mikan/internal/panel/addons/bot/rules"
	"mikan/internal/tgtext"
)

// Expand puts the values in the place of the placeholders of a text of the parameter field, once
// and no deeper, and checks what came out: the length Telegram takes, and that no link runs into
// a value. A text without placeholders comes back as it is, its length checked too.
//
// It looks for the placeholders anew, so the text may have been changed since Find
// (tgtext.Defuse); all of them must be in values.
func Expand(t tgtext.Text, field rules.Param, values Values) (tgtext.Text, error) {
	atoms, err := find(t, field.Placeholders)
	if err != nil {
		return tgtext.Text{}, err
	}
	if len(atoms) > 0 {
		at := make([]tgtext.Replacement, len(atoms))
		for i, a := range atoms {
			value, ok := values[a.Placeholder]
			if !ok {
				return tgtext.Text{}, fmt.Errorf("values: %s was not resolved", a.Placeholder)
			}
			at[i] = tgtext.Replacement{Start: a.Start, End: a.End, With: value}
		}
		t = t.Splice(at)
	}
	if utf8.RuneCountInString(t.Plain) > field.Max {
		return tgtext.Text{}, &Refusal{Code: addonauth.CodeMessageTooLong, Why: whyTooLong}
	}
	return t, untouched(t, atoms, values)
}

// untouched refuses a text, the values of atoms in it, with a link that goes past the border of
// a value: whoever is behind the link would get the value with it. One thing may stand before a
// value that is alone in a code: a word right against it reads as a part of its scheme, but the
// code ends the link for Telegram and is what a tap copies.
func untouched(t tgtext.Text, atoms []atom, values Values) error {
	if len(atoms) == 0 {
		return nil
	}
	links := tgtext.Links(t)
	moved := 0
	for _, a := range atoms {
		start := a.Start + moved
		end := start + len(values[a.Placeholder])
		moved = end - a.End
		for _, l := range links {
			if l.Start >= end {
				break
			}
			if l.End > start && (l.End > end || l.Start < start && !a.alone) {
				return &Refusal{Code: addonauth.CodeLinkHostDenied, Placeholder: a.String(), Why: whyRunsInto}
			}
		}
	}
	return nil
}
